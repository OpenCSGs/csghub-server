package testutil

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/cryptox"
)

// storeSQLFixtureStep describes a query result or an affected row count.
type storeSQLFixtureStep struct {
	Group       string              `json:"group,omitempty"`
	Bindings    []sqlFixtureBinding `json:"bindings,omitempty"`
	Unordered   bool                `json:"unordered,omitempty"`
	Transaction string              `json:"tx,omitempty"`
	Error       string              `json:"error,omitempty"`
	PGError     map[string]string   `json:"pg_error,omitempty"`
	Args        []driver.Value      `json:"args,omitempty"`
	Alternates  []string            `json:"alternates,omitempty"`
	SQL         string              `json:"sql"`
	SQLRef      string              `json:"sql_ref,omitempty"`
	Columns     []string            `json:"columns,omitempty"`
	ColumnsRef  string              `json:"columns_ref,omitempty"`
	Rows        [][]driver.Value    `json:"rows,omitempty"`
	Affected    *int64              `json:"affected,omitempty"`
	result      *sqlFixtureResult
	groupIndex  int
}

// sqlFixtureResult preserves the affected count of the actual independent statement.
// Each expectation owns a separate result so concurrent callers cannot overwrite one another.
type sqlFixtureResult struct{ affected int64 }

// LastInsertId matches PostgreSQL fixtures, which obtain IDs through RETURNING.
func (r *sqlFixtureResult) LastInsertId() (int64, error) { return 0, nil }

// RowsAffected reports the count selected by the statement matcher.
func (r *sqlFixtureResult) RowsAffected() (int64, error) { return r.affected, nil }

// sqlFixtureBinding associates a captured dynamic SQL value with its runtime value.
type sqlFixtureBinding struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	// Slot optionally binds one placeholder without broadening unrelated dynamic fields.
	Slot *int `json:"slot,omitempty"`
}

// sqlFixtureContract binds values written by a test to subsequent mocked reads.
// In particular, encrypted credentials and generation timestamps must retain
// their actual runtime values instead of unrelated values from recorded rows.
type sqlFixtureContract struct {
	dynamic   bool
	mu        sync.Mutex
	values    map[string]string
	callbacks map[string]*sqlFixtureExpectation
	matchers  map[string]*sqlFixtureMatcher
	groups    map[string]*sqlFixtureGroup
	call      *sqlFixtureCall
}

// sqlFixtureMatcher avoids recompiling identical SQL regular expressions on every driver call.
type sqlFixtureMatcher struct {
	exact    string
	hasExact bool
	rawExpr  string
	once     sync.Once
	re       *regexp.Regexp
	compileE error
}

// match evaluates an expected fixture pattern against normalized actual SQL with
// identical semantics and error text to sqlmock.QueryMatcherRegexp.
func (m *sqlFixtureMatcher) match(actualNorm string) error {
	if m.hasExact {
		if actualNorm != m.exact {
			return fmt.Errorf(`could not match actual sql: "%s" with expected regexp "%s"`, actualNorm, m.rawExpr)
		}
		return nil
	}
	m.once.Do(func() {
		m.re, m.compileE = regexp.Compile(m.rawExpr)
	})
	if m.compileE != nil {
		return m.compileE
	}
	if !m.re.MatchString(actualNorm) {
		return fmt.Errorf(`could not match actual sql: "%s" with expected regexp "%s"`, actualNorm, m.re.String())
	}
	return nil
}

// normalizeSQLWhitespace collapses whitespace identically to sqlmock's stripQuery
// without allocating when the query is already normalized.
func normalizeSQLWhitespace(q string) string {
	trimmed := strings.TrimSpace(q)
	prevSpace := false
	clean := true
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c == ' ' {
			if prevSpace {
				clean = false
				break
			}
			prevSpace = true
		} else if c == '\t' || c == '\n' || c == '\f' || c == '\r' {
			clean = false
			break
		} else {
			prevSpace = false
		}
	}
	if clean {
		return trimmed
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	inSpace := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r' {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteByte(c)
	}
	return b.String()
}

// sqlFixtureCall stages one driver's accepted match without changing fixture state.
type sqlFixtureCall struct {
	args    []driver.NamedValue
	pattern string
	actual  string
}

// sqlFixtureExpectation separates repeatable validation from one accepted execution.
type sqlFixtureExpectation struct {
	validate func(string, []driver.NamedValue) error
	apply    func(string) error
}

// sqlFixtureGroup permits each independent statement once within one ordered slot range.
// Begin/Commit/Rollback and every statement outside the range retain strict ordering.
type sqlFixtureGroup struct {
	steps []storeSQLFixtureStep
	used  map[int]bool
}

// groupStep resolves the actual statement and rejects missing or duplicate group members.
func (c *sqlFixtureContract) groupStep(step storeSQLFixtureStep, actual string) (storeSQLFixtureStep, error) {
	if step.Group == "" {
		return step, nil
	}
	group := c.groups[step.Group]
	for i, candidate := range group.steps {
		if !group.used[i] && sqlmock.QueryMatcherRegexp.Match("^"+sqlFixturePattern(candidate.SQL)+"$", actual) == nil {
			return candidate, nil
		}
	}
	return step, fmt.Errorf("unexpected or repeated statement in independent SQL group %q: %s", step.Group, actual)
}

// newSQLFixtureContract validates independent ranges without relaxing transaction order.
func newSQLFixtureContract(t *testing.T, steps []storeSQLFixtureStep) *sqlFixtureContract {
	t.Helper()
	contract := &sqlFixtureContract{
		values:    make(map[string]string),
		callbacks: make(map[string]*sqlFixtureExpectation),
		matchers:  make(map[string]*sqlFixtureMatcher, len(steps)),
		groups:    make(map[string]*sqlFixtureGroup),
	}
	last := make(map[string]int)
	for i, step := range steps {
		contract.dynamic = contract.dynamic || len(step.Bindings) > 0 || step.Group != ""
		if step.Group == "" {
			continue
		}
		require.Empty(t, step.Transaction, "transaction boundaries cannot belong to an independent statement group")
		require.Empty(t, step.Args, "independent groups require literal SQL arguments")
		group := contract.groups[step.Group]
		if group == nil {
			group = &sqlFixtureGroup{used: make(map[int]bool)}
			contract.groups[step.Group] = group
		} else {
			require.Equal(t, last[step.Group]+1, i, "independent statements must occupy a contiguous range")
			require.Equal(t, group.steps[0].Affected == nil, step.Affected == nil, "independent groups cannot mix queries and executions")
			require.Equal(t, group.steps[0].Error, step.Error, "independent groups require the same error behavior")
			require.Equal(t, group.steps[0].PGError, step.PGError, "independent groups require the same PostgreSQL error fields")
		}
		last[step.Group] = i
		step.groupIndex = len(group.steps)
		group.steps = append(group.steps, step)
	}
	return contract
}

// Match probes SQL, arguments and identities without consuming a fixture step.
// sqlmock can probe an unordered expectation more than once for one driver call.
func (c *sqlFixtureContract) Match(expected, actual string) error {
	actualNorm := normalizeSQLWhitespace(actual)
	if matcher := c.matchers[expected]; matcher != nil {
		if err := matcher.match(actualNorm); err != nil {
			return err
		}
	} else if err := sqlmock.QueryMatcherRegexp.Match(expected, actual); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	expectation := c.callbacks[expected]
	if expectation == nil {
		return nil
	}
	if c.call == nil {
		return errors.New("dynamic SQL fixture requires a scoped driver call")
	}
	// Each registration has a unique pattern, including repeated literal SQL.
	c.call.pattern, c.call.actual = "", actualNorm
	if err := expectation.validate(c.call.actual, c.call.args); err != nil {
		return err
	}
	c.call.pattern = expected
	return nil
}

// beginCall supplies the arguments unavailable to sqlmock's QueryMatcher interface.
func (c *sqlFixtureContract) beginCall(args []driver.NamedValue) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.call = &sqlFixtureCall{args: args}
}

// finishCall publishes only a fully accepted match, including configured SQL errors.
func (c *sqlFixtureContract) finishCall() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	call := c.call
	c.call = nil
	if call == nil || call.pattern == "" {
		return nil
	}
	if err := c.callbacks[call.pattern].apply(call.actual); err != nil {
		return err
	}
	delete(c.callbacks, call.pattern)
	return nil
}

// register defers row construction until preceding writes have supplied their values.
func (c *sqlFixtureContract) register(t *testing.T, pattern string, step storeSQLFixtureStep, rows *sqlmock.Rows, clock time.Time) {
	t.Helper()
	if !c.dynamic {
		c.fillRows(t, rows, step, clock)
		return
	}
	expectation := &sqlFixtureExpectation{}
	expectation.validate = func(actual string, args []driver.NamedValue) error {
		selected, err := c.groupStep(step, actual)
		if err != nil {
			return err
		}
		if err := sqlFixtureMatchArguments(step.Args, args); err != nil {
			return err
		}
		if len(selected.Bindings) == 0 {
			return nil
		}
		preview := sqlFixtureContract{values: maps.Clone(c.values)}
		return preview.bind(selected, actual)
	}
	expectation.apply = func(actual string) error {
		selected, err := c.groupStep(step, actual)
		if err != nil {
			return err
		}
		if err := c.bind(selected, actual); err != nil {
			return err
		}
		if selected.Group != "" {
			c.groups[selected.Group].used[selected.groupIndex] = true
		}
		if rows != nil {
			*rows = *sqlmock.NewRows(selected.Columns)
		}
		if step.result != nil && selected.Affected != nil {
			step.result.affected = *selected.Affected
		}
		c.fillRows(t, rows, selected, clock)
		return nil
	}
	c.callbacks[pattern] = expectation
}

// sqlFixtureMatchArguments is the sole value matcher for dynamic fixture calls.
// sqlmock receives AnyArg guards afterward, so it cannot reject a committed probe.
func sqlFixtureMatchArguments(expected []driver.Value, actual []driver.NamedValue) error {
	if len(expected) != len(actual) {
		return fmt.Errorf("expected %d arguments, got %d", len(expected), len(actual))
	}
	for i, value := range expected {
		if matcher, ok := value.(sqlmock.Argument); ok {
			if !matcher.Match(actual[i].Value) {
				return fmt.Errorf("argument %d did not match", i+1)
			}
			continue
		}
		if named, ok := value.(sql.NamedArg); ok {
			if named.Name != actual[i].Name {
				return fmt.Errorf("argument %d name did not match", i+1)
			}
			value = named.Value
		} else if actual[i].Ordinal != i+1 {
			return fmt.Errorf("argument %d ordinal did not match", i+1)
		}
		converted, err := driver.DefaultParameterConverter.ConvertValue(value)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(converted, actual[i].Value) {
			return fmt.Errorf("argument %d did not match", i+1)
		}
	}
	return nil
}

// fillRows decodes a fresh result set after any relevant runtime bindings are available.
func (c *sqlFixtureContract) fillRows(t *testing.T, rows *sqlmock.Rows, step storeSQLFixtureStep, clock time.Time) {
	t.Helper()
	if rows == nil {
		return
	}
	for _, recorded := range step.Rows {
		require.Len(t, recorded, len(step.Columns))
		values := make([]driver.Value, len(recorded))
		for i, cell := range recorded {
			values[i] = c.value(t, cell, clock)
		}
		rows.AddRow(values...)
	}
}

// bind associates placeholder values with this statement's actual runtime values.
func (c *sqlFixtureContract) bind(step storeSQLFixtureStep, actual string) error {
	if len(step.Bindings) == 0 {
		return nil
	}
	// Extract runtime bindings from the same exact alternative that matched the query.
	for _, alternate := range step.Alternates {
		if sqlmock.QueryMatcherRegexp.Match("^"+sqlFixturePattern(alternate)+"$", actual) == nil {
			step.SQL = alternate
			break
		}
	}
	var expression strings.Builder
	last := 0
	for i, slot := range sqlFixtureSlotPattern.FindAllStringIndex(step.SQL, -1) {
		expression.WriteString(regexp.QuoteMeta(step.SQL[last:slot[0]]))
		_, _ = fmt.Fprintf(&expression, "(?P<fixture%d>%s)", i, sqlFixturePattern(step.SQL[slot[0]:slot[1]]))
		last = slot[1]
	}
	expression.WriteString(regexp.QuoteMeta(step.SQL[last:]))
	pattern := regexp.MustCompile("^" + expression.String() + "$")
	matches := pattern.FindStringSubmatch(actual)
	if matches == nil {
		return fmt.Errorf("SQL fixture binding pattern did not match %q", actual)
	}
	// Validate the complete statement before changing any previously captured value.
	pending := make(map[string]string, len(step.Bindings))
	for i, binding := range step.Bindings {
		key, err := sqlFixtureBindingKey(binding.Kind, binding.Value)
		if err != nil {
			return err
		}
		slot := i
		if binding.Slot != nil {
			slot = *binding.Slot
		}
		index := pattern.SubexpIndex(fmt.Sprintf("fixture%d", slot))
		if index < 0 {
			return fmt.Errorf("missing SQL fixture binding %d", i)
		}
		if binding.Kind == "savepoint" || binding.Kind == "uuid4" {
			previous, ok := pending[key]
			if !ok {
				previous, ok = c.values[key]
			}
			if ok && previous != matches[index] {
				return fmt.Errorf("%s identifier changed: want %s, got %s", binding.Kind, previous, matches[index])
			}
		}
		pending[key] = matches[index]
	}
	for key, value := range pending {
		c.values[key] = value
	}
	return nil
}

// sqlFixtureTime accepts PostgreSQL literals and JSON-encoded driver timestamps.
func sqlFixtureTime(value string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported SQL fixture timestamp %q", value)
}

// sqlFixtureBindingKey normalizes timestamps and integer aliases across driver encodings.
func sqlFixtureBindingKey(kind, value string) (string, error) {
	switch kind {
	case "timestamp":
		parsed, err := sqlFixtureTime(value)
		if err != nil {
			return "", err
		}
		return "time:" + strconv.FormatInt(parsed.UnixMicro(), 10), nil
	case "unix", "unixnano":
		return "number:" + value, nil
	default:
		return "string:" + value, nil
	}
}

// value reuses dynamic values from earlier writes while preserving SQL driver types.
func (c *sqlFixtureContract) value(t *testing.T, cell any, clock time.Time) driver.Value {
	t.Helper()
	if number, ok := cell.(json.Number); ok {
		if actual, found := c.values["number:"+number.String()]; found {
			parsed, err := strconv.ParseInt(actual, 10, 64)
			require.NoError(t, err)
			return parsed
		}
	}
	if object, ok := cell.(map[string]any); ok {
		if timestamp, ok := object["time"].(string); ok {
			key, err := sqlFixtureBindingKey("timestamp", timestamp)
			require.NoError(t, err)
			if actual, found := c.values[key]; found {
				parsed, err := sqlFixtureTime(actual)
				require.NoError(t, err)
				return parsed
			}
		}
	}
	value := storeFixtureDriverValue(t, cell, clock)
	// JSON payloads and text columns can contain nested encrypted credentials.
	replace := func(text string) string {
		for key, actual := range c.values {
			if original, ok := strings.CutPrefix(key, "string:"); ok {
				text = strings.ReplaceAll(text, original, actual)
			}
		}
		return text
	}
	switch value := value.(type) {
	case string:
		return replace(value)
	case []byte:
		return []byte(replace(string(value)))
	default:
		return value
	}
}

// SQLFixtures loads inline or shared SQL contracts without sharing mutable test state.
// Inline documents are indexed once; shared definitions select a test before decoding.
type SQLFixtures struct {
	load        func() (sqlFixtureIndex, error)
	definitions *SQLFixtureDefinitions
}

// SQLFixtureDefinitions reuses exact SQL and column lists within one test file.
// Tests maps test names and editions to independent JSON step arrays, decoded only on use.
type SQLFixtureDefinitions struct {
	Queries map[string]string
	Columns map[string][]string
	Tests   map[string]map[string]string
}

// SQLFixtureCase binds one independently constructed scenario to its fixture name.
type SQLFixtureCase struct {
	Name string
	Run  func()
}

// RunCases reconstructs setup and mutable state inside each selected subtest.
// The fixture manifest and declared cases must agree, preventing silent coverage loss.
func (fixtures *SQLFixtures) RunCases(t *testing.T, build func(*testing.T) []SQLFixtureCase) {
	t.Helper()
	prefix := t.Name() + "/"
	var names []string
	if fixtures.definitions != nil {
		for name := range fixtures.definitions.Tests {
			if strings.HasPrefix(name, prefix) {
				names = append(names, strings.TrimPrefix(name, prefix))
			}
		}
	} else {
		index, err := fixtures.load()
		require.NoError(t, err)
		for name := range index {
			if strings.HasPrefix(name, prefix) {
				names = append(names, strings.TrimPrefix(name, prefix))
			}
		}
	}
	slices.Sort(names)
	require.NotEmpty(t, names, "missing subtest fixtures for %s", t.Name())
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			cases := make(map[string]func())
			for _, scenario := range build(t) {
				key := sqlFixtureCaseName(scenario.Name)
				_, duplicate := cases[key]
				require.False(t, duplicate, "duplicate subtest %s", key)
				require.NotNil(t, scenario.Run, "missing subtest body for %s", key)
				cases[key] = scenario.Run
			}
			require.ElementsMatch(t, names, slices.Collect(maps.Keys(cases)), "subtest fixture manifest differs from declared scenarios")
			cases[name]()
		})
	}
}

// sqlFixtureCaseName matches testing's whitespace and non-printable name escaping.
func sqlFixtureCaseName(name string) string {
	var normalized strings.Builder
	for _, r := range name {
		switch {
		case unicode.IsSpace(r):
			normalized.WriteByte('_')
		case !strconv.IsPrint(r):
			quoted := strconv.QuoteRune(r)
			normalized.WriteString(quoted[1 : len(quoted)-1])
		default:
			normalized.WriteRune(r)
		}
	}
	return normalized.String()
}

// sqlFixtureIndex maps test name and edition to raw SQL steps.
type sqlFixtureIndex map[string]map[string]json.RawMessage

// NewSQLFixtures prepares lazy decoding of JSON stored in the calling test file.
func NewSQLFixtures(source string) *SQLFixtures {
	return &SQLFixtures{load: sync.OnceValues(func() (sqlFixtureIndex, error) {
		var index sqlFixtureIndex
		err := json.Unmarshal([]byte(source), &index)
		return index, err
	})}
}

// NewSharedSQLFixtures snapshots reusable definitions without parsing any step arrays.
// Caller mutations cannot alter the stored contract or a later test's expectations.
func NewSharedSQLFixtures(definitions SQLFixtureDefinitions) *SQLFixtures {
	definitions.Queries = maps.Clone(definitions.Queries)
	definitions.Columns = maps.Clone(definitions.Columns)
	for name, columns := range definitions.Columns {
		definitions.Columns[name] = slices.Clone(columns)
	}
	definitions.Tests = maps.Clone(definitions.Tests)
	for name, editions := range definitions.Tests {
		definitions.Tests[name] = maps.Clone(editions)
	}
	return &SQLFixtures{definitions: &definitions}
}

// source selects one edition before decoding, preserving the default-edition fallback.
func (fixtures *SQLFixtures) source(name, edition string) (io.Reader, error) {
	if fixtures.definitions != nil {
		editions := fixtures.definitions.Tests[name]
		source, ok := editions[edition]
		if !ok {
			source, ok = editions["default"]
		}
		if !ok {
			return nil, fmt.Errorf("missing SQL fixture for %s (%s)", name, edition)
		}
		return strings.NewReader(source), nil
	}
	index, err := fixtures.load()
	if err != nil {
		return nil, err
	}
	editions := index[name]
	raw, ok := editions[edition]
	if !ok {
		raw, ok = editions["default"]
	}
	if !ok {
		return nil, fmt.Errorf("missing SQL fixture for %s (%s)", name, edition)
	}
	return bytes.NewReader(raw), nil
}

// steps decodes private rows, arguments and bindings and resolves only explicit references.
func (fixtures *SQLFixtures) steps(name, edition string) ([]storeSQLFixtureStep, error) {
	source, err := fixtures.source(name, edition)
	if err != nil {
		return nil, err
	}
	var steps []storeSQLFixtureStep
	decoder := json.NewDecoder(source)
	decoder.UseNumber()
	if err := decoder.Decode(&steps); err != nil {
		return nil, err
	}
	for i := range steps {
		if err := steps[i].resolve(fixtures.definitions); err != nil {
			return nil, fmt.Errorf("SQL fixture %s (%s), step %d: %w", name, edition, i, err)
		}
	}
	return steps, nil
}

// resolve restores the original literal contract and copies shared columns before use.
// Missing or conflicting definitions fail instead of silently broadening SQL matching.
func (step *storeSQLFixtureStep) resolve(definitions *SQLFixtureDefinitions) error {
	if step.SQLRef != "" {
		if definitions == nil {
			return fmt.Errorf("SQL reference %q requires shared definitions", step.SQLRef)
		}
		query, ok := definitions.Queries[step.SQLRef]
		if !ok || strings.TrimSpace(query) == "" || step.SQL != "" {
			return fmt.Errorf("invalid or conflicting SQL reference %q", step.SQLRef)
		}
		step.SQL, step.SQLRef = query, ""
	}
	if step.ColumnsRef != "" {
		if definitions == nil {
			return fmt.Errorf("column reference %q requires shared definitions", step.ColumnsRef)
		}
		columns, ok := definitions.Columns[step.ColumnsRef]
		if !ok || len(columns) == 0 || step.Columns != nil {
			return fmt.Errorf("invalid or conflicting column reference %q", step.ColumnsRef)
		}
		step.Columns, step.ColumnsRef = slices.Clone(columns), ""
	}
	return nil
}

// NewBunDB loads the SQL contract for the test and active edition.
func (fixtures *SQLFixtures) NewBunDB(t *testing.T) *bun.DB {
	t.Helper()
	steps, err := fixtures.steps(t.Name(), config.Edition)
	require.NoError(t, err)
	contract := newSQLFixtureContract(t, steps)
	db, mock := NewMockBunDB(t, contract)
	bun.WithDiscardUnknownColumns()(db)
	if len(steps) > 0 && steps[0].Unordered {
		for _, step := range steps {
			require.Empty(t, step.Transaction, "transaction fixtures must verify statement order")
		}
		mock.MatchExpectationsInOrder(false)
	}
	clock := time.Now().UTC()
	for _, step := range steps {
		step.expect(t, mock, clock, contract)
	}
	return db
}

// expect registers one statement with explicit runtime-value bindings.
func (step storeSQLFixtureStep) expect(t *testing.T, mock sqlmock.Sqlmock, clock time.Time, contract *sqlFixtureContract) {
	t.Helper()
	if step.Transaction != "" {
		step.expectTransaction(t, mock)
		return
	}
	patterns := []string{sqlFixturePattern(step.SQL)}
	if step.Group != "" {
		for _, member := range contract.groups[step.Group].steps {
			if member.SQL != step.SQL {
				patterns = append(patterns, sqlFixturePattern(member.SQL))
			}
		}
	}
	for _, alternate := range step.Alternates {
		patterns = append(patterns, sqlFixturePattern(alternate))
	}
	pattern := fmt.Sprintf("^(?P<fixture%d>)(?:%s)$", len(contract.callbacks), strings.Join(patterns, "|"))
	matcher := &sqlFixtureMatcher{rawExpr: normalizeSQLWhitespace(pattern)}
	if step.Group == "" && len(step.Alternates) == 0 && !strings.Contains(step.SQL, "{{") && strings.TrimSpace(step.SQL) == step.SQL {
		matcher.exact = normalizeSQLWhitespace(step.SQL)
		matcher.hasExact = true
	}
	contract.matchers[pattern] = matcher

	for i, arg := range step.Args {
		step.Args[i] = storeFixtureDriverValue(t, arg, clock)
	}
	args := slices.Clone(step.Args)
	if contract.dynamic {
		for i := range args {
			args[i] = sqlmock.AnyArg()
		}
	}
	if step.Affected != nil {
		step.result = &sqlFixtureResult{affected: *step.Affected}
		contract.register(t, pattern, step, nil, clock)
		expected := mock.ExpectExec(pattern)
		if len(step.Args) == 0 {
			expected.WithoutArgs()
		} else {
			expected.WithArgs(args...)
		}
		if err := step.failure(); err != nil {
			expected.WillReturnError(err)
		} else {
			expected.WillReturnResult(step.result)
		}
		return
	}
	expected := mock.ExpectQuery(pattern)
	if len(step.Args) == 0 {
		expected.WithoutArgs()
	} else {
		expected.WithArgs(args...)
	}
	if err := step.failure(); err != nil {
		contract.register(t, pattern, step, nil, clock)
		expected.WillReturnError(err)
		return
	}
	require.NotEmpty(t, step.Columns, "missing columns for %s", step.SQL)
	rows := sqlmock.NewRows(step.Columns)
	contract.register(t, pattern, step, rows, clock)
	expected.WillReturnRows(rows).RowsWillBeClosed()
}

var (
	sqlFixtureSlotPattern      = regexp.MustCompile(`\{\{[a-z0-9_]+\}\}`)
	sqlFixturePlaceholderRegex = strings.NewReplacer(
		regexp.QuoteMeta("{{timestamp}}"), `[0-9]{4}-[0-9]{2}-[0-9]{2}[ T][0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-][0-9]{2}:[0-9]{2})?`,
		regexp.QuoteMeta("{{date}}"), `[0-9]{4}-[0-9]{2}-[0-9]{2}`,
		regexp.QuoteMeta("{{unix}}"), `[0-9]{10}`,
		regexp.QuoteMeta("{{unixnano}}"), `[0-9]{19}`,
		regexp.QuoteMeta("{{http_port}}"), `[0-9]{1,5}`,
		regexp.QuoteMeta("{{savepoint}}"), `SP_[0-9a-f]{28}`,
		regexp.QuoteMeta("{{node_token_hash}}"), `[0-9a-f]{64}`,
		regexp.QuoteMeta("{{uuid4}}"), `[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`,
		regexp.QuoteMeta("{{ciphertext}}"), `(?:v1|v2:[A-Za-z0-9._-]+):[A-Za-z0-9_-]{32,}`,
		regexp.QuoteMeta("{{allocation_suffix}}"), `[a-z0-9]{12}`,
	)
)

// sqlFixturePattern keeps statement text literal except for explicit fixture placeholders.
func sqlFixturePattern(sql string) string {
	pattern := regexp.QuoteMeta(sql)
	if !strings.Contains(sql, "{{") {
		return pattern
	}
	return sqlFixturePlaceholderRegex.Replace(pattern)
}

// expectTransaction verifies transaction boundaries in their recorded order.
func (step storeSQLFixtureStep) expectTransaction(t *testing.T, mock sqlmock.Sqlmock) {
	t.Helper()
	err := step.failure()
	switch step.Transaction {
	case "begin":
		expectation := mock.ExpectBegin()
		if err != nil {
			expectation.WillReturnError(err)
		}
	case "commit":
		expectation := mock.ExpectCommit()
		if err != nil {
			expectation.WillReturnError(err)
		}
	case "rollback":
		expectation := mock.ExpectRollback()
		if err != nil {
			expectation.WillReturnError(err)
		}
	default:
		t.Fatalf("unknown transaction step: %s", step.Transaction)
	}
}

// sqlFixtureEncryptedArgument validates randomized ciphertext against its plaintext and key scope.
type sqlFixtureEncryptedArgument struct {
	ring      *cryptox.KeyRing
	plaintext string
	scope     []string
}

// Match rejects plaintext, corrupted ciphertext, wrong values, and credentials from another scope.
func (a sqlFixtureEncryptedArgument) Match(value driver.Value) bool {
	ciphertext, ok := value.(string)
	if !ok {
		return false
	}
	plaintext, err := a.ring.DecryptString(ciphertext, a.scope...)
	return err == nil && plaintext == a.plaintext
}

// fixtureEncryptedArgument builds a semantic argument matcher instead of fixing a random AES nonce.
func fixtureEncryptedArgument(t *testing.T, source map[string]any) sqlFixtureEncryptedArgument {
	t.Helper()
	cfg, err := config.LoadConfig()
	require.NoError(t, err)
	var keyRing *config.CredentialKeyRing
	if strings.TrimSpace(cfg.Credential.MasterKeyBase64) == SQLFixtureCredentialMasterKey && len(cfg.Credential.PreviousMasterKeys) == 0 {
		decoded, decErr := base64.StdEncoding.DecodeString(SQLFixtureCredentialMasterKey)
		require.NoError(t, decErr)
		activeID := strings.TrimSpace(cfg.Credential.MasterKeyID)
		if activeID == "" {
			activeID = config.DefaultCredentialMasterKeyID
		}
		keyRing = &config.CredentialKeyRing{
			ActiveKeyID: activeID,
			ActiveKey:   decoded,
			Keys:        map[string][]byte{activeID: append([]byte(nil), decoded...)},
			OrderedIDs:  []string{activeID},
		}
	} else {
		keyRing, err = cfg.Credential.MasterKeyRing()
		require.NoError(t, err)
	}
	defer keyRing.Zero()
	ring, err := cryptox.NewKeyRing(cryptox.KeyRingConfig{
		ActiveKeyID: keyRing.ActiveKeyID,
		Keys:        keyRing.Keys,
		OrderedIDs:  keyRing.OrderedIDs,
		Salt:        []byte("csghub/credentials/storage/v1/salt"),
		InfoPrefix:  "csghub/credentials/storage/",
	})
	require.NoError(t, err)
	rawScope, ok := source["scope"].([]any)
	require.True(t, ok, "encrypted SQL argument requires a scope list")
	var scope []string
	for _, raw := range rawScope {
		value, ok := raw.(string)
		require.True(t, ok)
		scope = append(scope, value)
	}
	ciphertext, ok := source["value"].(string)
	require.True(t, ok)
	plaintext, err := ring.DecryptString(ciphertext, scope...)
	require.NoError(t, err, "the encrypted fixture must use the configured key and declared scope")
	return sqlFixtureEncryptedArgument{ring: ring, plaintext: plaintext, scope: scope}
}

// SQLFixtureCredentialMasterKey is the non-secret development key used to record SQL fixtures.
const SQLFixtureCredentialMasterKey = "b3BlbmNzZy1jcmVkZW50aWFsLWRldi1rZXktMDAwMDE="

const (
	sqlFixtureCredentialMasterKeyEnv    = "OPENCSG_CREDENTIAL_MASTER_KEY_BASE64"
	sqlFixtureCredentialMasterKeyIDEnv  = "OPENCSG_CREDENTIAL_MASTER_KEY_ID"
	sqlFixtureCredentialPreviousKeysEnv = "OPENCSG_CREDENTIAL_PREVIOUS_MASTER_KEYS"
)

// PinSQLFixtureCredentialsForTestMain pins the single-key SQL fixture env vars before
// parallel tests start and clears inherited rotation keys that would disable fixture mode.
func PinSQLFixtureCredentialsForTestMain() {
	if err := os.Setenv(sqlFixtureCredentialMasterKeyEnv, SQLFixtureCredentialMasterKey); err != nil {
		panic(err)
	}
	if err := os.Unsetenv(sqlFixtureCredentialMasterKeyIDEnv); err != nil {
		panic(err)
	}
	if err := os.Unsetenv(sqlFixtureCredentialPreviousKeysEnv); err != nil {
		panic(err)
	}
}

// UseSQLFixtureCredentials isolates fixture tests from deployment credentials.
// When the fixture key is already pinned (for example by TestMain) with default key ID
// and no previous keys set, it skips t.Setenv so parallel tests remain safe; otherwise
// t.Setenv pins and restores the caller's environment.
func UseSQLFixtureCredentials(t testing.TB) {
	t.Helper()
	current, ok := os.LookupEnv(sqlFixtureCredentialMasterKeyEnv)
	keyID, keyIDOK := os.LookupEnv(sqlFixtureCredentialMasterKeyIDEnv)
	prev, prevOK := os.LookupEnv(sqlFixtureCredentialPreviousKeysEnv)
	if ok && current == SQLFixtureCredentialMasterKey &&
		(!keyIDOK || strings.TrimSpace(keyID) == "" || strings.TrimSpace(keyID) == config.DefaultCredentialMasterKeyID) &&
		(!prevOK || strings.TrimSpace(prev) == "") {
		return
	}
	t.Setenv(sqlFixtureCredentialMasterKeyEnv, SQLFixtureCredentialMasterKey)
	t.Setenv(sqlFixtureCredentialMasterKeyIDEnv, config.DefaultCredentialMasterKeyID)
	t.Setenv(sqlFixtureCredentialPreviousKeysEnv, "")
}

// storeFixtureDriverValue preserves the SQL driver's numeric, timestamp, and byte types.
func storeFixtureDriverValue(t *testing.T, cell any, clock time.Time) any {
	t.Helper()
	switch value := cell.(type) {
	case json.Number:
		number, err := value.Int64()
		require.NoError(t, err)
		return number
	case map[string]any:
		if encrypted, ok := value["encrypted"].(map[string]any); ok {
			return fixtureEncryptedArgument(t, encrypted)
		}
		if offset, ok := value["clock_offset_us"].(json.Number); ok {
			microseconds, err := offset.Int64()
			require.NoError(t, err)
			return clock.Add(time.Duration(microseconds) * time.Microsecond)
		}
		if timestamp, ok := value["time"].(string); ok {
			parsed, err := time.Parse(time.RFC3339Nano, timestamp)
			require.NoError(t, err)
			return parsed
		}
		if number, ok := value["float"].(json.Number); ok {
			parsed, err := number.Float64()
			require.NoError(t, err)
			return parsed
		}
		if raw, ok := value["text"].(string); ok {
			return []byte(raw)
		}
		if encoded, ok := value["bytes"].(string); ok {
			decoded, err := base64.StdEncoding.DecodeString(encoded)
			require.NoError(t, err)
			return decoded
		}
		t.Fatalf("unsupported SQL fixture value: %v", value)
	}
	return cell
}

// NewSQLFixtureUUID produces deterministic IDs for tests that create several records.
func NewSQLFixtureUUID(name string) func() uuid.UUID {
	index := 0
	return func() uuid.UUID {
		index++
		return uuid.NewSHA1(uuid.NameSpaceOID, []byte(name+"/"+strconv.Itoa(index)))
	}
}

// NewMockBunDB creates an isolated SQL mock with Bun's PostgreSQL dialect.
// Callers configure query expectations, models, and hooks for their test.
// Fixture credentials are pinned, and active transactions enforce connection affinity.
// An optional matcher supports fixture bindings; the default remains strict SQL regex matching.
// Cleanup verifies expectations and closes the database automatically; callers
// must leave closing the database and setting its close expectation to this helper.
func NewMockBunDB(t testing.TB, matchers ...sqlmock.QueryMatcher) (*bun.DB, sqlmock.Sqlmock) {
	t.Helper()
	UseSQLFixtureCredentials(t)

	matcher := sqlmock.QueryMatcherRegexp
	if len(matchers) > 0 {
		matcher = matchers[0]
	}
	sqlDB, mock, err := newGuardedSQLMock(matcher)
	if err != nil {
		t.Fatalf("create SQL mock: %v", err)
	}
	db := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() {
		defer sqlMockScopes.Delete(sqlDB)
		t.Helper()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("SQL mock expectations: %v", err)
		}
		// SQL used outside an open transaction can acquire an additional connection.
		for range sqlDB.Stats().OpenConnections {
			mock.ExpectClose()
		}
		if err := db.Close(); err != nil {
			t.Errorf("close SQL mock database: %v", err)
		}
	})

	return db, mock
}

// SQLMockTransactionCapture exposes the observable effects of a test job producer.
type SQLMockTransactionCapture struct {
	Insert func(context.Context, *sql.Tx) error
	Count  func() int
}

// CheckSQLMockTransactionCapture verifies that invalid transactions never publish jobs.
// It uses actual database/sql transaction lifecycles over two isolated mock pools.
func CheckSQLMockTransactionCapture(t *testing.T, build func(*bun.DB) SQLMockTransactionCapture) {
	t.Helper()
	core, mock := NewMockBunDB(t)
	other, otherMock := NewMockBunDB(t)
	capture := build(core)
	otherMock.ExpectBegin()
	foreign, err := other.DB.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	for _, finish := range []string{"commit", "rollback"} {
		mock.ExpectBegin()
		tx, err := core.DB.BeginTx(t.Context(), nil)
		require.NoError(t, err)
		before := capture.Count()
		require.Error(t, capture.Insert(t.Context(), nil), "nil transaction")
		require.Equal(t, before, capture.Count(), "a nil transaction must not capture jobs")
		require.Error(t, capture.Insert(t.Context(), foreign), "foreign transaction")
		require.Equal(t, before, capture.Count(), "rejected transactions must not capture jobs")
		require.NoError(t, capture.Insert(t.Context(), tx), "active business transaction")
		require.Greater(t, capture.Count(), before)
		accepted := capture.Count()
		if finish == "commit" {
			mock.ExpectCommit()
			require.NoError(t, tx.Commit())
		} else {
			mock.ExpectRollback()
			require.NoError(t, tx.Rollback())
		}
		require.ErrorIs(t, capture.Insert(t.Context(), tx), sql.ErrTxDone, finish+" transaction")
		require.Equal(t, accepted, capture.Count(), "finished transactions must not capture jobs")
	}
	otherMock.ExpectRollback()
	require.NoError(t, foreign.Rollback())
}

// sqlFixtureSubtestTimeout bounds each isolated rerun without consuming the whole parent budget.
const sqlFixtureSubtestTimeout = 30 * time.Second

// sqlFixtureSubtestContext reserves half of a short parent deadline for reporting and cleanup.
// testing.T.Context is canceled by cleanup, so its deadline must be copied explicitly.
func sqlFixtureSubtestContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	budget := sqlFixtureSubtestTimeout
	if deadline, ok := t.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/2)
	}
	return context.WithTimeout(t.Context(), max(budget, time.Nanosecond))
}

// sqlFixtureSubtestCommand gives the child its own alarm before the context's hard kill.
// WaitDelay also bounds inherited output pipes if a child fails to close them.
func sqlFixtureSubtestCommand(ctx context.Context, name string) *exec.Cmd {
	parts := strings.Split(name, "/")
	for i, part := range parts {
		parts[i] = "^" + regexp.QuoteMeta(part) + "$"
	}
	budget := sqlFixtureSubtestTimeout
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline))
	}
	childTimeout := max(budget/2, time.Nanosecond)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run="+strings.Join(parts, "/"), "-test.count=2", "-test.v", "-test.timeout="+childTimeout.String())
	cmd.WaitDelay = min(time.Second, max(budget/4, time.Nanosecond))
	return cmd
}

// CheckSQLFixtureSubtestReruns executes selected scenarios without their siblings.
// Reusing the compiled binary preserves build tags; every child has bounded execution and cleanup.
// Each scenario runs in its own child process, so the children run in parallel.
func CheckSQLFixtureSubtestReruns(t *testing.T, names []string) {
	t.Helper()
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := sqlFixtureSubtestContext(t)
			defer cancel()
			cmd := sqlFixtureSubtestCommand(ctx, name)
			output, err := cmd.CombinedOutput()
			require.NoErrorf(t, err, "isolated subtest %s failed:\n%s", name, output)
			require.Contains(t, string(output), "--- PASS: "+name, "the selector must execute the intended subtest")
		})
	}
}

// SQLMockTupleJobs separates ordinary Store SQL tests from River persistence tests.
// Captured-producer tests verify events; actual River persistence is outside this adapter's contract.
type SQLMockTupleJobs struct {
	// DB identifies the pool whose active business transaction must own the enqueue.
	DB *bun.DB
}

// InsertRebacTupleJobsTx requires the Store to supply its active transaction.
func (jobs SQLMockTupleJobs) InsertRebacTupleJobsTx(ctx context.Context, tx *sql.Tx, _ []types.RebacTuple) error {
	if jobs.DB == nil {
		return errSQLMockTransactionScope
	}
	return ValidateSQLMockTransaction(ctx, jobs.DB.DB, tx)
}

// failure preserves PostgreSQL error codes and constraints for conflict-handling tests.
func (step storeSQLFixtureStep) failure() error {
	if step.PGError != nil {
		return fixturePostgresError(step.PGError)
	}
	if step.Error != "" {
		return errors.New(step.Error)
	}
	return nil
}

// fixturePostgresError uses pgdriver's ErrorResponse decoder to preserve its concrete
// error type without unsafe reflection or a PostgreSQL service. The net.Pipe peer
// rejects startup using https://www.postgresql.org/docs/current/protocol-message-formats.html.
func fixturePostgresError(fields map[string]string) error {
	client, server := net.Pipe()
	deadline := time.Now().Add(3 * time.Second)
	_ = client.SetDeadline(deadline)
	_ = server.SetDeadline(deadline)
	defer client.Close()
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		var header [4]byte
		if _, err := io.ReadFull(server, header[:]); err != nil {
			done <- err
			return
		}
		length := binary.BigEndian.Uint32(header[:])
		if length < 8 || length > 65536 {
			done <- fmt.Errorf("invalid startup length %d", length)
			return
		}
		if _, err := io.CopyN(io.Discard, server, int64(length)-4); err != nil {
			done <- err
			return
		}
		var payload bytes.Buffer
		for key, value := range fields {
			if len(key) != 1 {
				done <- fmt.Errorf("invalid PostgreSQL error field %q", key)
				return
			}
			payload.WriteByte(key[0])
			payload.WriteString(value)
			payload.WriteByte(0)
		}
		payload.WriteByte(0)
		message := make([]byte, 5+payload.Len())
		message[0] = 'E'
		binary.BigEndian.PutUint32(message[1:5], uint32(4+payload.Len()))
		copy(message[5:], payload.Bytes())
		_, err := server.Write(message)
		done <- err
	}()
	connector := pgdriver.NewConnector(pgdriver.WithInsecure(true), pgdriver.WithUser("sqlmock"),
		pgdriver.WithDatabase("sqlmock"))
	connector.Config().Dialer = func(context.Context, string, string) (net.Conn, error) { return client, nil }
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	conn, err := connector.Connect(ctx)
	if err == nil && conn != nil {
		_ = conn.Close()
	}
	if peerErr := <-done; peerErr != nil {
		return fmt.Errorf("encode PostgreSQL fixture error: %w", peerErr)
	}
	var decoded pgdriver.Error
	if !errors.As(err, &decoded) {
		return fmt.Errorf("decode PostgreSQL fixture error: %w", err)
	}
	return decoded
}
