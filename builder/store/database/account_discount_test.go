package database_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// discountMockClock makes code years, lifecycle boundaries and update timestamps deterministic.
var discountMockClock = time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)

// discountStoreMock scripts database outcomes without implementing a second discount store.
// Its ordered expectations verify SQL, transaction ownership and application error handling.
type discountStoreMock struct {
	t     *testing.T
	core  *bun.DB
	db    *database.DB
	mock  sqlmock.Sqlmock
	store database.AccountDiscountStore
	ctx   context.Context
}

// runDiscountStoreTest freezes this test's clock and creates an isolated Bun/sqlmock pair.
func runDiscountStoreTest(t *testing.T, check func(*discountStoreMock)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(discountMockClock))
		core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
		db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
		check(&discountStoreMock{t: t, core: core, db: db, mock: mock, store: database.NewAccountDiscountStoreWithDB(db), ctx: t.Context()})
	})
}

// discountInput builds one deterministic namespace discount with an inclusive time window.
func discountInput(target string, status types.DiscountStatus, start, end int64) database.AccountDiscount {
	return database.AccountDiscount{Name: "discount-" + target, TargetType: database.UserNamespace,
		TargetUUID: target, TargetName: "test-discount-user", Discount: .7, CapAmount: 300000,
		StartAt: discountMockClock.Unix() + start, EndAt: discountMockClock.Unix() + end, Status: status,
		EffectScope: types.DiscountEffectScope{Scenes: types.RuleItem{Mode: types.RuleItemTypeAny}},
		Notes:       "test notes", IssueUUID: "admin-uuid", IssueName: "admin"}
}

// discountRow gives read tests a persisted identity without unrelated setup writes.
func discountRow(id int64, status types.DiscountStatus) database.AccountDiscount {
	d := discountInput("namespace", status, -3600, 3600)
	d.ID, d.No = id, fmt.Sprintf("DS-2026-%06d", id)
	d.CreatedAt, d.UpdatedAt = discountMockClock.Add(-time.Hour), discountMockClock.Add(-time.Minute)
	return d
}

// discountRows exposes explicit database columns, including JSON scope, for Bun result mapping.
func discountRows(discounts ...database.AccountDiscount) *sqlmock.Rows {
	rows := sqlmock.NewRows([]string{"id", "no", "name", "target_type", "target_uuid", "target_name", "discount", "stack_with_subscription", "cap_amount", "used_amount", "start_at", "end_at", "status", "effect_scope", "notes", "issue_uuid", "issue_name", "created_at", "updated_at"})
	for _, d := range discounts {
		scope, _ := json.Marshal(d.EffectScope)
		rows.AddRow(d.ID, d.No, d.Name, string(d.TargetType), d.TargetUUID, d.TargetName, d.Discount, d.StackWithSubscription, d.CapAmount, d.UsedAmount, d.StartAt, d.EndAt, string(d.Status), string(scope), d.Notes, d.IssueUUID, d.IssueName, d.CreatedAt, d.UpdatedAt)
	}
	return rows
}

// selectSQL keeps the selected model columns exact while callers specify independent predicates.
func (h *discountStoreMock) selectSQL(suffix string) string {
	return h.core.NewSelect().Model((*database.AccountDiscount)(nil)).String() + suffix
}

// expectTargetLock requires the persisted namespace lock before any write decision.
func (h *discountStoreMock) expectTargetLock(target string) {
	h.mock.ExpectExec(fmt.Sprintf("SELECT pg_advisory_xact_lock(hashtext('%s'))", target)).WillReturnResult(sqlmock.NewResult(0, 1))
}

// expectRefresh verifies expiry precedes bounded per-target activation and savepoint cleanup.
// Injected activation failures test recovery calls, not PostgreSQL's actual transaction recovery.
func (h *discountStoreMock) expectRefresh(activationErr error) {
	for _, status := range []types.DiscountStatus{types.DiscountStatusPending, types.DiscountStatusActive} {
		query := h.core.NewUpdate().Model((*database.AccountDiscount)(nil)).Set("status = ?", types.DiscountStatusExpired).
			Set("updated_at = ?", discountMockClock).Where("status = ?", status).Where("end_at < ?", discountMockClock.Unix()).String()
		h.mock.ExpectExec(query).WillReturnResult(sqlmock.NewResult(0, 1))
	}
	h.mock.ExpectExec("SAVEPOINT csghub_discount_activation_sp").WillReturnResult(sqlmock.NewResult(0, 0))
	query := fmt.Sprintf(`UPDATE account_discounts AS d SET status = 'active', updated_at = '%s'
 WHERE d.id IN ( SELECT DISTINCT ON (p.target_uuid) p.id FROM account_discounts AS p
 WHERE p.status = 'pending' AND p.start_at <= %d AND p.end_at >= %d
 AND NOT EXISTS ( SELECT 1 FROM account_discounts AS a WHERE a.target_uuid = p.target_uuid AND a.status = 'active' )
 ORDER BY p.target_uuid, p.end_at ASC, p.id ASC )`, discountMockClock.Format("2006-01-02 15:04:05.999999-07:00"), discountMockClock.Unix(), discountMockClock.Unix())
	expectation := h.mock.ExpectExec(query)
	if activationErr != nil {
		expectation.WillReturnError(activationErr)
		h.mock.ExpectExec("ROLLBACK TO SAVEPOINT csghub_discount_activation_sp").WillReturnResult(sqlmock.NewResult(0, 0))
	} else {
		expectation.WillReturnResult(sqlmock.NewResult(0, 1))
	}
	h.mock.ExpectExec("RELEASE SAVEPOINT csghub_discount_activation_sp").WillReturnResult(sqlmock.NewResult(0, 0))
}

// expectOverlap pins inclusive boundaries, effective statuses, target identity and self-exclusion.
func (h *discountStoreMock) expectOverlap(input database.AccountDiscount, excludeID int64, conflict *database.AccountDiscount) {
	if input.Status != types.DiscountStatusPending && input.Status != types.DiscountStatusActive {
		return
	}
	suffix := fmt.Sprintf(" WHERE (target_uuid = '%s') AND (status IN ('pending', 'active')) AND (start_at <= %d) AND (end_at >= %d) AND (id != %d) ORDER BY id LIMIT 1", input.TargetUUID, input.EndAt, input.StartAt, excludeID)
	rows := discountRows()
	if conflict != nil {
		rows = discountRows(*conflict)
	}
	h.mock.ExpectQuery(h.selectSQL(suffix)).WillReturnRows(rows)
}

// discountCreateOutcome describes database observations for one application Create attempt.
type discountCreateOutcome struct {
	previous  *database.AccountDiscount
	conflict  *database.AccountDiscount
	insertErr error
	id        int64
}

// expectCreate checks target/code lock order, lifecycle refresh and normalized insert fields.
func (h *discountStoreMock) expectCreate(input database.AccountDiscount, outcome discountCreateOutcome) {
	h.mock.ExpectBegin()
	h.expectTargetLock(input.TargetUUID)
	h.expectRefresh(nil)
	h.expectOverlap(input, 0, outcome.conflict)
	if outcome.conflict != nil {
		h.mock.ExpectRollback()
		return
	}
	h.mock.ExpectExec("SELECT pg_advisory_xact_lock(4851299582388424276)").WillReturnResult(sqlmock.NewResult(0, 1))
	rows := discountRows()
	if outcome.previous != nil {
		rows = discountRows(*outcome.previous)
	}
	h.mock.ExpectQuery(h.selectSQL(` ORDER BY "id" DESC LIMIT 1`)).WillReturnRows(rows)
	input.ID, input.UsedAmount = 0, 0
	input.No = "DS-2026-000001"
	if outcome.previous != nil && regexp.MustCompile(`^DS-2026-\d{6}$`).MatchString(outcome.previous.No) {
		var sequence int
		_, err := fmt.Sscanf(outcome.previous.No, "DS-2026-%d", &sequence)
		require.NoError(h.t, err)
		input.No = fmt.Sprintf("DS-2026-%06d", sequence+1)
	}
	query := h.core.NewInsert().Model(&input).String()
	expected := h.mock.ExpectQuery(query)
	if outcome.insertErr != nil {
		expected.WillReturnError(outcome.insertErr)
		h.mock.ExpectRollback()
		return
	}
	expected.WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(outcome.id, discountMockClock, discountMockClock))
	h.mock.ExpectCommit()
}

// expectGet verifies primary-key reads and lets each test control the observed persisted state.
func (h *discountStoreMock) expectGet(row database.AccountDiscount) {
	h.mock.ExpectQuery(h.selectSQL(fmt.Sprintf(" WHERE (id = %d)", row.ID))).WillReturnRows(discountRows(row))
}

// expectUpdate requires a fresh locked row and an explicit closed set of mutable columns.
func (h *discountStoreMock) expectUpdate(stored, want database.AccountDiscount, conflict *database.AccountDiscount) {
	h.mock.ExpectBegin()
	query := h.core.NewSelect().Model((*database.AccountDiscount)(nil)).Column("target_uuid").Where("id = ?", stored.ID).String()
	h.mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"target_uuid"}).AddRow(stored.TargetUUID))
	h.expectTargetLock(stored.TargetUUID)
	h.mock.ExpectQuery(h.selectSQL(fmt.Sprintf(" WHERE (id = %d) FOR UPDATE", stored.ID))).WillReturnRows(discountRows(stored))
	want.UpdatedAt = time.Now()
	h.expectOverlap(want, want.ID, conflict)
	if conflict != nil {
		h.mock.ExpectRollback()
		return
	}
	columns := []string{"name", "discount", "stack_with_subscription", "cap_amount", "start_at", "end_at", "effect_scope", "notes", "updated_at"}
	if want.Status != stored.Status {
		columns = append(columns, "status")
	}
	h.mock.ExpectExec(h.core.NewUpdate().Model(&want).Column(columns...).WherePK().String()).WillReturnResult(sqlmock.NewResult(0, 1))
	h.mock.ExpectCommit()
}

// discountListExpectation separates the expected predicates and page from the returned dataset.
type discountListExpectation struct {
	where            string
	per, page, total int
	rows             []database.AccountDiscount
}

// expectList verifies both count and ordered page queries against the same explicit filter.
func (h *discountStoreMock) expectList(input discountListExpectation) {
	h.mock.ExpectQuery(`SELECT count(*) FROM "account_discounts" AS "account_discount"` + input.where).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(input.total))
	suffix := input.where + ` ORDER BY "id" DESC`
	if input.per > 0 {
		suffix += fmt.Sprintf(" LIMIT %d", input.per)
	}
	if offset := (input.page - 1) * input.per; offset > 0 {
		suffix += fmt.Sprintf(" OFFSET %d", offset)
	}
	h.mock.ExpectQuery(h.selectSQL(suffix)).WillReturnRows(discountRows(input.rows...))
}

// TestAccountDiscountStore_CreateAndGetByID verifies generated codes, returned fields and JSON scope mapping.
func TestAccountDiscountStore_CreateAndGetByID(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		input := discountInput("new-target", types.DiscountStatusPending, 3600, 7200)
		h.expectCreate(input, discountCreateOutcome{id: 1})
		first, err := h.store.Create(h.ctx, input)
		require.NoError(h.t, err)
		require.Equal(h.t, "DS-2026-000001", first.No)
		require.Equal(h.t, input.Name, first.Name)
		require.Equal(h.t, input.Discount, first.Discount)
		require.Equal(h.t, input.CapAmount, first.CapAmount)
		input2 := discountInput("other-target", types.DiscountStatusPending, 3600, 7200)
		input2.EffectScope = types.DiscountEffectScope{Scenes: types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"10", "15"}}}
		h.expectCreate(input2, discountCreateOutcome{previous: first, id: 2})
		second, err := h.store.Create(h.ctx, input2)
		require.NoError(h.t, err)
		require.Equal(h.t, "DS-2026-000002", second.No)
		h.expectGet(*second)
		got, err := h.store.GetByID(h.ctx, 2)
		require.NoError(h.t, err)
		require.Equal(h.t, second, got)

	})
}

// TestAccountDiscountStore_CreateNormalizesCallerOwnedFields rejects historical statuses and clears copied identity and savings before insertion.
func TestAccountDiscountStore_CreateNormalizesCallerOwnedFields(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		input := discountRow(90, types.DiscountStatusPending)
		input.UsedAmount = 70000
		h.expectCreate(input, discountCreateOutcome{previous: &input, id: 91})
		got, err := h.store.Create(h.ctx, input)
		require.NoError(h.t, err)
		require.Equal(h.t, int64(91), got.ID)
		require.Zero(h.t, got.UsedAmount)
		require.Equal(h.t, "DS-2026-000091", got.No)
		for _, status := range []types.DiscountStatus{types.DiscountStatusExpired, types.DiscountStatusRevoked} {
			input.Status = status
			_, err = h.store.Create(h.ctx, input)
			require.ErrorIs(h.t, err, types.ErrDiscountStatusInvalid)
		}

	})
}

// TestAccountDiscountStore_OneActivePerTarget checks database-conflict translation and rollback, without proving a PostgreSQL unique index.
func TestAccountDiscountStore_OneActivePerTarget(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		input := discountInput("conflict-target", types.DiscountStatusActive, -3600, 3600)
		h.expectCreate(input, discountCreateOutcome{insertErr: errors.New("duplicate key value violates unique constraint uq_account_discount_target_active")})
		_, err := h.store.Create(h.ctx, input)
		require.ErrorIs(h.t, err, types.ErrDiscountActiveExists)
		h.expectCreate(input, discountCreateOutcome{id: 2})
		_, err = h.store.Create(h.ctx, input)
		require.NoError(h.t, err)

	})
}

// TestAccountDiscountStore_UniqueName checks database-conflict translation and rollback, without proving a PostgreSQL unique index.
func TestAccountDiscountStore_UniqueName(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		input := discountInput("conflict-target", types.DiscountStatusActive, -3600, 3600)
		h.expectCreate(input, discountCreateOutcome{insertErr: errors.New("duplicate key value violates unique constraint account_discounts_name_key")})
		_, err := h.store.Create(h.ctx, input)
		require.ErrorIs(h.t, err, types.ErrDiscountNameExists)
		h.expectCreate(input, discountCreateOutcome{id: 2})
		_, err = h.store.Create(h.ctx, input)
		require.NoError(h.t, err)

	})
}

// TestAccountDiscountStore_CreateReleasesEndedActiveSlot requires global expiry and activation before the new discount overlap check and insert.
func TestAccountDiscountStore_CreateReleasesEndedActiveSlot(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		input := discountInput("successor", types.DiscountStatusActive, -600, 600)
		h.expectCreate(input, discountCreateOutcome{id: 2})
		got, err := h.store.Create(h.ctx, input)
		require.NoError(h.t, err)
		require.Equal(h.t, types.DiscountStatusActive, got.Status)

	})
}

// TestAccountDiscountStore_CreateRefreshesAllDiscountStatuses requires global expiry and activation before the new discount overlap check and insert.
func TestAccountDiscountStore_CreateRefreshesAllDiscountStatuses(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		input := discountInput("successor", types.DiscountStatusActive, -600, 600)
		h.expectCreate(input, discountCreateOutcome{id: 2})
		got, err := h.store.Create(h.ctx, input)
		require.NoError(h.t, err)
		require.Equal(h.t, types.DiscountStatusActive, got.Status)

	})
}

// TestAccountDiscountStore_CreateWindowOverlap checks inclusive SQL boundaries and maps conflicts before number generation or insertion.
func TestAccountDiscountStore_CreateWindowOverlap(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		conflict := discountRow(1, types.DiscountStatusActive)
		for _, window := range [][2]int64{{-5000, -1}, {-3600, -1}, {3600, 7200}} {
			input := discountInput("namespace", types.DiscountStatusPending, window[0], window[1])
			h.expectCreate(input, discountCreateOutcome{conflict: &conflict})
			_, err := h.store.Create(h.ctx, input)
			require.ErrorIs(h.t, err, types.ErrDiscountWindowOverlap)
		}
		input := discountInput("namespace", types.DiscountStatusPending, 3601, 7200)
		h.expectCreate(input, discountCreateOutcome{id: 2})
		_, err := h.store.Create(h.ctx, input)
		require.NoError(h.t, err)

	})
}

// TestAccountDiscountStore_UpdateWindowOverlap checks self-exclusion, conflict rollback, historical edits and missing rows.
func TestAccountDiscountStore_UpdateWindowOverlap(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		stored := discountRow(2, types.DiscountStatusPending)
		stored.StartAt += 7200
		stored.EndAt += 7200
		want := stored
		want.StartAt = discountMockClock.Unix() + 5400
		want.EndAt = discountMockClock.Unix() + 9000
		conflict := discountRow(1, types.DiscountStatusActive)
		h.expectUpdate(stored, want, &conflict)
		_, err := h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: stored.ID, StartAt: &want.StartAt, EndAt: &want.EndAt})
		require.ErrorIs(h.t, err, types.ErrDiscountWindowOverlap)
		h.expectUpdate(stored, want, nil)
		got, err := h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: stored.ID, StartAt: &want.StartAt, EndAt: &want.EndAt})
		require.NoError(h.t, err)
		require.Equal(h.t, want.EndAt, got.EndAt)
		stored.Status = types.DiscountStatusRevoked
		want.Status = types.DiscountStatusRevoked
		h.expectUpdate(stored, want, nil)
		_, err = h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: stored.ID, StartAt: &want.StartAt, EndAt: &want.EndAt})
		require.NoError(h.t, err)
		h.mock.ExpectBegin()
		query := h.core.NewSelect().Model((*database.AccountDiscount)(nil)).Column("target_uuid").Where("id = ?", int64(999)).String()
		h.mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"target_uuid"}))
		h.mock.ExpectRollback()
		_, err = h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: 999})
		require.ErrorIs(h.t, err, errorx.ErrDatabaseNoRows)

	})
}

// TestAccountDiscountStore_Update verifies patch merging and JSON fields while retaining omitted values.
func TestAccountDiscountStore_Update(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		stored := discountRow(3, types.DiscountStatusActive)
		want := stored
		want.Name = "renamed"
		want.Discount = .8
		want.CapAmount = 200000
		want.Notes = "updated notes"
		want.EffectScope = types.DiscountEffectScope{Scenes: types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"11"}}}
		h.expectUpdate(stored, want, nil)
		got, err := h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: 3, Name: &want.Name, Discount: &want.Discount, CapAmount: &want.CapAmount, Notes: &want.Notes, EffectScope: &want.EffectScope})
		require.NoError(h.t, err)
		want.UpdatedAt = time.Now()
		require.Equal(h.t, want, *got)

	})
}

// TestAccountDiscountStore_UpdateWritesOnlyMutableColumns pins the SQL write whitelist and preserves locked accounting and identity fields.
func TestAccountDiscountStore_UpdateWritesOnlyMutableColumns(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		stored := discountRow(4, types.DiscountStatusActive)
		stored.UsedAmount = 120000
		want := stored
		want.Name = "edited"
		want.Discount = .55
		want.CapAmount = 500000
		want.Notes = "edited after accumulation"
		h.expectUpdate(stored, want, nil)
		got, err := h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: 4, Name: &want.Name, Discount: &want.Discount, CapAmount: &want.CapAmount, Notes: &want.Notes})
		require.NoError(h.t, err)
		want.UpdatedAt = time.Now()
		require.Equal(h.t, want, *got)
		require.True(h.t, got.UpdatedAt.After(stored.UpdatedAt))

	})
}

// TestAccountDiscountStore_CreateConcurrentCodes checks target-before-global lock order and sequential code observations; it does not prove PG concurrency.
func TestAccountDiscountStore_CreateConcurrentCodes(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		var previous *database.AccountDiscount
		for i := int64(1); i <= 12; i++ {
			input := discountInput(fmt.Sprintf("target-%d", i), types.DiscountStatusPending, 3600, 7200)
			h.expectCreate(input, discountCreateOutcome{previous: previous, id: i})
			got, err := h.store.Create(h.ctx, input)
			require.NoError(h.t, err)
			require.Equal(h.t, fmt.Sprintf("DS-2026-%06d", i), got.No)
			previous = got
		}
		// The yearly sequence must restart even when the last stored row belongs to another year.
		previous.No = "DS-2025-999999"
		input := discountInput("next-year", types.DiscountStatusPending, 3600, 7200)
		h.expectCreate(input, discountCreateOutcome{previous: previous, id: 13})
		got, err := h.store.Create(h.ctx, input)
		require.NoError(h.t, err)
		require.Equal(h.t, "DS-2026-000001", got.No)

	})
}

// TestAccountDiscountStore_List verifies status, target type and case-insensitive search SQL plus result mapping.
func TestAccountDiscountStore_List(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		row := discountRow(5, types.DiscountStatusActive)
		row.TargetType = database.OrgNamespace
		row.TargetName = "Alpha Org"
		for _, tc := range []struct {
			filter types.DiscountFilter
			where  string
			rows   []database.AccountDiscount
		}{
			{types.DiscountFilter{Status: types.DiscountStatusActive, Search: " alpha "}, " WHERE (status = 'active') AND (LOWER(no) LIKE LOWER('%alpha%') OR LOWER(name) LIKE LOWER('%alpha%') OR LOWER(target_name) LIKE LOWER('%alpha%'))", []database.AccountDiscount{row}},
			{types.DiscountFilter{Search: "BETA"}, " WHERE (LOWER(no) LIKE LOWER('%BETA%') OR LOWER(name) LIKE LOWER('%BETA%') OR LOWER(target_name) LIKE LOWER('%BETA%'))", nil},
			{types.DiscountFilter{TargetType: "org"}, " WHERE (target_type = 'org')", []database.AccountDiscount{row}},
		} {
			h.expectList(discountListExpectation{where: tc.where, total: len(tc.rows), rows: tc.rows})
			got, total, err := h.store.List(h.ctx, tc.filter)
			require.NoError(h.t, err)
			require.Equal(h.t, len(tc.rows), total)
			require.Len(h.t, got, len(tc.rows))
			if len(got) > 0 {
				require.Equal(h.t, row, got[0])
			}
		}

	})
}

// TestAccountDiscountStore_ListByTargetUUID verifies namespace scoping, optional status and newest-first ordering.
func TestAccountDiscountStore_ListByTargetUUID(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		row := discountRow(6, types.DiscountStatusPending)
		for _, status := range []types.DiscountStatus{"", types.DiscountStatusExpired} {
			where := " WHERE (target_uuid = 'namespace')"
			row.Status = status
			if status != "" {
				where += " AND (status = 'expired')"
			}
			h.expectList(discountListExpectation{where: where, per: 10, page: 1, total: 1, rows: []database.AccountDiscount{row}})
			got, total, err := h.store.ListByTargetUUID(h.ctx, types.DiscountNamespaceFilter{TargetUUID: "namespace", Status: status, Per: 10, Page: 1})
			require.NoError(h.t, err)
			require.Equal(h.t, 1, total)
			require.Equal(h.t, []database.AccountDiscount{row}, got)
		}

	})
}

// TestAccountDiscountStore_GetEffectiveByTargetUUID pins inclusive effective-window predicates and database no-row mapping.
func TestAccountDiscountStore_GetEffectiveByTargetUUID(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		row := discountRow(7, types.DiscountStatusPending)
		for _, at := range []int64{row.StartAt, discountMockClock.Unix(), row.EndAt} {
			suffix := fmt.Sprintf(" WHERE (target_uuid = 'namespace') AND (status IN ('pending', 'active')) AND (start_at <= %d) AND (end_at >= %d) ORDER BY \"id\" DESC LIMIT 1", at, at)
			h.mock.ExpectQuery(h.selectSQL(suffix)).WillReturnRows(discountRows(row))
			got, err := h.store.GetEffectiveByTargetUUID(h.ctx, "namespace", at)
			require.NoError(h.t, err)
			require.Equal(h.t, row, *got)
		}
		at := row.EndAt + 1
		suffix := fmt.Sprintf(" WHERE (target_uuid = 'missing') AND (status IN ('pending', 'active')) AND (start_at <= %d) AND (end_at >= %d) ORDER BY \"id\" DESC LIMIT 1", at, at)
		h.mock.ExpectQuery(h.selectSQL(suffix)).WillReturnRows(discountRows())
		_, err := h.store.GetEffectiveByTargetUUID(h.ctx, "missing", at)
		require.ErrorIs(h.t, err, errorx.ErrDatabaseNoRows)

	})
}

// TestAccountDiscountStore_RefreshStatus verifies ordered global expiry and per-target candidate selection, without asserting database execution results.
func TestAccountDiscountStore_RefreshStatus(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		for range 2 {
			h.mock.ExpectBegin()
			h.expectRefresh(nil)
			h.mock.ExpectCommit()
			require.NoError(h.t, h.store.RefreshStatus(h.ctx))
		}

	})
}

// TestAccountDiscountStore_RefreshStatusSurvivesDuplicateEffectiveWindows verifies ordered global expiry and per-target candidate selection, without asserting database execution results.
func TestAccountDiscountStore_RefreshStatusSurvivesDuplicateEffectiveWindows(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		for range 2 {
			h.mock.ExpectBegin()
			h.expectRefresh(nil)
			h.mock.ExpectCommit()
			require.NoError(h.t, h.store.RefreshStatus(h.ctx))
		}

	})
}

// TestAccountDiscountStore_ListHonorsPagination checks explicit page limits, offsets, unbounded pages and independent count totals.
func TestAccountDiscountStore_ListHonorsPagination(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		for _, tc := range []struct{ per, page, size int }{{5, 1, 5}, {5, 3, 2}, {0, 1, 12}} {
			rows := make([]database.AccountDiscount, tc.size)
			for i := range rows {
				rows[i] = discountRow(int64(12-i), types.DiscountStatusPending)
			}
			h.expectList(discountListExpectation{per: tc.per, page: tc.page, total: 12, rows: rows})
			got, total, err := h.store.List(h.ctx, types.DiscountFilter{Per: tc.per, Page: tc.page})
			require.NoError(h.t, err)
			require.Equal(h.t, 12, total)
			require.Equal(h.t, rows, got)
		}
		row := discountRow(1, types.DiscountStatusPending)
		h.expectList(discountListExpectation{where: " WHERE (target_uuid = 'namespace')", per: 10, page: 1, total: 1, rows: []database.AccountDiscount{row}})
		got, total, err := h.store.ListByTargetUUID(h.ctx, types.DiscountNamespaceFilter{TargetUUID: "namespace", Per: 10, Page: 1})
		require.NoError(h.t, err)
		require.Equal(h.t, 1, total)
		require.Len(h.t, got, 1)

	})
}

// TestAccountDiscountStore_RefreshStatusSurvivesConcurrentActivation injects an active-slot conflict and verifies savepoint cleanup, commit and retry.
func TestAccountDiscountStore_RefreshStatusSurvivesConcurrentActivation(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		for i := range 3 {
			h.mock.ExpectBegin()
			var conflict error
			if i == 0 {
				conflict = errors.New("duplicate key value violates unique constraint uq_account_discount_target_active")
			}
			h.expectRefresh(conflict)
			h.mock.ExpectCommit()
			require.NoError(h.t, h.store.RefreshStatus(h.ctx))
		}
		// Unrelated activation failures must still abort and propagate.
		h.mock.ExpectBegin()
		h.expectRefresh(errors.New("activation unavailable"))
		h.mock.ExpectRollback()
		require.ErrorContains(h.t, h.store.RefreshStatus(h.ctx), "activation unavailable")

	})
}

// TestAccountDiscountStore_Revoke checks eligible states, exact status writes, missing rows and rejected historical changes.
func TestAccountDiscountStore_Revoke(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		for _, status := range []types.DiscountStatus{types.DiscountStatusPending, types.DiscountStatusActive, types.DiscountStatusRevoked, types.DiscountStatusExpired} {
			stored := discountRow(8, status)
			h.mock.ExpectBegin()
			h.mock.ExpectQuery(h.selectSQL(" WHERE (id = 8) FOR UPDATE")).WillReturnRows(discountRows(stored))
			if status == types.DiscountStatusExpired || status == types.DiscountStatusRevoked {
				h.mock.ExpectRollback()
				_, err := h.store.Revoke(h.ctx, 8)
				require.ErrorIs(h.t, err, types.ErrDiscountNotRevocable)
				continue
			}
			want := stored
			want.Status = types.DiscountStatusRevoked
			want.UpdatedAt = time.Now()
			h.mock.ExpectExec(h.core.NewUpdate().Model(&want).Column("status", "updated_at").WherePK().String()).WillReturnResult(sqlmock.NewResult(0, 1))
			h.mock.ExpectCommit()
			got, err := h.store.Revoke(h.ctx, 8)
			require.NoError(h.t, err)
			require.Equal(h.t, want, *got)
		}
		h.mock.ExpectBegin()
		h.mock.ExpectQuery(h.selectSQL(" WHERE (id = 999) FOR UPDATE")).WillReturnError(sql.ErrNoRows)
		h.mock.ExpectRollback()
		_, err := h.store.Revoke(h.ctx, 999)
		require.ErrorIs(h.t, err, errorx.ErrDatabaseNoRows)

	})
}

// TestAccountDiscountStore_GetActiveByTargetUUID requires active status and namespace scoping, maps results and no-row failures.
func TestAccountDiscountStore_GetActiveByTargetUUID(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		row := discountRow(9, types.DiscountStatusActive)
		h.mock.ExpectQuery(h.selectSQL(` WHERE (target_uuid = 'namespace') AND (status = 'active') ORDER BY "id" DESC LIMIT 1`)).WillReturnRows(discountRows(row))
		got, err := h.store.GetActiveByTargetUUID(h.ctx, "namespace")
		require.NoError(h.t, err)
		require.Equal(h.t, row, *got)
		h.mock.ExpectQuery(h.selectSQL(` WHERE (target_uuid = 'other') AND (status = 'active') ORDER BY "id" DESC LIMIT 1`)).WillReturnRows(discountRows())
		_, err = h.store.GetActiveByTargetUUID(h.ctx, "other")
		require.ErrorIs(h.t, err, errorx.ErrDatabaseNoRows)

	})
}

// TestUpdateDiscountUsage verifies arithmetic SQL, no-op inputs and tolerated unknown codes without claiming persistence.
func TestUpdateDiscountUsage(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		for _, tc := range []struct {
			no       string
			savings  float64
			affected int64
		}{{"DS-2026-000001", 200, 1}, {"DS-2026-000001", 50, 1}, {"", 100, 0}, {"   ", 100, 0}, {"DS-2026-000001", 0, 0}, {"DS-2026-000001", -10, 0}, {"DS-1970-000001", 100, 0}} {
			h.mock.ExpectBegin()
			if tc.no != "" && tc.no != "   " && tc.savings > 0 {
				query := h.core.NewUpdate().Model((*database.AccountDiscount)(nil)).Set("used_amount = used_amount + ?", tc.savings).Set("updated_at = ?", discountMockClock).Where("no = ?", tc.no).String()
				h.mock.ExpectExec(query).WillReturnResult(sqlmock.NewResult(0, tc.affected))
			}
			h.mock.ExpectCommit()
			err := h.db.Core.RunInTx(h.ctx, nil, func(ctx context.Context, tx bun.Tx) error {
				return database.UpdateDiscountUsage(ctx, tx, tc.no, tc.savings)
			})
			require.NoError(h.t, err)
		}

	})
}

// TestAccountDiscountStore_UpdateRecomputesStatus checks window-derived status changes and preserves revoked or expired history.
func TestAccountDiscountStore_UpdateRecomputesStatus(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		for _, tc := range []struct {
			stored, want types.DiscountStatus
			start, end   int64
		}{
			{types.DiscountStatusActive, types.DiscountStatusPending, 7200, 10800},
			{types.DiscountStatusPending, types.DiscountStatusActive, -600, 600},
			{types.DiscountStatusActive, types.DiscountStatusExpired, -7200, -1},
			{types.DiscountStatusRevoked, types.DiscountStatusRevoked, -600, 600},
			{types.DiscountStatusExpired, types.DiscountStatusExpired, -600, 600},
			{types.DiscountStatusPending, types.DiscountStatusActive, 0, 600},
			{types.DiscountStatusActive, types.DiscountStatusActive, -600, 0},
		} {
			stored := discountRow(10, tc.stored)
			want := stored
			want.StartAt = discountMockClock.Unix() + tc.start
			want.EndAt = discountMockClock.Unix() + tc.end
			want.Status = tc.want
			h.expectUpdate(stored, want, nil)
			got, err := h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: 10, StartAt: &want.StartAt, EndAt: &want.EndAt})
			require.NoError(h.t, err)
			require.Equal(h.t, tc.want, got.Status)
			require.Equal(h.t, want.StartAt, got.StartAt)
		}

	})
}

// TestAccountDiscountStore_UpdateDoesNotLoseConcurrentEdits verifies the row is re-read after locking and the patch preserves a newer name and savings.
func TestAccountDiscountStore_UpdateDoesNotLoseConcurrentEdits(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		// The first query returns only target_uuid; all mutable fields must come from the later FOR UPDATE read.
		stored := discountRow(11, types.DiscountStatusActive)
		stored.Name = "concurrent rename"
		stored.UsedAmount = 42
		want := stored
		want.Notes = "notes from this patch"
		h.expectUpdate(stored, want, nil)
		got, err := h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: 11, Notes: &want.Notes})
		require.NoError(h.t, err)
		require.Equal(h.t, stored.Name, got.Name)
		require.Equal(h.t, stored.UsedAmount, got.UsedAmount)
		require.Equal(h.t, want.Notes, got.Notes)

	})
}

// TestAccountDiscountStore_UpdateMergesEffectScopePerDimension pins the P0
// regression: a patch that omits the newer scope dimensions — the shape the
// current portal submits with a scenes-only effect_scope — must keep the
// stored model whitelist and pinned rates instead of wiping them, while an
// explicit any mode / empty rate slice still clears them, and a merged
// cross-dimension contradiction is rejected before any write.
func TestAccountDiscountStore_UpdateMergesEffectScopePerDimension(t *testing.T) {
	t.Parallel()
	runDiscountStoreTest(t, func(h *discountStoreMock) {

		stored := discountRow(5, types.DiscountStatusActive)
		stored.EffectScope = types.DiscountEffectScope{
			Scenes:     types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"15", "16"}},
			Models:     types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"deepseek-v3"}},
			ModelRates: []types.ModelRate{{Model: "deepseek-v3", Rate: 0.5}},
		}

		// the old-portal patch shape: effect_scope carries scenes only — the
		// model whitelist and the pinned rate must survive this edit
		scenesOnly := &types.DiscountEffectScope{
			Scenes: types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"15", "16"}},
		}
		want := stored
		h.expectUpdate(stored, want, nil)
		got, err := h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: stored.ID, EffectScope: scenesOnly})
		require.NoError(h.t, err)
		require.Equal(h.t, stored.EffectScope, got.EffectScope,
			"omitted model dimensions must keep their stored values")

		// an explicit any clears the whitelist; the pinned rate is kept and
		// stays valid because any-mode has no subset rule
		anyModels := &types.DiscountEffectScope{
			Models: types.RuleItem{Mode: types.RuleItemTypeAny},
		}
		want = stored
		want.EffectScope.Models = types.RuleItem{Mode: types.RuleItemTypeAny}
		h.expectUpdate(stored, want, nil)
		got, err = h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: stored.ID, EffectScope: anyModels})
		require.NoError(h.t, err)
		require.Equal(h.t, want.EffectScope, got.EffectScope)

		// an explicit empty slice clears the pinned rates; the whitelist is kept
		emptyRates := &types.DiscountEffectScope{
			ModelRates: []types.ModelRate{},
		}
		want = stored
		want.EffectScope.ModelRates = []types.ModelRate{}
		h.expectUpdate(stored, want, nil)
		got, err = h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: stored.ID, EffectScope: emptyRates})
		require.NoError(h.t, err)
		require.Equal(h.t, want.EffectScope, got.EffectScope)

		// a merged contradiction is rejected before any write: the patch drops
		// deepseek-v3 from the Models rule while the stored pinned rate for it
		// remains — only the merged scope can see that
		stored6 := discountRow(6, types.DiscountStatusActive)
		stored6.EffectScope = types.DiscountEffectScope{
			Scenes:     types.RuleItem{Mode: types.RuleItemTypeAny},
			Models:     types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"deepseek-v3"}},
			ModelRates: []types.ModelRate{{Model: "deepseek-v3", Rate: 0.5}},
		}
		h.mock.ExpectBegin()
		query := h.core.NewSelect().Model((*database.AccountDiscount)(nil)).Column("target_uuid").Where("id = ?", int64(6)).String()
		h.mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"target_uuid"}).AddRow(stored6.TargetUUID))
		h.expectTargetLock(stored6.TargetUUID)
		h.mock.ExpectQuery(h.selectSQL(fmt.Sprintf(" WHERE (id = %d) FOR UPDATE", stored6.ID))).WillReturnRows(discountRows(stored6))
		h.mock.ExpectRollback()
		_, err = h.store.Update(h.ctx, database.AccountDiscountUpdate{ID: 6, EffectScope: &types.DiscountEffectScope{
			Models: types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"gpt-4o"}},
		}})
		require.ErrorIs(h.t, err, types.ErrDiscountEffectScopeInvalid)

	})
}
