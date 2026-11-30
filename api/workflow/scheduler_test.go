package workflow

import (
	"context"
	"errors"
	"opencsg.com/csghub-server/common/types"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"
	sdktemporal "go.temporal.io/sdk/temporal"
)

func TestScheduleExecutionTimeout(t *testing.T) {
	tests := []struct {
		name string
		spec client.ScheduleSpec
		want time.Duration
	}{
		{
			name: "every minute gets two periods",
			spec: client.ScheduleSpec{CronExpressions: []string{"* * * * *"}, TimeZoneName: "UTC"},
			want: 2 * time.Minute,
		},
		{
			name: "every ten minutes gets two periods",
			spec: client.ScheduleSpec{CronExpressions: []string{"*/10 * * * *"}, TimeZoneName: "UTC"},
			want: 20 * time.Minute,
		},
		{
			name: "hourly gets two periods",
			spec: client.ScheduleSpec{CronExpressions: []string{"0 * * * *"}, TimeZoneName: "UTC"},
			want: 2 * time.Hour,
		},
		{
			name: "half day boundary gets two periods",
			spec: client.ScheduleSpec{CronExpressions: []string{"0 */12 * * *"}, TimeZoneName: "UTC"},
			want: 24 * time.Hour,
		},
		{
			name: "daily keeps one period",
			spec: client.ScheduleSpec{CronExpressions: []string{"0 2 * * *"}, TimeZoneName: "UTC"},
			want: 24 * time.Hour,
		},
		{
			name: "weekly keeps one period",
			spec: client.ScheduleSpec{CronExpressions: []string{"0 0 * * 1"}, TimeZoneName: "UTC"},
			want: 7 * 24 * time.Hour,
		},
		{
			name: "monthly uses the shortest month",
			spec: client.ScheduleSpec{CronExpressions: []string{"0 0 5 * *"}, TimeZoneName: "UTC"},
			want: 28 * 24 * time.Hour,
		},
		{
			name: "irregular window uses the normal cadence",
			spec: client.ScheduleSpec{CronExpressions: []string{"0 16-20 * * *"}, TimeZoneName: "UTC"},
			want: 2 * time.Hour,
		},
		{
			name: "interval spec",
			spec: client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: 30 * time.Minute}}},
			want: time.Hour,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := scheduleExecutionTimeout(tt.spec)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestScheduleExecutionTimeoutRejectsInvalidCron(t *testing.T) {
	_, err := scheduleExecutionTimeout(client.ScheduleSpec{CronExpressions: []string{"not a cron"}})
	require.Error(t, err)
}

func TestScheduleExecutionTimeoutRequiresScheduleSpec(t *testing.T) {
	_, err := scheduleExecutionTimeout(client.ScheduleSpec{})
	require.Error(t, err)
}

type timeoutRecordingScheduleClient struct {
	created []client.ScheduleOptions
}

func (c *timeoutRecordingScheduleClient) Create(_ context.Context, options client.ScheduleOptions) (client.ScheduleHandle, error) {
	c.created = append(c.created, options)
	return nil, nil
}

func TestScheduleClientSetsExecutionTimeout(t *testing.T) {
	inner := &timeoutRecordingScheduleClient{}
	scheduler := newScheduleClient(inner)
	action := &client.ScheduleWorkflowAction{
		ID:        "mirror-workflow",
		TaskQueue: CronJobQueueName,
		Workflow:  "ScheduleMirrorWorkflow",
	}

	_, err := scheduler.Create(context.Background(), client.ScheduleOptions{
		ID:     "mirror-schedule",
		Spec:   client.ScheduleSpec{CronExpressions: []string{"* * * * *"}, TimeZoneName: "UTC"},
		Action: action,
	})

	require.NoError(t, err)
	require.Len(t, inner.created, 1)
	got, ok := inner.created[0].Action.(*client.ScheduleWorkflowAction)
	require.True(t, ok)
	require.Equal(t, 2*time.Minute, got.WorkflowExecutionTimeout)
}

func TestScheduleClientPreservesExplicitExecutionTimeout(t *testing.T) {
	inner := &timeoutRecordingScheduleClient{}
	scheduler := newScheduleClient(inner)
	action := &client.ScheduleWorkflowAction{
		ID:                       "custom-workflow",
		Workflow:                 "CustomWorkflow",
		WorkflowExecutionTimeout: 3 * time.Hour,
	}

	_, err := scheduler.Create(context.Background(), client.ScheduleOptions{
		ID:     "custom-schedule",
		Spec:   client.ScheduleSpec{CronExpressions: []string{"* * * * *"}, TimeZoneName: "UTC"},
		Action: action,
	})

	require.NoError(t, err)
	require.Len(t, inner.created, 1)
	got, ok := inner.created[0].Action.(*client.ScheduleWorkflowAction)
	require.True(t, ok)
	require.Equal(t, 3*time.Hour, got.WorkflowExecutionTimeout)
}

func (s *timeoutRecordingScheduleClient) GetHandle(context.Context, string) client.ScheduleHandle {
	panic("unexpected GetHandle")
}

type existingScheduleClient struct {
	handle    client.ScheduleHandle
	createErr error
}

func (c *existingScheduleClient) Create(context.Context, client.ScheduleOptions) (client.ScheduleHandle, error) {
	return nil, c.createErr
}
func (c *existingScheduleClient) GetHandle(context.Context, string) client.ScheduleHandle {
	return c.handle
}

type updateScheduleHandle struct {
	client.ScheduleHandle
	schedule  client.Schedule
	updateErr error
}

func (h *updateScheduleHandle) Update(_ context.Context, options client.ScheduleUpdateOptions) error {
	if h.updateErr != nil {
		return h.updateErr
	}
	update, err := options.DoUpdate(client.ScheduleUpdateInput{Description: client.ScheduleDescription{Schedule: h.schedule}})
	if errors.Is(err, sdktemporal.ErrSkipScheduleUpdate) {
		return nil
	}
	if err != nil {
		return err
	}
	h.schedule = *update.Schedule
	return nil
}

// persistedCalendar builds a fully specified calendar like the one Temporal
// returns for a stored schedule; Temporal normalizes cron expressions into
// calendars, so the registration expression is not available after creation.
func persistedCalendar(minute []client.ScheduleRange) *client.ScheduleSpec {
	return &client.ScheduleSpec{Calendars: []client.ScheduleCalendarSpec{{
		Second:     []client.ScheduleRange{{Start: 0}},
		Minute:     minute,
		Hour:       []client.ScheduleRange{{Start: 0, End: 23}},
		DayOfMonth: []client.ScheduleRange{{Start: 1, End: 31}},
		Month:      []client.ScheduleRange{{Start: 1, End: 12}},
		DayOfWeek:  []client.ScheduleRange{{Start: 0, End: 6}},
	}}}
}

func TestScheduleExecutionTimeoutFromCalendar(t *testing.T) {
	tests := []struct {
		name string
		spec client.ScheduleSpec
		want time.Duration
	}{
		{
			name: "persisted every minute",
			spec: *persistedCalendar([]client.ScheduleRange{{Start: 0, End: 59}}),
			want: 2 * time.Minute,
		},
		{
			name: "persisted hourly",
			spec: *persistedCalendar([]client.ScheduleRange{{Start: 0}}),
			want: 2 * time.Hour,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := scheduleExecutionTimeout(tt.spec)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestScheduleExecutionTimeoutRejectsAmbiguousCalendar(t *testing.T) {
	_, err := scheduleExecutionTimeout(client.ScheduleSpec{Calendars: []client.ScheduleCalendarSpec{{
		DayOfMonth: []client.ScheduleRange{{Start: 1}},
		DayOfWeek:  []client.ScheduleRange{{Start: 1}},
	}}})
	require.Error(t, err)
}

func TestScheduleExecutionTimeoutMergesMultipleCalendars(t *testing.T) {
	base := client.ScheduleCalendarSpec{
		Second:     []client.ScheduleRange{{Start: 0}},
		Minute:     []client.ScheduleRange{{Start: 0}},
		Hour:       []client.ScheduleRange{{Start: 0}},
		DayOfMonth: []client.ScheduleRange{{Start: 1, End: 31}},
		Month:      []client.ScheduleRange{{Start: 1, End: 12}},
	}
	monday := base
	monday.DayOfWeek = []client.ScheduleRange{{Start: 1}}
	tuesday := base
	tuesday.DayOfWeek = []client.ScheduleRange{{Start: 2}}

	got, err := scheduleExecutionTimeout(client.ScheduleSpec{
		Calendars: []client.ScheduleCalendarSpec{monday, tuesday},
	})

	require.NoError(t, err)
	// Monday and Tuesday are one day apart. The merged period is one day, not
	// the one-week period of each calendar taken separately.
	require.Equal(t, 24*time.Hour, got)
}

func TestScheduleExecutionTimeoutMergesCalendarMinuteOffsets(t *testing.T) {
	base := client.ScheduleCalendarSpec{
		Second:     []client.ScheduleRange{{Start: 0}},
		Hour:       []client.ScheduleRange{{Start: 0, End: 23}},
		DayOfMonth: []client.ScheduleRange{{Start: 1, End: 31}},
		Month:      []client.ScheduleRange{{Start: 1, End: 12}},
		DayOfWeek:  []client.ScheduleRange{{Start: 0, End: 6}},
	}
	atMinute := func(minute int) client.ScheduleCalendarSpec {
		calendar := base
		calendar.Minute = []client.ScheduleRange{{Start: minute}}
		return calendar
	}

	got, err := scheduleExecutionTimeout(client.ScheduleSpec{
		Calendars: []client.ScheduleCalendarSpec{atMinute(0), atMinute(30)},
	})

	require.NoError(t, err)
	// The two calendars interleave every 30 minutes, so the merged period gets
	// a two-period budget rather than the one-hour period of each calendar.
	require.Equal(t, time.Hour, got)
}

func TestScheduleExecutionTimeoutMergesMultipleCronExpressions(t *testing.T) {
	got, err := scheduleExecutionTimeout(client.ScheduleSpec{
		CronExpressions: []string{"0 * * * *", "30 * * * *"},
		TimeZoneName:    "UTC",
	})

	require.NoError(t, err)
	require.Equal(t, time.Hour, got)
}

func TestScheduleExecutionTimeoutMergesIntervals(t *testing.T) {
	got, err := scheduleExecutionTimeout(client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{
		{Every: time.Hour},
		{Every: time.Hour, Offset: 30 * time.Minute},
	}})

	require.NoError(t, err)
	require.Equal(t, time.Hour, got)
}

func TestScheduleClientBackfillsExistingTimeout(t *testing.T) {
	for _, explicit := range []time.Duration{0, 3 * time.Hour} {
		t.Run(explicit.String(), func(t *testing.T) {
			// The persisted schedule runs hourly, while registration passes an
			// every-minute expression. The persisted period must win.
			spec := persistedCalendar([]client.ScheduleRange{{Start: 0}})
			state := &client.ScheduleState{Paused: true, Note: "operator pause"}
			policy := &client.SchedulePolicies{}
			action := &client.ScheduleWorkflowAction{ID: "stored", Workflow: "StoredWorkflow", WorkflowExecutionTimeout: explicit}
			handle := &updateScheduleHandle{schedule: client.Schedule{Spec: spec, State: state, Policy: policy, Action: action}}
			inner := &existingScheduleClient{handle: handle, createErr: errors.New(types.AlreadyScheduledMessage)}
			options := client.ScheduleOptions{ID: "existing", Spec: client.ScheduleSpec{CronExpressions: []string{"* * * * *"}}, Action: &client.ScheduleWorkflowAction{Workflow: "NewWorkflow"}}
			_, err := newScheduleClient(inner).Create(context.Background(), options)
			require.NoError(t, err)
			want := explicit
			if want == 0 {
				want = 2 * time.Hour
			}
			got := handle.schedule.Action.(*client.ScheduleWorkflowAction)
			require.Equal(t, want, got.WorkflowExecutionTimeout)
			require.Equal(t, "StoredWorkflow", got.Workflow)
			require.Same(t, spec, handle.schedule.Spec)
			require.Same(t, state, handle.schedule.State)
			require.Same(t, policy, handle.schedule.Policy)
			_, err = newScheduleClient(inner).Create(context.Background(), options)
			require.NoError(t, err)
			require.Equal(t, want, handle.schedule.Action.(*client.ScheduleWorkflowAction).WorkflowExecutionTimeout)
		})
	}
}

func TestScheduleClientBackfillsPersistedEveryMinuteTimeout(t *testing.T) {
	spec := persistedCalendar([]client.ScheduleRange{{Start: 0, End: 59}})
	action := &client.ScheduleWorkflowAction{ID: "stored", Workflow: "StoredWorkflow"}
	handle := &updateScheduleHandle{schedule: client.Schedule{Spec: spec, Action: action}}
	inner := &existingScheduleClient{handle: handle, createErr: errors.New(types.AlreadyScheduledMessage)}

	_, err := newScheduleClient(inner).Create(context.Background(), client.ScheduleOptions{
		ID:     "existing",
		Spec:   client.ScheduleSpec{CronExpressions: []string{"0 0 2 * * *"}},
		Action: &client.ScheduleWorkflowAction{Workflow: "NewWorkflow"},
	})

	require.NoError(t, err)
	require.Equal(t, 2*time.Minute, handle.schedule.Action.(*client.ScheduleWorkflowAction).WorkflowExecutionTimeout)
}

func TestScheduleClientSkipsBackfillWithoutReliablePersistedPeriod(t *testing.T) {
	spec := &client.ScheduleSpec{Calendars: []client.ScheduleCalendarSpec{{
		Second: []client.ScheduleRange{{Start: 0}},
		Minute: []client.ScheduleRange{{Start: 0}},
		Hour:   []client.ScheduleRange{{Start: 0}},
		Year:   []client.ScheduleRange{{Start: 2026}},
	}}}
	action := &client.ScheduleWorkflowAction{ID: "stored", Workflow: "StoredWorkflow"}
	handle := &updateScheduleHandle{schedule: client.Schedule{Spec: spec, Action: action}}
	inner := &existingScheduleClient{handle: handle, createErr: errors.New(types.AlreadyScheduledMessage)}

	_, err := newScheduleClient(inner).Create(context.Background(), client.ScheduleOptions{
		ID:     "existing",
		Spec:   client.ScheduleSpec{CronExpressions: []string{"* * * * *"}},
		Action: &client.ScheduleWorkflowAction{Workflow: "NewWorkflow"},
	})

	require.NoError(t, err)
	require.Zero(t, handle.schedule.Action.(*client.ScheduleWorkflowAction).WorkflowExecutionTimeout)
}
func TestScheduleClientPropagatesUpdateFailure(t *testing.T) {
	failure := errors.New("update unavailable")
	inner := &existingScheduleClient{handle: &updateScheduleHandle{updateErr: failure}, createErr: errors.New(types.AlreadyScheduledMessage)}
	_, err := newScheduleClient(inner).Create(context.Background(), client.ScheduleOptions{Spec: client.ScheduleSpec{CronExpressions: []string{"* * * * *"}}, Action: &client.ScheduleWorkflowAction{}})
	require.ErrorIs(t, err, failure)
}
func TestScheduleClientInvalidCronStillCreates(t *testing.T) {
	inner := &timeoutRecordingScheduleClient{}
	_, err := newScheduleClient(inner).Create(context.Background(), client.ScheduleOptions{Spec: client.ScheduleSpec{CronExpressions: []string{"invalid"}}, Action: &client.ScheduleWorkflowAction{}})
	require.NoError(t, err)
	require.Len(t, inner.created, 1)
	require.Zero(t, inner.created[0].Action.(*client.ScheduleWorkflowAction).WorkflowExecutionTimeout)
}

func TestScheduleClientPropagatesCreateFailure(t *testing.T) {
	failure := errors.New("create unavailable")
	inner := &existingScheduleClient{createErr: failure}
	_, err := newScheduleClient(inner).Create(context.Background(), client.ScheduleOptions{Spec: client.ScheduleSpec{CronExpressions: []string{"* * * * *"}}, Action: &client.ScheduleWorkflowAction{}})
	require.ErrorIs(t, err, failure)
}
