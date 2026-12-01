package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	sdktemporal "go.temporal.io/sdk/temporal"
	"opencsg.com/csghub-server/builder/temporal"
	"opencsg.com/csghub-server/common/types"
)

const (
	CronJobQueueName       = types.AgentAllocationDispatchTaskQueue
	BatchMigrateQueueName  = "workflow_batch_migrate_queue"
	BatchMigrateWorkflowID = "batch-migrate-to-xnet"

	// scheduleHalfDayThreshold separates short-cycle schedules, which keep a
	// two-period execution budget so a slow run can finish before the next
	// tick, from long-cycle schedules, which get exactly one period.
	scheduleHalfDayThreshold = 12 * time.Hour
	// schedulePeriodLookahead bounds how many activations are inspected when
	// deriving the period of an irregular cron expression such as
	// "0 16-20 * * *". Using the shortest interval keeps the timeout tied to
	// the normal cadence instead of the long gap outside the active window.
	schedulePeriodLookahead = 60
)

// scheduleClient decorates the Temporal schedule client so every scheduled
// workflow gets a hard execution timeout derived from its cron period. Regular
// on-demand workflows are unaffected because they never use this client.
type scheduleClient struct {
	inner temporal.ScheduleClient
}

func newScheduleClient(inner temporal.ScheduleClient) temporal.ScheduleClient {
	return &scheduleClient{inner: inner}
}

func (c *scheduleClient) GetHandle(ctx context.Context, id string) client.ScheduleHandle {
	return c.inner.GetHandle(ctx, id)
}

func (c *scheduleClient) Create(ctx context.Context, options client.ScheduleOptions) (client.ScheduleHandle, error) {
	if action, ok := options.Action.(*client.ScheduleWorkflowAction); ok && action.WorkflowExecutionTimeout == 0 &&
		(len(options.Spec.CronExpressions) > 0 || len(options.Spec.Intervals) > 0 || len(options.Spec.Calendars) > 0) {
		timeout, err := scheduleExecutionTimeout(options.Spec)
		if err != nil {
			// Keep the schedule usable with the previous unbounded behavior
			// rather than failing registration for an expression Temporal
			// accepts but the standard parser does not.
			slog.Warn("unable to derive scheduled workflow execution timeout",
				slog.String("schedule_id", options.ID), slog.Any("error", err))
		} else {
			action.WorkflowExecutionTimeout = timeout
		}
	}
	handle, err := c.inner.Create(ctx, options)
	if err == nil || err.Error() != types.AlreadyScheduledMessage {
		return handle, err
	}
	return c.backfillExecutionTimeout(ctx, options.ID)
}

// backfillExecutionTimeout fills in the execution timeout of a schedule that
// already exists, deriving it from the persisted specification so operator
// changes to the schedule period are respected. Other settings and explicit
// limits are preserved. The update is skipped when the persisted period cannot
// be derived reliably, because the registration period may no longer match it.
func (c *scheduleClient) backfillExecutionTimeout(ctx context.Context, id string) (client.ScheduleHandle, error) {
	handle := c.GetHandle(ctx, id)
	err := handle.Update(ctx, client.ScheduleUpdateOptions{DoUpdate: func(input client.ScheduleUpdateInput) (*client.ScheduleUpdate, error) {
		schedule := input.Description.Schedule
		existing, ok := schedule.Action.(*client.ScheduleWorkflowAction)
		if !ok || existing.WorkflowExecutionTimeout != 0 {
			return nil, sdktemporal.ErrSkipScheduleUpdate
		}
		if schedule.Spec == nil {
			slog.Warn("unable to derive execution timeout for existing schedule",
				slog.String("schedule_id", id), slog.String("reason", "missing schedule spec"))
			return nil, sdktemporal.ErrSkipScheduleUpdate
		}
		timeout, err := scheduleExecutionTimeout(*schedule.Spec)
		if err != nil {
			slog.Warn("unable to derive execution timeout for existing schedule",
				slog.String("schedule_id", id), slog.Any("error", err))
			return nil, sdktemporal.ErrSkipScheduleUpdate
		}
		copied := *existing
		copied.WorkflowExecutionTimeout = timeout
		schedule.Action = &copied
		return &client.ScheduleUpdate{Schedule: &schedule}, nil
	}})
	if err != nil {
		return nil, fmt.Errorf("update execution timeout for schedule %s: %w", id, err)
	}
	return handle, nil
}

// scheduleExecutionTimeout returns the hard execution limit for one scheduled
// run. A period of at most half a day keeps a two-period budget; a longer
// period gets exactly one period.
func scheduleExecutionTimeout(spec client.ScheduleSpec) (time.Duration, error) {
	activations, err := scheduleActivations(spec)
	if err != nil {
		return 0, err
	}
	period := time.Duration(math.MaxInt64)
	for i := 1; i < len(activations); i++ {
		if interval := activations[i].Sub(activations[i-1]); interval < period {
			period = interval
		}
	}
	if period <= scheduleHalfDayThreshold {
		return 2 * period, nil
	}
	return period, nil
}

// scheduleCronParser parses the six-field cron expressions used to represent
// Temporal's persisted calendar specifications.
var scheduleCronParser = cron.NewParser(
	cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow,
)

// scheduleActivations merges the next activations of every cron expression,
// calendar, and interval in the spec. A schedule may fire from several sources
// (for example one calendar per weekday), so the period is the shortest gap in
// the merged timeline rather than the minimum of each source's own period.
func scheduleActivations(spec client.ScheduleSpec) ([]time.Time, error) {
	now := time.Now()
	if spec.TimeZoneName != "" {
		if location, err := time.LoadLocation(spec.TimeZoneName); err == nil {
			now = now.In(location)
		} else {
			// The half-day rule only needs day-level accuracy, so a runtime
			// image without tzdata can safely fall back to UTC.
			now = now.UTC()
		}
	}

	var activations []time.Time
	appendCron := func(schedule cron.Schedule, source string) error {
		next := schedule.Next(now)
		count := 0
		for i := 0; i < schedulePeriodLookahead && !next.IsZero(); i++ {
			activations = append(activations, next)
			count++
			next = schedule.Next(next)
		}
		if count == 0 {
			return fmt.Errorf("schedule %q has no next activation", source)
		}
		return nil
	}
	for _, expression := range spec.CronExpressions {
		schedule, err := cron.ParseStandard(expression)
		if err != nil {
			return nil, fmt.Errorf("parse cron expression %q: %w", expression, err)
		}
		if err := appendCron(schedule, expression); err != nil {
			return nil, err
		}
	}
	for _, calendar := range spec.Calendars {
		expression, err := calendarCronExpression(calendar)
		if err != nil {
			return nil, err
		}
		schedule, err := scheduleCronParser.Parse(expression)
		if err != nil {
			return nil, fmt.Errorf("parse calendar expression %q: %w", expression, err)
		}
		if err := appendCron(schedule, expression); err != nil {
			return nil, err
		}
	}
	for _, interval := range spec.Intervals {
		if interval.Every <= 0 {
			continue
		}
		base := spec.StartAt
		if base.IsZero() {
			base = time.Unix(0, 0)
		}
		base = base.Add(interval.Offset)
		if base.Before(now) {
			steps := now.Sub(base) / interval.Every
			base = base.Add(steps * interval.Every)
			for base.Before(now) {
				base = base.Add(interval.Every)
			}
		}
		for i := 0; i < schedulePeriodLookahead; i++ {
			activations = append(activations, base)
			base = base.Add(interval.Every)
		}
	}

	sort.Slice(activations, func(i, j int) bool { return activations[i].Before(activations[j]) })
	unique := make([]time.Time, 0, len(activations))
	for _, current := range activations {
		if len(unique) == 0 || current.Sub(unique[len(unique)-1]) > 0 {
			unique = append(unique, current)
		}
	}
	if len(unique) < 2 {
		return nil, errors.New("schedule has no cron expression, interval, or calendar")
	}
	return unique, nil
}

// calendarCronExpression renders a Temporal calendar specification as a
// six-field cron expression.
func calendarCronExpression(calendar client.ScheduleCalendarSpec) (string, error) {
	if len(calendar.Year) > 0 {
		// robfig/cron has no year field, so the period cannot be derived.
		return "", errors.New("calendar with year ranges is not supported")
	}
	calendar = withCalendarDefaults(calendar)
	// Temporal matches each calendar field independently, while cron ORs
	// day-of-month and day-of-week. Restricting both cannot be represented.
	if !isFullCalendarField(calendar.DayOfMonth, 1, 31) && !isFullCalendarField(calendar.DayOfWeek, 0, 6) {
		return "", errors.New("calendar restricts both day-of-month and day-of-week")
	}
	fields := make([]string, 0, 6)
	for _, field := range []struct {
		name   string
		ranges []client.ScheduleRange
		min    int
		max    int
	}{
		{"second", calendar.Second, 0, 59},
		{"minute", calendar.Minute, 0, 59},
		{"hour", calendar.Hour, 0, 23},
		{"day-of-month", calendar.DayOfMonth, 1, 31},
		{"month", calendar.Month, 1, 12},
		{"day-of-week", calendar.DayOfWeek, 0, 6},
	} {
		rendered, err := cronField(field.ranges, field.min, field.max)
		if err != nil {
			return "", fmt.Errorf("%s: %w", field.name, err)
		}
		fields = append(fields, rendered)
	}
	return strings.Join(fields, " "), nil
}

// withCalendarDefaults mirrors the SDK defaults applied before a calendar is
// sent to Temporal, so a partially populated specification is still usable.
func withCalendarDefaults(calendar client.ScheduleCalendarSpec) client.ScheduleCalendarSpec {
	if len(calendar.Second) == 0 {
		calendar.Second = []client.ScheduleRange{{Start: 0}}
	}
	if len(calendar.Minute) == 0 {
		calendar.Minute = []client.ScheduleRange{{Start: 0}}
	}
	if len(calendar.Hour) == 0 {
		calendar.Hour = []client.ScheduleRange{{Start: 0}}
	}
	if len(calendar.DayOfMonth) == 0 {
		calendar.DayOfMonth = []client.ScheduleRange{{Start: 1, End: 31}}
	}
	if len(calendar.Month) == 0 {
		calendar.Month = []client.ScheduleRange{{Start: 1, End: 12}}
	}
	if len(calendar.DayOfWeek) == 0 {
		calendar.DayOfWeek = []client.ScheduleRange{{Start: 0, End: 6}}
	}
	return calendar
}

func isFullCalendarField(ranges []client.ScheduleRange, min, max int) bool {
	for _, current := range ranges {
		start, end, step := normalizeCalendarRange(current)
		if start == min && end == max && step == 1 {
			return true
		}
	}
	return false
}

func cronField(ranges []client.ScheduleRange, min, max int) (string, error) {
	if len(ranges) == 0 || isFullCalendarField(ranges, min, max) {
		return "*", nil
	}
	parts := make([]string, 0, len(ranges))
	for _, current := range ranges {
		start, end, step := normalizeCalendarRange(current)
		if start < min || end > max {
			return "", fmt.Errorf("range %d-%d is outside %d-%d", start, end, min, max)
		}
		switch {
		case start == end:
			parts = append(parts, strconv.Itoa(start))
		case step == 1:
			parts = append(parts, fmt.Sprintf("%d-%d", start, end))
		default:
			parts = append(parts, fmt.Sprintf("%d-%d/%d", start, end, step))
		}
	}
	return strings.Join(parts, ","), nil
}

// normalizeCalendarRange applies Temporal's documented defaults: End defaults
// to Start and Step defaults to 1.
func normalizeCalendarRange(current client.ScheduleRange) (start, end, step int) {
	start = current.Start
	end = current.End
	if end < start {
		end = start
	}
	step = current.Step
	if step <= 0 {
		step = 1
	}
	return start, end, step
}

// createSchedule creates a Temporal cron schedule with SKIP overlap policy.
// If the schedule already exists (AlreadyScheduledMessage), the error is
// treated as success. This helper is shared across CE/EE/SaaS variants to
// avoid duplicating the boilerplate scheduler.Create + error-check code.
func createSchedule(scheduler temporal.ScheduleClient, id, cronExpr, workflowID string, workflow interface{}, args ...interface{}) error {
	_, err := scheduler.Create(context.Background(), client.ScheduleOptions{
		ID: id,
		Spec: client.ScheduleSpec{
			CronExpressions: []string{cronExpr},
		},
		Overlap: enumspb.SCHEDULE_OVERLAP_POLICY_SKIP,
		Action: &client.ScheduleWorkflowAction{
			ID:        workflowID,
			TaskQueue: CronJobQueueName,
			Workflow:  workflow,
			Args:      args,
		},
	})
	if err != nil && err.Error() != types.AlreadyScheduledMessage {
		return fmt.Errorf("unable to create %s schedule, error:%w", id, err)
	}
	return nil
}
