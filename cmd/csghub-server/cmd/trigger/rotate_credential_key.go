package trigger

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"github.com/uptrace/bun/driver/pgdriver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/utils/cryptox"
)

const (
	rotateTableAll      = "all"
	rotateTableUpstream = "ai_gateway_upstreams"
	rotateTableQuota    = "account_access_token_quota"
	rotateTableToken    = "access_tokens"

	defaultRotateBatchSize   = 200
	defaultRotateBatchSleep  = 100 * time.Millisecond
	defaultRotateSampleCheck = 10

	maxRotateTxRetries   = 3
	baseRotateRetryDelay = 50 * time.Millisecond
)

type rotateTableRegistration struct {
	name     string
	order    int
	required bool
	build    func(r *credentialRotator, keyRing *config.CredentialKeyRing) (tableRotator, func(), error)
}

var editionRotateTableSpecs []rotateTableRegistration

func rotateTableFlagUsage() string {
	return fmt.Sprintf("Target table to rotate (all, %s)", strings.Join(rotateTableNames(), ", "))
}

func rotateTableSpecs() []rotateTableRegistration {
	specs := []rotateTableRegistration{
		{
			name:     rotateTableUpstream,
			order:    10,
			required: true,
			build: func(r *credentialRotator, _ *config.CredentialKeyRing) (tableRotator, func(), error) {
				return &storageTableRotator{
					rot: r,
					spec: storageTableSpec{
						table:      rotateTableUpstream,
						column:     "auth_header",
						selectCols: "id, auth_header AS ciphertext, llm_config_id AS owner_id",
						scope: func(row storageRotateRow) []string {
							return []string{database.CredentialPurposeUpstreamAPIKey, strconv.FormatInt(row.OwnerID, 10)}
						},
					},
				}, nil, nil
			},
		},
		{
			name:     rotateTableQuota,
			order:    20,
			required: true,
			build: func(r *credentialRotator, _ *config.CredentialKeyRing) (tableRotator, func(), error) {
				return &storageTableRotator{
					rot: r,
					spec: storageTableSpec{
						table:      rotateTableQuota,
						column:     "api_key",
						selectCols: "id, api_key AS ciphertext, token_id AS owner_id",
						scope: func(row storageRotateRow) []string {
							return []string{database.CredentialPurposeAPIKeyQuota, strconv.FormatInt(row.OwnerID, 10)}
						},
					},
				}, nil, nil
			},
		},
		{
			name:     rotateTableToken,
			order:    50,
			required: true,
			build: func(r *credentialRotator, _ *config.CredentialKeyRing) (tableRotator, func(), error) {
				return &storageTableRotator{
					rot: r,
					spec: storageTableSpec{
						table:          rotateTableToken,
						column:         "token",
						selectCols:     "id, token AS ciphertext, user_id AS owner_id, COALESCE(ns_uuid, '') AS ns_uuid, COALESCE(credential_kind, '') AS kind",
						withLookupHash: true,
						scope: func(row storageRotateRow) []string {
							return []string{database.CredentialPurposeAccessTokenPrefix + row.Kind, strconv.FormatInt(row.OwnerID, 10), row.NsUUID}
						},
					},
				}, nil, nil
			},
		},
	}
	specs = append(specs, editionRotateTableSpecs...)
	slices.SortFunc(specs, func(a, b rotateTableRegistration) int {
		return cmp.Compare(a.order, b.order)
	})
	return specs
}

func rotateTableNames() []string {
	specs := rotateTableSpecs()
	names := make([]string, 0, len(specs))
	for _, spec := range specs {
		names = append(names, spec.name)
	}
	return names
}

var (
	errCredentialRotationIncomplete = errors.New("credential key rotation incomplete")

	rotateKeyTableFlag     string
	rotateKeyBatchSizeFlag int
	rotateKeySleepFlag     time.Duration
	rotateKeyDryRunFlag    bool
	rotateKeySamplesFlag   int
)

func init() {
	rotateCredentialKeyCmd.Flags().StringVar(&rotateKeyTableFlag, "table", rotateTableAll, rotateTableFlagUsage())
	rotateCredentialKeyCmd.Flags().IntVar(&rotateKeyBatchSizeFlag, "batch-size", defaultRotateBatchSize,
		"Number of rows updated per transaction batch")
	rotateCredentialKeyCmd.Flags().DurationVar(&rotateKeySleepFlag, "sleep", defaultRotateBatchSleep,
		"Pause duration between batches to limit database load")
	rotateCredentialKeyCmd.Flags().BoolVar(&rotateKeyDryRunFlag, "dry-run", false,
		"Read-only preview: count pending rows and verify sample decryptions without modifying data (exits 0 even when pending > 0; only apply mode exits non-zero when remaining > 0)")
	rotateCredentialKeyCmd.Flags().IntVar(&rotateKeySamplesFlag, "sample-check", defaultRotateSampleCheck,
		"Number of rows per table (>= 1) to trial-decrypt during --dry-run and active-key sanity checks")
}

var rotateCredentialKeyCmd = &cobra.Command{
	Use:   "rotate-credential-key",
	Short: "Re-encrypt stored credentials from previous master keys to the active master key",
	Long: `Re-encrypts stored credentials across all master-key-protected tables in small,
idempotent, rate-limited batches using the configured credential keyring.

Required configuration:
  - OPENCSG_CREDENTIAL_MASTER_KEY_BASE64 (or TOML credential.master_key_base64):
    active 32-byte base64 master key.

Optional configuration:
  - OPENCSG_CREDENTIAL_MASTER_KEY_ID (or TOML credential.master_key_id):
    active key identifier (default: "v1").
  - OPENCSG_CREDENTIAL_PREVIOUS_MASTER_KEYS (or TOML credential.previous_master_keys):
    read-only historical keys ("<id>:<base64>,..."); required only while legacy
    ciphertexts encrypted under earlier keys remain in the database.

Preview mode (--dry-run) performs read-only pending counts, legacy sample decrypts,
and active-key sanity checks without mutating data, and exits 0 even when pending
rows remain.

Run final apply-mode verification only after all old-key writer instances and
in-flight writes have exited. After all batches complete, apply mode re-checks
pending counts across all target tables and exits non-zero whenever any legacy
row remains or verification is incomplete.`,
	// Override parent trigger PersistentPreRunE so rotation manages its own DB connection
	// and keyring lifecycle without requiring Git/Gitaly or global storageKeys caching.
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		return nil
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.LoadConfig()
		if err != nil {
			return err
		}
		opts := rotateKeyOptions{
			Table:       rotateKeyTableFlag,
			BatchSize:   rotateKeyBatchSizeFlag,
			Sleep:       rotateKeySleepFlag,
			DryRun:      rotateKeyDryRunFlag,
			SampleCheck: rotateKeySamplesFlag,
		}
		return runRotateCredentialKeyCommand(cmd.Context(), cmd.OutOrStdout(), cfg, opts)
	},
}

func runRotateCredentialKeyCommand(ctx context.Context, out io.Writer, cfg *config.Config, opts rotateKeyOptions) error {
	if cfg == nil {
		return errors.New("config is required")
	}
	if err := validateRotateKeyOptions(&opts); err != nil {
		return err
	}
	keyRing, err := cfg.Credential.MasterKeyRing()
	if err != nil {
		return fmt.Errorf("load credential master keyring: %w", err)
	}
	defer keyRing.Zero()

	initCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db, err := database.NewDB(initCtx, database.DBConfig{
		Dialect: database.DatabaseDialect(cfg.Database.Driver),
		DSN:     cfg.Database.DSN,
		// Background key rotation is a short-lived maintenance command that owns and zeroes its own keyring.
		DisableAuditHook:            true,
		SkipGlobalCredentialKeyInit: true,
	})
	if err != nil {
		slog.Error("failed to initialize database for key rotation", slog.Any("error", err))
		return fmt.Errorf("database initialization failed: %w", err)
	}
	defer func() { _ = db.Close() }()

	rotator, err := newCredentialRotator(db.BunDB, keyRing, opts)
	if err != nil {
		return err
	}
	defer rotator.Close()

	reports, err := rotator.Run(ctx)
	printRotateReports(out, rotateReportSummary{
		Edition:        config.Edition,
		ActiveKeyID:    keyRing.ActiveKeyID,
		Scope:          rotator.opts.Table,
		ExpectedTables: len(rotator.specs),
		DryRun:         opts.DryRun,
		Reports:        reports,
		Err:            err,
	})
	return err
}

type rotateKeyOptions struct {
	Table       string
	BatchSize   int
	Sleep       time.Duration
	DryRun      bool
	SampleCheck int
}

type rotateTableReport struct {
	Table         string
	SkippedTable  bool
	Verified      bool
	PendingBefore int64
	SampleChecked int64
	Scanned       int64
	Updated       int64
	Skipped       int64
	Remaining     int64
}

type credentialRotator struct {
	db              *bun.DB
	isPG            bool
	activeKeyID     string
	storageRing     *cryptox.KeyRing
	activeLookupKey []byte
	opts            rotateKeyOptions
	retryDelayFn    func(attempt int) time.Duration
	specs           []rotateTableRegistration
	specByName      map[string]rotateTableRegistration
	rotators        map[string]tableRotator
	cleanups        []func()
}

func newCredentialRotator(db *bun.DB, keyRing *config.CredentialKeyRing, opts rotateKeyOptions) (*credentialRotator, error) {
	return newCredentialRotatorWithSpecs(db, keyRing, opts, rotateTableSpecs())
}

func newCredentialRotatorWithSpecs(db *bun.DB, keyRing *config.CredentialKeyRing, opts rotateKeyOptions, specs []rotateTableRegistration) (*credentialRotator, error) {
	if db == nil {
		return nil, errors.New("database handle is required")
	}
	if keyRing == nil {
		return nil, errors.New("credential master keyring is required")
	}
	if err := validateRotateKeyOptions(&opts); err != nil {
		return nil, err
	}

	storageRing, err := cryptox.NewKeyRing(cryptox.KeyRingConfig{
		ActiveKeyID: keyRing.ActiveKeyID,
		Keys:        keyRing.Keys,
		OrderedIDs:  keyRing.OrderedIDs,
		Salt:        []byte(database.CredentialStorageSalt),
		InfoPrefix:  database.CredentialStorageInfoPrefix,
	})
	if err != nil {
		return nil, fmt.Errorf("init storage keyring: %w", err)
	}

	rot := &credentialRotator{
		db:              db,
		isPG:            db.Dialect().Name() == dialect.PG,
		activeKeyID:     keyRing.ActiveKeyID,
		storageRing:     storageRing,
		activeLookupKey: database.DeriveCredentialLookupKey(keyRing.ActiveKey),
		opts:            opts,
		specs:           specs,
		specByName:      make(map[string]rotateTableRegistration, len(specs)),
		rotators:        make(map[string]tableRotator, len(specs)),
	}
	for _, spec := range specs {
		tr, cleanup, buildErr := spec.build(rot, keyRing)
		if buildErr != nil {
			rot.Close()
			return nil, buildErr
		}
		rot.specByName[spec.name] = spec
		rot.rotators[spec.name] = tr
		if cleanup != nil {
			rot.cleanups = append(rot.cleanups, cleanup)
		}
	}
	return rot, nil
}

func (r *credentialRotator) Close() {
	if r == nil {
		return
	}
	r.storageRing.Zero()
	clear(r.activeLookupKey)
	for _, cleanup := range r.cleanups {
		cleanup()
	}
}

func validateRotateKeyOptions(opts *rotateKeyOptions) error {
	opts.Table = strings.TrimSpace(opts.Table)
	if opts.Table == "" {
		opts.Table = rotateTableAll
	}
	if opts.Table != rotateTableAll && !isSupportedRotateTable(opts.Table) {
		return fmt.Errorf("unsupported --table %q (allowed: all, %s)", opts.Table, strings.Join(rotateTableNames(), ", "))
	}
	if opts.BatchSize <= 0 {
		return fmt.Errorf("--batch-size must be positive, got %d", opts.BatchSize)
	}
	if opts.Sleep < 0 {
		return fmt.Errorf("--sleep must be non-negative, got %s", opts.Sleep)
	}
	if opts.SampleCheck <= 0 {
		return fmt.Errorf("--sample-check must be positive, got %d", opts.SampleCheck)
	}
	return nil
}

func isSupportedRotateTable(name string) bool {
	for _, spec := range rotateTableSpecs() {
		if spec.name == name {
			return true
		}
	}
	return false
}

func (r *credentialRotator) targetTables() []string {
	if r.opts.Table == rotateTableAll {
		tables := make([]string, 0, len(r.specs))
		for _, spec := range r.specs {
			tables = append(tables, spec.name)
		}
		return tables
	}
	return []string{r.opts.Table}
}

func (r *credentialRotator) Run(ctx context.Context) ([]rotateTableReport, error) {
	tables := r.targetTables()
	reports := make([]rotateTableReport, 0, len(tables))
	verifiedTables := 0

	for _, table := range tables {
		spec := r.specByName[table]
		exists, err := r.tableExists(ctx, table)
		if err != nil {
			return reports, fmt.Errorf("check table %s existence: %w", table, err)
		}
		if !exists {
			if r.opts.Table != rotateTableAll {
				return reports, fmt.Errorf("table %s does not exist in database", table)
			}
			if spec.required {
				return reports, fmt.Errorf("required table %s does not exist in database", table)
			}
			slog.InfoContext(ctx, "skipping absent optional table during key rotation", slog.String("table", table))
			reports = append(reports, rotateTableReport{Table: table, SkippedTable: true})
			continue
		}

		report, err := r.runTable(ctx, table)
		reports = append(reports, report)
		if err != nil {
			return reports, err
		}
		if report.Verified {
			verifiedTables++
		}
	}
	if verifiedTables == 0 {
		return reports, fmt.Errorf("%w: no target tables were verified", errCredentialRotationIncomplete)
	}
	if !r.opts.DryRun {
		totalRemaining, err := r.verifyFinalRemaining(ctx, reports)
		if err != nil {
			return reports, err
		}
		if totalRemaining > 0 {
			return reports, fmt.Errorf("%w: %d legacy row(s) remaining; ensure all old-key writers and in-flight writes have exited, then re-run until remaining is 0 before retiring previous master keys", errCredentialRotationIncomplete, totalRemaining)
		}
	}
	return reports, nil
}

func (r *credentialRotator) verifyFinalRemaining(ctx context.Context, reports []rotateTableReport) (int64, error) {
	for i := range reports {
		if !reports[i].SkippedTable {
			reports[i].Verified = false
		}
	}
	var totalRemaining int64
	for i := range reports {
		if reports[i].SkippedTable {
			continue
		}
		tr, ok := r.rotators[reports[i].Table]
		if !ok {
			return 0, fmt.Errorf("unsupported table %s", reports[i].Table)
		}
		if err := validateTableVersions(ctx, tr); err != nil {
			return 0, fmt.Errorf("final verification in %s: %w", reports[i].Table, err)
		}
		remaining, err := tr.countPending(ctx)
		if err != nil {
			return 0, fmt.Errorf("final verification count pending rows in %s: %w", reports[i].Table, err)
		}
		reports[i].Remaining = remaining
		reports[i].Verified = true
		totalRemaining += remaining
	}
	return totalRemaining, nil
}

func (r *credentialRotator) runTable(ctx context.Context, table string) (rotateTableReport, error) {
	report := rotateTableReport{Table: table}

	tr, ok := r.rotators[table]
	if !ok {
		return report, fmt.Errorf("unsupported table %s", table)
	}
	if r.opts.SampleCheck <= 0 {
		return report, fmt.Errorf("active-key sanity check in %s requires --sample-check >= 1, got %d", table, r.opts.SampleCheck)
	}

	pending, err := tr.countPending(ctx)
	if err != nil {
		return report, fmt.Errorf("count pending rows in %s: %w", table, err)
	}
	report.PendingBefore = pending

	if err := validateTableVersions(ctx, tr); err != nil {
		return report, err
	}

	if r.opts.DryRun {
		report.Remaining = pending
		if pending > 0 {
			checked, err := tr.sampleDecrypt(ctx, r.opts.SampleCheck, false)
			report.SampleChecked = checked
			if err != nil {
				return report, fmt.Errorf("dry-run sample decrypt in %s failed: %w", table, err)
			}
		}
		if _, err := tr.sampleDecrypt(ctx, r.opts.SampleCheck, true); err != nil {
			return report, fmt.Errorf("dry-run active-key sanity check in %s failed (possible reused master_key_id with different key bytes): %w", table, err)
		}
		report.Verified = true
		return report, nil
	}

	if _, err := tr.sampleDecrypt(ctx, r.opts.SampleCheck, true); err != nil {
		return report, fmt.Errorf("active-key sanity check in %s failed (possible reused master_key_id with different key bytes): %w", table, err)
	}

	if err := tr.rotate(ctx, &report); err != nil {
		return report, err
	}

	remaining, err := tr.countPending(ctx)
	if err != nil {
		return report, fmt.Errorf("verify remaining rows in %s: %w", table, err)
	}
	report.Remaining = remaining
	report.Verified = true
	return report, nil
}

func (r *credentialRotator) tableExists(ctx context.Context, table string) (bool, error) {
	var exists bool
	if r.isPG {
		err := r.db.NewRaw("SELECT to_regclass(?) IS NOT NULL", table).Scan(ctx, &exists)
		return exists, err
	}
	err := r.db.NewRaw("SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?)", table).Scan(ctx, &exists)
	return exists, err
}

func (r *credentialRotator) forUpdateClause() string {
	if r.isPG {
		return " FOR UPDATE"
	}
	return ""
}

func activePrefixArgs(ring *cryptox.KeyRing) (int, string) {
	prefix := ring.ActiveCiphertextPrefix()
	return utf8.RuneCountInString(prefix), prefix
}

func verifySampleCiphertext(ring *cryptox.KeyRing, ciphertext string, activeOnly bool, scope ...string) error {
	plain, meta, err := ring.DecryptWithMetadata(ciphertext, scope...)
	clear(plain)
	if err != nil {
		return err
	}
	if activeOnly && !meta.IsActiveKey {
		return fmt.Errorf("expected active key %q, decrypted with %s/%s", ring.ActiveKeyID(), meta.Version, meta.KeyID)
	}
	return nil
}

func (r *credentialRotator) bindSQL(query string) string {
	if !r.isPG {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 16)
	idx := 1
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(idx))
			idx++
			continue
		}
		b.WriteByte(query[i])
	}
	return b.String()
}

func (r *credentialRotator) pauseBatch(ctx context.Context) error {
	return waitWithContext(ctx, r.opts.Sleep)
}

func waitWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type sqlStateProvider interface {
	SQLState() string
}

func isRetryableTxError(err error) bool {
	if err == nil {
		return false
	}
	var pgErr pgdriver.Error
	if errors.As(err, &pgErr) {
		code := pgErr.Field('C')
		return code == "40P01" || code == "40001"
	}
	var stateErr sqlStateProvider
	if errors.As(err, &stateErr) {
		code := stateErr.SQLState()
		return code == "40P01" || code == "40001"
	}
	return false
}

type rotateBatchResult struct {
	nextCursor int64
	rowCount   int
	scanned    int64
	updated    int64
	skipped    int64
}

func (r *credentialRotator) runTxWithRetry(ctx context.Context, fn func(context.Context, bun.Tx) error) error {
	var err error
	for attempt := 0; attempt <= maxRotateTxRetries; attempt++ {
		err = r.db.RunInTx(ctx, nil, fn)
		if err == nil || !isRetryableTxError(err) || attempt == maxRotateTxRetries {
			return err
		}
		delay := baseRotateRetryDelay * time.Duration(1<<attempt)
		if r.retryDelayFn != nil {
			delay = r.retryDelayFn(attempt)
		}
		if waitErr := waitWithContext(ctx, delay); waitErr != nil {
			return waitErr
		}
	}
	return err
}

func (r *credentialRotator) runRotateBatches(ctx context.Context, report *rotateTableReport, runBatch func(context.Context, int64) (rotateBatchResult, error)) error {
	var cursor int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := runBatch(ctx, cursor)
		if err != nil {
			return err
		}
		report.Scanned += res.scanned
		report.Updated += res.updated
		report.Skipped += res.skipped
		if res.rowCount == 0 {
			return nil
		}
		cursor = res.nextCursor
		if res.rowCount < r.opts.BatchSize {
			return nil
		}
		if err := r.pauseBatch(ctx); err != nil {
			return err
		}
	}
}

func (r *credentialRotator) lookupDigest(plaintext string) string {
	return database.ComputeCredentialLookupDigest(r.activeLookupKey, plaintext)
}

type tableRotator interface {
	countPending(ctx context.Context) (int64, error)
	sampleDecrypt(ctx context.Context, limit int, activeOnly bool) (int64, error)
	rotate(ctx context.Context, report *rotateTableReport) error
}

type storageVersionValidator interface {
	validateVersions(ctx context.Context) error
}

func validateTableVersions(ctx context.Context, tr tableRotator) error {
	if v, ok := tr.(storageVersionValidator); ok {
		return v.validateVersions(ctx)
	}
	return nil
}

func prefixFilterExpr(column string, activeOnly bool) string {
	op := "<>"
	if activeOnly {
		op = "="
	}
	return fmt.Sprintf("SUBSTR(%s, 1, ?) %s ?", column, op)
}

type storageRotateRow struct {
	ID         int64  `bun:"id"`
	Ciphertext string `bun:"ciphertext"`
	OwnerID    int64  `bun:"owner_id"`
	NsUUID     string `bun:"ns_uuid"`
	Kind       string `bun:"kind"`
}

type storageTableSpec struct {
	table          string
	column         string
	selectCols     string
	withLookupHash bool
	scope          func(row storageRotateRow) []string
}

type storageTableRotator struct {
	rot  *credentialRotator
	spec storageTableSpec
}

func (s *storageTableRotator) filterWhere(activeOnly bool) string {
	return fmt.Sprintf(
		"credential_version = 1 AND %s IS NOT NULL AND %s <> '' AND %s",
		s.spec.column, s.spec.column, prefixFilterExpr(s.spec.column, activeOnly),
	)
}

func (s *storageTableRotator) validateVersions(ctx context.Context) error {
	var bad struct {
		ID      int64 `bun:"id"`
		Version int   `bun:"credential_version"`
	}
	query := fmt.Sprintf(
		"SELECT id, COALESCE(credential_version, 0) AS credential_version FROM %s WHERE %s IS NOT NULL AND %s <> '' AND (credential_version IS NULL OR credential_version <> 1) ORDER BY id LIMIT 1",
		s.spec.table, s.spec.column, s.spec.column,
	)
	err := s.rot.db.NewRaw(query).Scan(ctx, &bad)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("check credential_version in %s: %w", s.spec.table, err)
	}
	return fmt.Errorf("unsupported credential_version %d in %s id %d", bad.Version, s.spec.table, bad.ID)
}

func (s *storageTableRotator) countPending(ctx context.Context) (int64, error) {
	var count int64
	prefixLen, prefix := activePrefixArgs(s.rot.storageRing)
	query := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.spec.table, s.filterWhere(false))
	err := s.rot.db.NewRaw(query, prefixLen, prefix).Scan(ctx, &count)
	return count, err
}

func (s *storageTableRotator) sampleDecrypt(ctx context.Context, limit int, activeOnly bool) (int64, error) {
	var rows []storageRotateRow
	prefixLen, prefix := activePrefixArgs(s.rot.storageRing)
	query := fmt.Sprintf(
		"SELECT %s FROM %s WHERE %s ORDER BY id LIMIT ?",
		s.spec.selectCols, s.spec.table, s.filterWhere(activeOnly),
	)
	if err := s.rot.db.NewRaw(query, prefixLen, prefix, limit).Scan(ctx, &rows); err != nil {
		return 0, err
	}
	for _, row := range rows {
		if err := verifySampleCiphertext(s.rot.storageRing, row.Ciphertext, activeOnly, s.spec.scope(row)...); err != nil {
			return 0, fmt.Errorf("row id %d decrypt failed: %w", row.ID, err)
		}
	}
	return int64(len(rows)), nil
}

func (s *storageTableRotator) rotate(ctx context.Context, report *rotateTableReport) error {
	prefixLen, prefix := activePrefixArgs(s.rot.storageRing)
	selectSQL := fmt.Sprintf(
		"SELECT %s FROM %s WHERE id > ? AND %s ORDER BY id LIMIT ?%s",
		s.spec.selectCols, s.spec.table, s.filterWhere(false), s.rot.forUpdateClause(),
	)
	updateQuery := fmt.Sprintf("UPDATE %s SET %s = ? WHERE id = ?", s.spec.table, s.spec.column)
	if s.spec.withLookupHash {
		updateQuery = fmt.Sprintf("UPDATE %s SET %s = ?, token_lookup_hash = ? WHERE id = ?", s.spec.table, s.spec.column)
	}
	updateSQL := s.rot.bindSQL(updateQuery)

	return s.rot.runRotateBatches(ctx, report, func(ctx context.Context, cursor int64) (rotateBatchResult, error) {
		var res rotateBatchResult
		err := s.rot.runTxWithRetry(ctx, func(ctx context.Context, tx bun.Tx) error {
			res = rotateBatchResult{}
			var rows []storageRotateRow
			if err := tx.NewRaw(selectSQL, cursor, prefixLen, prefix, s.rot.opts.BatchSize).Scan(ctx, &rows); err != nil {
				return err
			}
			res.rowCount = len(rows)
			for _, row := range rows {
				res.scanned++
				res.nextCursor = row.ID
				if s.rot.storageRing.IsActiveCiphertext(row.Ciphertext) {
					res.skipped++
					continue
				}
				scope := s.spec.scope(row)
				plain, err := s.rot.storageRing.DecryptString(row.Ciphertext, scope...)
				if err != nil {
					return fmt.Errorf("%s id %d decrypt failed: %w", s.spec.table, row.ID, err)
				}
				encrypted, err := s.rot.storageRing.EncryptString(plain, scope...)
				if err != nil {
					return fmt.Errorf("%s id %d encrypt failed: %w", s.spec.table, row.ID, err)
				}
				if s.spec.withLookupHash {
					digest := s.rot.lookupDigest(plain)
					_, err = tx.Tx.ExecContext(ctx, updateSQL, encrypted, digest, row.ID)
				} else {
					_, err = tx.Tx.ExecContext(ctx, updateSQL, encrypted, row.ID)
				}
				if err != nil {
					return fmt.Errorf("%s id %d update failed: %w", s.spec.table, row.ID, err)
				}
				res.updated++
			}
			return nil
		})
		return res, err
	})
}

type rotateReportSummary struct {
	Edition        string
	ActiveKeyID    string
	Scope          string
	ExpectedTables int
	DryRun         bool
	Reports        []rotateTableReport
	Err            error
}

type rotateReportTotals struct {
	verifiedCount  int
	skippedCount   int
	hasUnverified  bool
	totalPending   int64
	totalRemaining int64
}

func summarizeRotateReports(reports []rotateTableReport) rotateReportTotals {
	var totals rotateReportTotals
	for _, rep := range reports {
		if rep.SkippedTable {
			totals.skippedCount++
			continue
		}
		if !rep.Verified {
			totals.hasUnverified = true
			continue
		}
		totals.verifiedCount++
		totals.totalPending += rep.PendingBefore
		totals.totalRemaining += rep.Remaining
	}
	return totals
}

func printRotateReports(w io.Writer, summary rotateReportSummary) {
	edition := strings.TrimSpace(summary.Edition)
	if edition == "" {
		edition = config.Edition
	}
	mode := "APPLY"
	if summary.DryRun {
		mode = "DRY-RUN"
	}
	scope := strings.TrimSpace(summary.Scope)
	if scope == "" {
		scope = rotateTableAll
	}
	expectedTables := summary.ExpectedTables
	if expectedTables <= 0 {
		expectedTables = len(rotateTableSpecs())
	}

	_, _ = fmt.Fprintf(w, "Credential master key rotation summary (edition=%s, mode=%s, active_key_id=%s, scope=%s):\n",
		edition, mode, summary.ActiveKeyID, scope)
	for _, rep := range summary.Reports {
		if rep.SkippedTable {
			_, _ = fmt.Fprintf(w, "  - %-32s skipped (table absent)\n", rep.Table)
			continue
		}
		if summary.DryRun {
			if !rep.Verified {
				_, _ = fmt.Fprintf(w, "  - %-32s pending=%d sample_verified=%d status=aborted\n", rep.Table, rep.PendingBefore, rep.SampleChecked)
			} else {
				_, _ = fmt.Fprintf(w, "  - %-32s pending=%d sample_verified=%d\n", rep.Table, rep.PendingBefore, rep.SampleChecked)
			}
			continue
		}
		if !rep.Verified {
			_, _ = fmt.Fprintf(w, "  - %-32s pending_before=%d scanned=%d updated=%d skipped=%d remaining=unverified\n",
				rep.Table, rep.PendingBefore, rep.Scanned, rep.Updated, rep.Skipped)
			continue
		}
		_, _ = fmt.Fprintf(w, "  - %-32s pending_before=%d scanned=%d updated=%d skipped=%d remaining=%d\n",
			rep.Table, rep.PendingBefore, rep.Scanned, rep.Updated, rep.Skipped, rep.Remaining)
	}

	totals := summarizeRotateReports(summary.Reports)
	if summary.DryRun {
		if summary.Err != nil || totals.hasUnverified || totals.skippedCount > 0 || totals.verifiedCount == 0 {
			_, _ = fmt.Fprintf(w, "Verification (edition=%s, scope=%s): INCOMPLETE (dry-run aborted on error).\n", edition, scope)
			return
		}
		_, _ = fmt.Fprintf(w, "Dry-run preview complete (edition=%s, scope=%s): %d legacy row(s) pending; no data modified (exits 0). Run without --dry-run to rotate.\n",
			edition, scope, totals.totalPending)
		return
	}
	if summary.Err == nil && !totals.hasUnverified && totals.skippedCount == 0 && totals.verifiedCount > 0 && totals.totalRemaining == 0 {
		if scope == rotateTableAll && totals.verifiedCount == expectedTables {
			_, _ = fmt.Fprintf(w, "Verification (edition=%s, scope=all): 0 legacy rows remaining across all %d edition tables. Confirm all old-key writers and in-flight writes have exited (only active key %q writes remain) before observing and retiring previous master keys.\n",
				edition, totals.verifiedCount, summary.ActiveKeyID)
			return
		}
		if scope != rotateTableAll && totals.verifiedCount == 1 && len(summary.Reports) == 1 {
			_, _ = fmt.Fprintf(w, "Verification (edition=%s, scope=%s): 0 legacy rows remaining in table %s. Other tables were not verified; ensure all old-key writers and in-flight writes have exited, run with --table=all, and confirm only active key %q writes remain before retiring previous master keys.\n",
				edition, scope, scope, summary.ActiveKeyID)
			return
		}
	}
	if !totals.hasUnverified && totals.skippedCount == 0 && totals.verifiedCount > 0 && totals.totalRemaining > 0 &&
		(summary.Err == nil || errors.Is(summary.Err, errCredentialRotationIncomplete)) {
		_, _ = fmt.Fprintf(w, "Verification (edition=%s, scope=%s): %d legacy rows still remaining. Re-run command before retiring previous master keys.\n",
			edition, scope, totals.totalRemaining)
		return
	}
	_, _ = fmt.Fprintf(w, "Verification (edition=%s, scope=%s): INCOMPLETE (aborted on error). Do NOT retire previous master keys.\n", edition, scope)
}
