package migrations

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/utils/common"
)

// init registers a database-only historical cleanup, without jobs or login triggers.
func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		cfg, err := config.LoadConfig()
		if err != nil {
			return err
		}
		_, err = migrateDuplicateUsernames(ctx, db, usernameMigrationOptions{Suffix: randomUsernameSuffix, Origins: []string{cfg.APIServer.PublicDomain}})
		return err
	}, func(context.Context, *bun.DB) error {
		return nil
	})
}

// duplicateUsernameUser retains exact identity and ranking inputs from active users.
type duplicateUsernameUser struct {
	ID           int64
	UUID         string
	Username     string
	DuplicateKey string
	LastLoginAt  sql.NullString
	UpdatedAt    sql.NullTime
	Target       string `bun:"-"`
}

// usernameMigrationOptions supplies a testable random source and known local URL origins.
type usernameMigrationOptions struct {
	Suffix  func() (string, error)
	Origins []string
}

// usernameMigrationTable limits writes to documented reference fields and active ancestry.
type usernameMigrationTable struct{ table, fields, parents string }

// usernameMigrationTables deliberately excludes runtime state, credentials, upstream cursor paths and financial ledger history.
// Historical notification URLs are excluded to avoid loading unrelated messages for short usernames.
var usernameMigrationTables = []usernameMigrationTable{
	{"collections", "username namespace", "EXISTS (SELECT 1 FROM users p WHERE p.id=t.user_id AND p.deleted_at IS NULL)"},
	{"user_verifies", "username", "EXISTS (SELECT 1 FROM users p WHERE p.uuid COLLATE \"C\"=t.uuid COLLATE \"C\" AND p.deleted_at IS NULL)"},
	{"organization_verifies", "username", "EXISTS (SELECT 1 FROM users p WHERE p.uuid COLLATE \"C\"=t.user_uuid COLLATE \"C\" AND p.deleted_at IS NULL)"},
	{"tag_rules", "namespace", "EXISTS (SELECT 1 FROM namespaces p WHERE p.path COLLATE \"C\"=t.namespace COLLATE \"C\" AND p.deleted_at IS NULL)"},
	{"cluster_node_ownerships", "namespace", "EXISTS (SELECT 1 FROM namespaces p WHERE p.path COLLATE \"C\"=t.namespace COLLATE \"C\" AND p.deleted_at IS NULL)"},
	{"llm_config_model_grants", "namespace", "EXISTS (SELECT 1 FROM namespaces p WHERE p.uuid COLLATE \"C\"=t.namespace_uuid COLLATE \"C\" AND p.deleted_at IS NULL)"},
	{"deploys", "owner_namespace git_path annotation env secret variables engine_args pd volume_mounts", "EXISTS (SELECT 1 FROM users p WHERE p.id=t.user_id AND p.deleted_at IS NULL) AND (t.repo_id=0 OR EXISTS (SELECT 1 FROM repositories p WHERE p.id=t.repo_id AND p.deleted_at IS NULL))"},
	{"spaces", "env variables secrets", "EXISTS (SELECT 1 FROM repositories p WHERE p.id=t.repository_id AND p.deleted_at IS NULL)"},
	{"deploy_benchmark_tasks", "owner_namespace", "EXISTS (SELECT 1 FROM deploys d JOIN users p ON p.id=d.user_id AND p.deleted_at IS NULL WHERE d.id=t.deploy_id)"},
	// Workflow ownership uses a user UUID for personal tasks and a namespace UUID for organization tasks.
	{"argo_workflows", "username repo_ids datasets result_url", `(EXISTS (SELECT 1 FROM users p WHERE p.uuid COLLATE "C"=t.user_uuid COLLATE "C" AND p.deleted_at IS NULL)
		OR EXISTS (SELECT 1 FROM namespaces n JOIN organizations o ON o.namespace_id=n.id
			WHERE n.uuid COLLATE "C"=t.user_uuid COLLATE "C" AND n.namespace_type COLLATE "C"='organization' COLLATE "C"
			AND n.deleted_at IS NULL AND o.deleted_at IS NULL))`},
	{"dataviewers", "repo_path", "EXISTS (SELECT 1 FROM repositories p WHERE p.id=t.repo_id AND p.deleted_at IS NULL)"},
	{"mirrors", "local_repo_path push_url push_username", "EXISTS (SELECT 1 FROM repositories p WHERE p.id=t.repository_id AND p.deleted_at IS NULL)"},
	{"mirror_namespace_mappings", "target_namespace", ""},
	{"dataset_purchase_tasks", "dataset_path", "EXISTS (SELECT 1 FROM datasets d JOIN repositories p ON p.id=d.repository_id AND p.deleted_at IS NULL WHERE d.id=t.dataset_id)"},
	{"federation_adapter_sync_records", "username fork_path", "EXISTS (SELECT 1 FROM repositories p WHERE p.id=t.repo_id AND p.deleted_at IS NULL)"},
	{"model_trees", "source_path target_path", "EXISTS (SELECT 1 FROM repositories p WHERE p.id=t.source_repo_id AND p.deleted_at IS NULL) AND EXISTS (SELECT 1 FROM repositories p WHERE p.id=t.target_repo_id AND p.deleted_at IS NULL)"},
	{"account_sync_quota_statements", "repo_path", "EXISTS (SELECT 1 FROM users p WHERE p.id=t.user_id AND p.deleted_at IS NULL)"},
	{"account_invoice_titles", "user_name", "EXISTS (SELECT 1 FROM namespaces p WHERE p.uuid COLLATE \"C\"=t.user_uuid COLLATE \"C\" AND p.deleted_at IS NULL)"},
	{"ai_gateway_upstreams", "model_name metadata", ""},
	{"llm_configs", "model_name", ""},
	{"account_token_plans", "quotas", ""},
	{"account_token_plan_period_model_quota", "model_id", "EXISTS (SELECT 1 FROM account_token_plan_instance_periods b JOIN account_token_plan_instances i ON i.id=b.instance_id JOIN account_token_plans p ON p.id=i.plan_id AND p.deleted_at IS NULL JOIN namespaces n ON n.uuid=i.ns_uuid AND n.deleted_at IS NULL WHERE b.id=t.period_id)"},
	{"account_token_plan_period_key_quota", "model_id", "EXISTS (SELECT 1 FROM account_token_plan_instance_periods b JOIN account_token_plan_instances i ON i.id=b.instance_id JOIN account_token_plans p ON p.id=i.plan_id AND p.deleted_at IS NULL JOIN namespaces n ON n.uuid=i.ns_uuid AND n.deleted_at IS NULL WHERE b.id=t.period_id)"},
	{"agent_templates", "name metadata", "EXISTS (SELECT 1 FROM users p WHERE p.uuid COLLATE \"C\"=t.user_uuid COLLATE \"C\" AND p.deleted_at IS NULL)"},
	{"agent_instances", "content_id metadata blueprint", "EXISTS (SELECT 1 FROM users p WHERE p.uuid COLLATE \"C\"=t.user_uuid COLLATE \"C\" AND p.deleted_at IS NULL)"},
	{"agent_user_preferences", "entity_id value", "EXISTS (SELECT 1 FROM users p WHERE p.uuid COLLATE \"C\"=t.user_uuid COLLATE \"C\" AND p.deleted_at IS NULL)"},
	{"mcp_servers", "configuration install_deps_cmds build_cmds launch_cmds", "EXISTS (SELECT 1 FROM repositories p WHERE p.id=t.repository_id AND p.deleted_at IS NULL)"},
	{"agent_mcp_servers", "url headers env", "EXISTS (SELECT 1 FROM users p WHERE p.uuid COLLATE \"C\"=t.user_uuid COLLATE \"C\" AND p.deleted_at IS NULL)"},
	{"agent_mcp_server_configs", "headers env", "EXISTS (SELECT 1 FROM users p WHERE p.uuid COLLATE \"C\"=t.user_uuid COLLATE \"C\" AND p.deleted_at IS NULL)"},
	{"gateway_mcp_servers", "url headers env metadata", ""},
	{"invitation_activities", "inviter_name invitee_name", ""},
	{"account_vouchers", "target_name issue_name", ""},
	{"agent_configs", "config", ""},
	{"account_token_plan_versions", "quotas", "EXISTS (SELECT 1 FROM account_token_plans p WHERE p.id=t.plan_id AND p.deleted_at IS NULL)"},
}

// usernameMigrationColumn records storage types so JSON strings remain strings on write.
type usernameMigrationColumn struct{ TableName, ColumnName, DataType string }

// usernameMigrationScope holds one exact source identity and its active repository mappings.
type usernameMigrationScope struct {
	addresses     map[string]string
	datasets      map[int64]int64
	user          duplicateUsernameUser
	namespaceID   int64
	namespaceUUID string
	paths         map[string]string
	kinds         map[string]string
	gitPaths      map[string]string
	repos         map[int64]map[string]any
	models        map[string]string
	configModels  map[int64]map[string]string
	origins       []string
}

// randomUsernameSuffix produces four random hexadecimal characters without hashing a predictable seed.
func randomUsernameSuffix() (string, error) {
	var data [2]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(data[:]), nil
}

// migrateDuplicateUsernames selects once and commits each losing user's complete rename independently.
// A later failure returns the committed mappings and leaves those users unchanged on a subsequent retry.
func migrateDuplicateUsernames(ctx context.Context, db *bun.DB, options usernameMigrationOptions) ([]duplicateUsernameUser, error) {
	var users []duplicateUsernameUser
	err := db.NewRaw(`WITH active_users AS (
   SELECT id,uuid,username,last_login_at,updated_at,LOWER(username) COLLATE "C" AS duplicate_key,
    COUNT(*) OVER (PARTITION BY LOWER(username) COLLATE "C") AS duplicate_count
   FROM users WHERE deleted_at IS NULL)
   SELECT id,uuid,username,last_login_at,updated_at,duplicate_key FROM active_users
   WHERE duplicate_count>1 ORDER BY duplicate_key COLLATE "C",id`).Scan(ctx, &users)
	if err != nil {
		return nil, err
	}
	var renamed []duplicateUsernameUser
	for start := 0; start < len(users); {
		end := start + 1
		for end < len(users) && users[end].DuplicateKey == users[start].DuplicateKey {
			end++
		}
		keeper, err := selectDuplicateUsernameKeeper(users[start:end], time.Local)
		if err != nil {
			return renamed, err
		}
		for _, user := range users[start:end] {
			if user.ID == keeper {
				continue
			}
			result, err := renameDuplicateUserTransaction(ctx, db, user, options)
			if err != nil {
				return renamed, fmt.Errorf("rename user %d: %w", user.ID, err)
			}
			renamed = append(renamed, result)
			// Log immediately after this user's commit, even if a later user fails.
			slog.InfoContext(ctx, "renamed historical duplicate username", "user_id", result.ID, "old_username", result.Username, "new_username", result.Target)
		}
		start = end
	}
	// Cleanup is independent of committed user transactions and is safe to retry.
	_, err = db.ExecContext(ctx, `ALTER TABLE users DROP COLUMN IF EXISTS requires_username_change`)
	return renamed, err
}

// renameDuplicateUserTransaction keeps all references and identity changes atomic for one user.
// Table locks are released on commit or rollback; external services and tasks are not stopped.
func renameDuplicateUserTransaction(ctx context.Context, db *bun.DB, user duplicateUsernameUser, options usernameMigrationOptions) (duplicateUsernameUser, error) {
	var renamed duplicateUsernameUser
	err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		columns, err := lockUsernameMigrationTables(ctx, tx)
		if err != nil {
			return err
		}
		renamed, err = renameDuplicateUser(ctx, tx, columns, user, options)
		return err
	})
	return renamed, err
}

// lockUsernameMigrationTables discovers optional edition tables and acquires write locks in stable order.
func lockUsernameMigrationTables(ctx context.Context, tx bun.Tx) (map[string]map[string]string, error) {
	tables := []string{"users", "namespaces", "repositories", "organizations", "datasets", "deploys", "account_prices", "account_token_plan_instances", "account_token_plan_instance_periods", "repository_file_check_rules"}
	for _, spec := range usernameMigrationTables {
		tables = append(tables, spec.table)
	}
	slices.Sort(tables)
	tables = slices.Compact(tables)
	var found []usernameMigrationColumn
	if err := tx.NewRaw(`SELECT table_name,column_name,data_type FROM information_schema.columns WHERE table_schema=current_schema() AND table_name IN (?)`, bun.In(tables)).Scan(ctx, &found); err != nil {
		return nil, err
	}
	columns := map[string]map[string]string{}
	for _, column := range found {
		if columns[column.TableName] == nil {
			columns[column.TableName] = map[string]string{}
		}
		columns[column.TableName][column.ColumnName] = column.DataType
	}
	for _, required := range []string{"users", "namespaces", "repositories"} {
		if columns[required] == nil {
			return nil, fmt.Errorf("missing required table %s", required)
		}
	}
	for _, table := range tables {
		if columns[table] != nil {
			if _, err := tx.ExecContext(ctx, `LOCK TABLE `+quoteUsernameIdentifier(table)+` IN SHARE ROW EXCLUSIVE MODE`); err != nil {
				return nil, err
			}
		}
	}
	return columns, nil
}

// quoteUsernameIdentifier quotes only identifiers supplied by this migration's static table/field inventory.
func quoteUsernameIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

// usernameMigrationActive excludes deleted rows in tables with soft deletion.
func usernameMigrationActive(columns map[string]string) string {
	if columns["deleted_at"] != "" {
		return "t.deleted_at IS NULL"
	}
	return "TRUE"
}

// usernameCandidateName preserves source casing, reserving five characters within the existing 64-character limit.
func usernameCandidateName(old, suffix string) (string, error) {
	if len(suffix) != 4 || strings.Trim(suffix, "0123456789abcdef") != "" {
		return "", errors.New("suffix must contain four lowercase hexadecimal characters")
	}
	stem := []rune(old)
	if len(stem) > 59 {
		stem = stem[:59]
	}
	name := strings.TrimRight(string(stem), "_") + "_" + suffix
	if valid, err := common.IsValidName(name); !valid || err != nil {
		return "", fmt.Errorf("generated username does not satisfy naming rules: %w", err)
	}
	return name, nil
}

// usernameTargetOccupied checks lowercase uniqueness only for target allocation, never for source selection.
func usernameTargetOccupied(ctx context.Context, tx bun.Tx, columns map[string]map[string]string, target string) (bool, error) {
	for _, pair := range [][2]string{{"users", "username"}, {"namespaces", "path"}, {"organizations", "path"}} {
		if columns[pair[0]] == nil {
			continue
		}
		var exists bool
		query := `SELECT EXISTS(SELECT 1 FROM ` + quoteUsernameIdentifier(pair[0]) + ` t WHERE ` + usernameMigrationActive(columns[pair[0]]) + ` AND LOWER(` + quoteUsernameIdentifier(pair[1]) + `) COLLATE "C"=LOWER(?) COLLATE "C")`
		if err := tx.NewRaw(query, target).Scan(ctx, &exists); err != nil {
			return false, err
		}
		if exists {
			return true, nil
		}
	}
	// Orphaned active repositories also reserve a namespace, even without a namespace row.
	var exists bool
	prefix := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(target) + "/%"
	err := tx.NewRaw(`SELECT EXISTS(SELECT 1 FROM repositories t WHERE `+usernameMigrationActive(columns["repositories"])+` AND (LOWER(path) COLLATE "C"=LOWER(?) COLLATE "C" OR LOWER(path) COLLATE "C" LIKE LOWER(?) COLLATE "C" ESCAPE '!'))`, target, prefix).Scan(ctx, &exists)
	return exists, err
}

// renameDuplicateUser retries random collisions, including uniqueness constraints involving deleted rows, without reading deleted data.
func renameDuplicateUser(ctx context.Context, tx bun.Tx, columns map[string]map[string]string, user duplicateUsernameUser, options usernameMigrationOptions) (duplicateUsernameUser, error) {
	if options.Suffix == nil {
		return user, errors.New("random suffix source is required")
	}
	for attempt := 0; attempt < 1024; attempt++ {
		suffix, err := options.Suffix()
		if err != nil {
			return user, err
		}
		target, err := usernameCandidateName(user.Username, suffix)
		if err != nil {
			return user, err
		}
		occupied, err := usernameTargetOccupied(ctx, tx, columns, target)
		if err != nil {
			return user, err
		}
		if occupied {
			continue
		}
		if _, err = tx.ExecContext(ctx, `SAVEPOINT username_candidate`); err != nil {
			return user, err
		}
		user.Target = target
		err = applyUsernameMigration(ctx, tx, columns, user, options.Origins)
		if err != nil {
			if _, rollbackErr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT username_candidate`); rollbackErr != nil {
				return user, rollbackErr
			}
			var state interface{ SQLState() string }
			if errors.As(err, &state) && state.SQLState() == "23505" {
				continue
			}
			return user, err
		}
		if _, err = tx.ExecContext(ctx, `RELEASE SAVEPOINT username_candidate`); err != nil {
			return user, err
		}
		return user, nil
	}
	return user, errors.New("could not allocate a unique username after 1024 attempts")
}

// loadUsernameRows returns active records with intact numeric precision; optional conditions use static SQL and bound values.
func loadUsernameRows(ctx context.Context, tx bun.Tx, table string, columns map[string]string, condition string, args ...any) ([]map[string]any, error) {
	if columns == nil {
		return nil, nil
	}
	var raw []json.RawMessage
	query := `SELECT to_jsonb(t) FROM ` + quoteUsernameIdentifier(table) + ` t WHERE ` + usernameMigrationActive(columns)
	if condition != "" {
		query += " AND (" + condition + ")"
	}
	if columns["id"] != "" {
		query += " ORDER BY t.id"
	}
	if err := tx.NewRaw(query, args...).Scan(ctx, &raw); err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(raw))
	for _, data := range raw {
		var row map[string]any
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// usernameText and usernameID read exact persisted values without case folding or numeric rounding.
func usernameText(row map[string]any, key string) string { v, _ := row[key].(string); return v }
func usernameID(row map[string]any, key string) int64 {
	v, _ := row[key].(json.Number)
	n, _ := v.Int64()
	return n
}

// loadUsernameScope proves the personal namespace and maps only active repositories matching its user ID and exact path prefix.
func loadUsernameScope(ctx context.Context, tx bun.Tx, columns map[string]map[string]string, user duplicateUsernameUser, origins []string) (*usernameMigrationScope, error) {
	var ns []struct {
		ID   int64
		UUID string
	}
	if user.UUID == "" {
		return nil, errors.New("source user UUID is empty")
	}
	if err := tx.NewRaw(`SELECT id,uuid FROM namespaces WHERE user_id=? AND path COLLATE "C"=? COLLATE "C" AND namespace_type='user' AND deleted_at IS NULL`, user.ID, user.Username).Scan(ctx, &ns); err != nil {
		return nil, err
	}
	if len(ns) != 1 {
		return nil, errors.New("source must have exactly one active exact-case personal namespace")
	}
	var owners int
	if err := tx.NewRaw(`SELECT count(*) FROM namespaces WHERE path COLLATE "C"=? COLLATE "C" AND deleted_at IS NULL`, user.Username).Scan(ctx, &owners); err != nil {
		return nil, err
	}
	if owners != 1 {
		return nil, errors.New("source namespace path has multiple active owners")
	}
	s := &usernameMigrationScope{addresses: map[string]string{}, datasets: map[int64]int64{}, user: user, namespaceID: ns[0].ID, namespaceUUID: ns[0].UUID, paths: map[string]string{}, kinds: map[string]string{}, gitPaths: map[string]string{}, repos: map[int64]map[string]any{}, models: map[string]string{}, configModels: map[int64]map[string]string{}, origins: slices.Clone(origins)}
	// Escape LIKE metacharacters and the explicit escape character before adding the namespace boundary.
	prefix := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(user.Username) + "/%"
	repos, err := loadUsernameRows(ctx, tx, "repositories", columns["repositories"],
		`t.user_id = ? AND t.path COLLATE "C" LIKE ? ESCAPE '!'`, user.ID, prefix)
	if err != nil {
		return nil, err
	}
	for _, repo := range repos {
		old := usernameText(repo, "path")
		namespace, name, ok := strings.Cut(old, "/")
		if !ok || namespace != user.Username {
			continue
		}
		s.paths[old] = user.Target + "/" + name
		s.kinds[old] = usernameText(repo, "repository_type")
		s.repos[usernameID(repo, "id")] = repo
		git := usernameText(repo, "git_path")
		s.gitPaths[git] = git
		if prefix := s.kinds[old] + "s_"; git == prefix+old {
			s.gitPaths[git] = prefix + s.paths[old]
		}
		for _, field := range []string{"http_clone_url", "ssh_clone_url"} {
			address := usernameText(repo, field)
			for _, separator := range []string{"/", ":"} {
				suffix := separator + s.kinds[old] + "s/" + old + ".git"
				if strings.HasSuffix(address, suffix) {
					s.addresses[address] = strings.TrimSuffix(address, suffix) + separator + s.kinds[old] + "s/" + s.paths[old] + ".git"
				}
			}
			if u, err := url.Parse(usernameText(repo, field)); err == nil && u.Host != "" {
				s.origins = append(s.origins, u.Scheme+"://"+u.Host)
			}
		}
	}
	datasets, err := loadUsernameRows(ctx, tx, "datasets", columns["datasets"], "t.repository_id IN (?)", bun.In(sortedUsernameRepoIDs(s.repos)))
	if err != nil {
		return nil, err
	}
	for _, row := range datasets {
		s.datasets[usernameID(row, "id")] = usernameID(row, "repository_id")
	}
	return s, nil
}

// usernameReferencePattern finds literal, JSON-escaped and percent-encoded source names in reference fields.
// It is a conservative SQL prefilter only: existing Go rules still prove field semantics, URL origin and ownership.
func usernameReferencePattern(name string) string {
	jsonRune := func(r rune) string {
		var escaped strings.Builder
		for _, unit := range utf16.Encode([]rune{r}) {
			escaped.WriteString(`\\+u`)
			for _, digit := range fmt.Sprintf("%04x", unit) {
				if digit >= 'a' && digit <= 'f' {
					escaped.WriteString("[" + string(digit) + strings.ToUpper(string(digit)) + "]")
				} else {
					escaped.WriteRune(digit)
				}
			}
		}
		return "(" + regexp.QuoteMeta(string(r)) + "|" + escaped.String() + ")"
	}
	var pattern strings.Builder
	for _, r := range name {
		pattern.WriteString("(" + jsonRune(r) + "|")
		for _, b := range []byte(string(r)) {
			pattern.WriteString(jsonRune('%'))
			for _, digit := range fmt.Sprintf("%02x", b) {
				part := jsonRune(digit)
				if digit >= 'a' && digit <= 'f' {
					part = "(" + part + "|" + jsonRune(digit-'a'+'A') + ")"
				}
				pattern.WriteString(part)
			}
		}
		pattern.WriteString(")")
	}
	return pattern.String()
}

// usernameReferenceKeys returns sorted exact paths, optionally restricted to a repository type.
func (s *usernameMigrationScope) usernameReferenceKeys(kind string) []string {
	var paths []string
	for path := range s.paths {
		if kind == "" || s.hasRepoKind(path, kind) {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return paths
}

// usernameMapKeys gives SQL IN predicates a deterministic list, including an empty list that matches no rows.
func usernameMapKeys(values map[string]string) []string {
	var keys []string
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// identityRowFilter mirrors identityReference without relying on display names to establish ownership.
func (s *usernameMigrationScope) identityRowFilter(field string, columns map[string]string) (string, []any) {
	ownerField, owner := "", s.user.UUID
	switch field {
	case "inviter_name":
		ownerField = "inviter_uuid"
	case "invitee_name":
		ownerField = "invitee_uuid"
	case "issue_name":
		ownerField = "issue_uuid"
	case "target_name":
		if columns["target_type"] == "" || columns["target_uuid"] == "" {
			return "FALSE", nil
		}
		return `t.target_type COLLATE "C"='user' COLLATE "C" AND t.target_uuid COLLATE "C"=? COLLATE "C"`, []any{s.namespaceUUID}
	case "user_name":
		ownerField, owner = "user_uuid", s.namespaceUUID
	}
	if ownerField != "" {
		if columns[ownerField] == "" {
			return "FALSE", nil
		}
		return "t." + quoteUsernameIdentifier(ownerField) + ` COLLATE "C"=? COLLATE "C"`, []any{owner}
	}
	var conditions []string
	var args []any
	if columns["user_id"] != "" {
		conditions, args = append(conditions, "t.user_id=?"), append(args, s.user.ID)
	}
	for _, field := range []string{"user_uuid", "uuid"} {
		if columns[field] != "" {
			conditions = append(conditions, "t."+quoteUsernameIdentifier(field)+` COLLATE "C"=? COLLATE "C"`)
			args = append(args, s.user.UUID)
		}
	}
	if len(conditions) == 0 {
		return "FALSE", nil
	}
	return "(" + strings.Join(conditions, " OR ") + ")", args
}

// relatedRowFilter narrows each table by stable relationships or by its actual reference fields, across all owners.
// Parent liveness remains an additional AND condition; a foreign owner never excludes a reference to the source.
func (s *usernameMigrationScope) relatedRowFilter(spec usernameMigrationTable, columns map[string]string) (string, []any) {
	var conditions []string
	var args []any
	pattern := usernameReferencePattern(s.user.Username)
	for _, field := range strings.Fields(spec.fields) {
		if columns[field] == "" {
			continue
		}
		condition, values := s.referenceFieldFilter(spec.table, field, columns, pattern)
		conditions = append(conditions, "("+condition+")")
		args = append(args, values...)
	}
	if len(conditions) == 0 {
		return "FALSE", nil
	}
	condition := "(" + strings.Join(conditions, " OR ") + ")"
	if spec.table == "ai_gateway_upstreams" {
		condition += ` AND t.source COLLATE "C"='csghub' COLLATE "C"`
	}
	return condition, args
}

// referenceFieldFilter preserves the rewrite inventory's ID precedence and exact scalar comparisons.
// Structured fields and URLs use encoding-aware candidate matching, then the unchanged rewrite logic checks their meaning.
func (s *usernameMigrationScope) referenceFieldFilter(table, field string, columns map[string]string, pattern string) (string, []any) {
	column := "t." + quoteUsernameIdentifier(field)
	equals := column + ` COLLATE "C"=? COLLATE "C"`
	in := column + ` COLLATE "C" IN (?)`
	repoIDs := sortedUsernameRepoIDs(s.repos)
	switch field {
	case "username", "user_name", "inviter_name", "invitee_name", "target_name", "issue_name":
		owner, args := s.identityRowFilter(field, columns)
		return equals + " AND (" + owner + ")", append([]any{s.user.Username}, args...)
	case "namespace", "owner_namespace", "target_namespace":
		if table == "collections" {
			return equals + " AND t.user_id=?", []any{s.user.Username, s.user.ID}
		}
		if table == "llm_config_model_grants" {
			return equals + ` AND t.namespace_uuid COLLATE "C"=? COLLATE "C" AND t.namespace_type COLLATE "C"='user' COLLATE "C"`, []any{s.user.Username, s.namespaceUUID}
		}
		return equals, []any{s.user.Username}
	case "source_path", "target_path":
		return "t." + strings.TrimSuffix(field, "_path") + "_repo_id IN (?)", []any{bun.In(repoIDs)}
	case "local_repo_path", "fork_path", "git_path", "repo_path", "dataset_path":
		paths := s.usernameReferenceKeys("")
		for old, next := range s.gitPaths {
			if old != "" && old != next {
				paths = append(paths, old)
			}
		}
		slices.Sort(paths)
		predicate, args := in, []any{bun.In(slices.Compact(paths))}
		switch table {
		case "deploys", "dataviewers", "federation_adapter_sync_records":
			predicate, args = predicate+" AND t.repo_id IN (?)", append(args, bun.In(repoIDs))
		case "mirrors":
			predicate, args = predicate+" AND t.repository_id IN (?)", append(args, bun.In(repoIDs))
		case "dataset_purchase_tasks":
			var datasetIDs []int64
			for id := range s.datasets {
				datasetIDs = append(datasetIDs, id)
			}
			slices.Sort(datasetIDs)
			predicate, args = predicate+" AND t.dataset_id IN (?)", append(args, bun.In(datasetIDs))
		}
		return predicate, args
	case "model_id", "entity_id":
		if field == "entity_id" {
			in += ` AND t.entity_type COLLATE "C"='agent_model' COLLATE "C"`
		}
		return in, []any{bun.In(usernameMapKeys(s.models))}
	case "model_name":
		if table == "llm_configs" {
			var ids []int64
			for id := range s.configModels {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			return in + " AND t.id IN (?)", []any{bun.In(usernameMapKeys(s.models)), bun.In(ids)}
		}
		return in, []any{bun.In(usernameMapKeys(s.models))}
	case "name":
		return in + ` AND t.type COLLATE "C" IN ('code','csgclaw')`, []any{bun.In(s.usernameReferenceKeys("code"))}
	case "content_id":
		return in + ` AND t.type COLLATE "C"='code' COLLATE "C"`, []any{bun.In(s.usernameReferenceKeys("space"))}
	case "push_username":
		urlFilter, args := s.encodedReferenceFilter("t.push_url", pattern)
		return equals + " AND (" + urlFilter + ")", append([]any{s.user.Username}, args...)
	default:
		return s.encodedReferenceFilter(column, pattern)
	}
}

// encodedReferenceFilter uses cheap literal matching for ordinary configurations and only runs regex on encoded candidates.
// JSON values may contain nested escaped JSON or partially percent-encoded URLs, so a literal-only filter would miss updates.
func (s *usernameMigrationScope) encodedReferenceFilter(column, pattern string) (string, []any) {
	text := column + `::text COLLATE "C"`
	literal := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(s.user.Username) + "%"
	condition := text + ` LIKE ? ESCAPE '!' OR CASE WHEN ` + text + ` LIKE ? ESCAPE '!' OR ` + text + ` LIKE ? ESCAPE '!' THEN ` + text + ` ~ ? ELSE FALSE END`
	return condition, []any{literal, `%\u%`, `%!%%`, pattern}
}

// applyUsernameMigration rewrites references before identities, so active ancestry predicates still see old namespace paths.
func applyUsernameMigration(ctx context.Context, tx bun.Tx, columns map[string]map[string]string, user duplicateUsernameUser, origins []string) error {
	s, err := loadUsernameScope(ctx, tx, columns, user, origins)
	if err != nil {
		return err
	}
	if err = s.loadModelMappings(ctx, tx, columns); err != nil {
		return err
	}
	for _, spec := range usernameMigrationTables {
		if columns[spec.table] == nil {
			continue
		}
		condition, args := s.relatedRowFilter(spec, columns[spec.table])
		if spec.parents != "" {
			condition = "(" + condition + ") AND (" + spec.parents + ")"
		}
		rows, err := loadUsernameRows(ctx, tx, spec.table, columns[spec.table], condition, args...)
		if err != nil {
			return err
		}
		for _, row := range rows {
			changes, err := s.rewriteRow(spec, row)
			if err != nil {
				return fmt.Errorf("%s row %d: %w", spec.table, usernameID(row, "id"), err)
			}
			if err = writeUsernameRow(ctx, tx, spec.table, columns[spec.table], row, changes); err != nil {
				return err
			}
		}
	}
	// Existing price history remains readable by old delayed events; copy pricing under the new key.
	if err = s.copyFileRules(ctx, tx, columns); err != nil {
		return err
	}
	if err = s.copyPrices(ctx, tx, columns); err != nil {
		return err
	}
	for _, id := range sortedUsernameRepoIDs(s.repos) {
		row := s.repos[id]
		changes := map[string]any{"path": s.paths[usernameText(row, "path")]}
		for _, field := range []string{"git_path", "http_clone_url", "ssh_clone_url"} {
			old := usernameText(row, field)
			next := s.url(old)
			if field == "ssh_clone_url" {
				path := usernameText(row, "path")
				suffix := ":" + usernameText(row, "repository_type") + "s/" + path + ".git"
				if strings.HasSuffix(old, suffix) {
					next = strings.TrimSuffix(old, suffix) + ":" + usernameText(row, "repository_type") + "s/" + s.paths[path] + ".git"
				}
			}
			if field == "git_path" {
				next = s.gitPaths[old]
			}
			if next != old {
				changes[field] = next
			}
		}
		if err = writeUsernameRow(ctx, tx, "repositories", columns["repositories"], row, changes); err != nil {
			return err
		}
	}
	for _, entry := range []struct {
		table, field string
		id           int64
	}{{"namespaces", "path", s.namespaceID}, {"users", "username", user.ID}} {
		query := `UPDATE ` + quoteUsernameIdentifier(entry.table) + ` SET ` + quoteUsernameIdentifier(entry.field) + `=? WHERE id=? AND ` + quoteUsernameIdentifier(entry.field) + ` COLLATE "C"=? COLLATE "C" AND deleted_at IS NULL`
		args := []any{user.Target, entry.id, user.Username}
		if entry.table == "users" {
			query += ` AND uuid COLLATE "C"=? COLLATE "C"`
			args = append(args, user.UUID)
		}
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("source identity changed")
		}
	}
	return nil
}

// sortedUsernameRepoIDs keeps writes deterministic independently of Go map ordering.
func sortedUsernameRepoIDs(repos map[int64]map[string]any) []int64 {
	ids := make([]int64, 0, len(repos))
	for id := range repos {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// writeUsernameRow changes only enumerated fields, comparing exact old JSON values and preserving timestamps unless explicitly recalculated.
func writeUsernameRow(ctx context.Context, tx bun.Tx, table string, columns map[string]string, row, changes map[string]any) error {
	if len(changes) == 0 {
		return nil
	}
	fields := make([]string, 0, len(changes))
	for field, next := range changes {
		if columns[field] == "" {
			return fmt.Errorf("missing %s.%s", table, field)
		}
		if !reflect.DeepEqual(row[field], next) {
			fields = append(fields, field)
		}
	}
	if len(fields) == 0 {
		return nil
	}
	sort.Strings(fields)
	encoded, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	set, checks := []string{}, []string{}
	for _, field := range fields {
		q := quoteUsernameIdentifier(field)
		set = append(set, q+"=v."+q)
		checks = append(checks, `to_jsonb(t)->'`+field+`' IS NOT DISTINCT FROM ?::jsonb`)
	}
	args := []any{string(encoded), usernameID(row, "id")}
	for _, field := range fields {
		old, err := json.Marshal(row[field])
		if err != nil {
			return err
		}
		args = append(args, string(old))
	}
	query := `UPDATE ` + quoteUsernameIdentifier(table) + ` t SET ` + strings.Join(set, ",") + ` FROM jsonb_populate_record(NULL::` + quoteUsernameIdentifier(table) + `,?::jsonb) v WHERE t.id=? AND ` + usernameMigrationActive(columns) + ` AND ` + strings.Join(checks, " AND ")
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%s row %d changed during migration", table, usernameID(row, "id"))
	}
	return nil
}

// selectDuplicateUsernameKeeper applies login time, update time and highest ID to successive survivors.
// Missing times lose to valid times; an entirely missing tier leaves all current candidates intact.
func selectDuplicateUsernameKeeper(users []duplicateUsernameUser, location *time.Location) (int64, error) {
	if len(users) == 0 {
		return 0, fmt.Errorf("cannot select a username keeper from an empty group")
	}
	if len(users) == 1 {
		return users[0].ID, nil
	}
	logins := make(map[int64]time.Time, len(users))
	for _, user := range users {
		login, err := parseUsernameLoginTime(user.LastLoginAt, location)
		if err != nil {
			return 0, fmt.Errorf("invalid last_login_at for user %d: %w", user.ID, err)
		}
		if login != nil {
			logins[user.ID] = *login
		}
	}
	remaining := retainLatestUsernameCandidates(users, func(user duplicateUsernameUser) (time.Time, bool) {
		value, exists := logins[user.ID]
		return value, exists
	})
	if len(remaining) == 1 {
		return remaining[0].ID, nil
	}
	remaining = retainLatestUsernameCandidates(remaining, func(user duplicateUsernameUser) (time.Time, bool) {
		return user.UpdatedAt.Time, user.UpdatedAt.Valid && !user.UpdatedAt.Time.IsZero()
	})
	keeper := remaining[0].ID
	for _, user := range remaining[1:] {
		if user.ID > keeper {
			keeper = user.ID
		}
	}
	return keeper, nil
}

// retainLatestUsernameCandidates never reintroduces users removed by an earlier rule.
func retainLatestUsernameCandidates(users []duplicateUsernameUser, timestamp func(duplicateUsernameUser) (time.Time, bool)) []duplicateUsernameUser {
	var latest time.Time
	found := false
	var remaining []duplicateUsernameUser
	for _, user := range users {
		value, valid := timestamp(user)
		if !valid {
			continue
		}
		if !found || value.After(latest) {
			latest, found = value, true
			remaining = []duplicateUsernameUser{user}
		} else if value.Equal(latest) {
			remaining = append(remaining, user)
		}
	}
	if !found {
		return users
	}
	return remaining
}

// parseUsernameLoginTime accepts the identity-provider RFC3339 format and the existing login writer's local format.
// Timezone-less values use the migration process's local timezone, which must match the historical user service.
func parseUsernameLoginTime(value sql.NullString, location *time.Location) (*time.Time, error) {
	text := strings.TrimSpace(value.String)
	if !value.Valid || text == "" {
		return nil, nil
	}
	if location == nil {
		return nil, fmt.Errorf("local timestamp timezone is unavailable")
	}
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		parsed, err = time.ParseInLocation("2006-01-02 15:04:05", text, location)
	}
	if err != nil {
		return nil, fmt.Errorf("expected RFC3339 or local YYYY-MM-DD HH:MM:SS timestamp")
	}
	if parsed.IsZero() {
		return nil, nil
	}
	return &parsed, nil
}

// repoReference rewrites only exact active local repository paths of the expected type.
func (s *usernameMigrationScope) repoReference(value, kind string) string {
	if next, ok := s.paths[value]; ok && (kind == "" || s.hasRepoKind(value, kind)) {
		return next
	}
	return value
}

// localOrigin separates local URLs from external providers even when their model paths look identical.
func (s *usernameMigrationScope) localOrigin(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil {
		return false
	}
	if parsed.Host == "" {
		return strings.HasPrefix(parsed.Path, "/")
	}
	for _, origin := range s.origins {
		base, err := url.Parse(origin)
		if err == nil && base.Host != "" && strings.EqualFold(base.Host, parsed.Host) && base.Scheme == parsed.Scheme {
			return true
		}
	}
	return false
}

// usernameURLRepository locates a repository only at a supported route prefix, never inside a file path.
// SDK download routes omit the model type; typed SDK and regular routes keep it explicit.
func usernameURLRepository(parts []string) (int, string) {
	if len(parts) < 4 || parts[0] != "" {
		return 0, ""
	}
	kinds := map[string]string{"models": "model", "datasets": "dataset", "codes": "code", "spaces": "space", "mcps": "mcpserver", "skills": "skill"}
	start := 1
	switch parts[start] {
	case "api":
		if parts[2] != "v1" {
			return 0, ""
		}
		start = 3
	case "hf", "ms", "csg":
		start = 2
		if parts[start] == "api" {
			start++
		} else if kinds[parts[start]] == "" || parts[start] == "models" {
			if len(parts) <= start+2 || (parts[start+2] != "resolve" && parts[start+2] != "info") {
				return 0, ""
			}
			return start, "model"
		}
	}
	if len(parts) <= start+2 {
		return 0, ""
	}
	return start + 1, kinds[parts[start]]
}

// url changes only the exact local route namespace, preserving escaped file paths, queries and fragments.
func (s *usernameMigrationScope) url(value string) string {
	if next, ok := s.addresses[value]; ok && value != "" {
		return next
	}
	if !s.localOrigin(value) {
		return value
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return value
	}
	// Split before unescaping so encoded slashes in branch/file names stay within their original segment.
	escapedParts := strings.Split(parsed.EscapedPath(), "/")
	parts := make([]string, len(escapedParts))
	for i, part := range escapedParts {
		parts[i], err = url.PathUnescape(part)
		if err != nil {
			return value
		}
	}
	namespaceIndex, kind := usernameURLRepository(parts)
	if kind == "" {
		return value
	}
	ref := parts[namespaceIndex] + "/" + strings.TrimSuffix(parts[namespaceIndex+1], ".git")
	if s.repoReference(ref, kind) == ref {
		return value
	}
	escapedParts[namespaceIndex] = url.PathEscape(s.user.Target)
	parsed.RawPath = strings.Join(escapedParts, "/")
	parsed.Path, err = url.PathUnescape(parsed.RawPath)
	if err != nil {
		return value
	}
	if parsed.User != nil && parsed.User.Username() == s.user.Username {
		if password, present := parsed.User.Password(); present {
			parsed.User = url.UserPassword(s.user.Target, password)
		} else {
			parsed.User = url.User(s.user.Target)
		}
	}
	return parsed.String()
}

// loadModelMappings follows internal deployment IDs rather than renaming remote provider model names.
func (s *usernameMigrationScope) loadModelMappings(ctx context.Context, tx bun.Tx, columns map[string]map[string]string) error {
	deployments, err := loadUsernameRows(ctx, tx, "deploys", columns["deploys"], "t.repo_id IN (?)", bun.In(sortedUsernameRepoIDs(s.repos)))
	if err != nil {
		return err
	}
	byID := map[int64]map[string]any{}
	var deploymentIDs []int64
	for _, row := range deployments {
		byID[usernameID(row, "id")] = row
		deploymentIDs = append(deploymentIDs, usernameID(row, "id"))
	}
	upstreams, err := loadUsernameRows(ctx, tx, "ai_gateway_upstreams", columns["ai_gateway_upstreams"],
		`t.source COLLATE "C"='csghub' COLLATE "C" AND t.source_id IN (?)`, bun.In(deploymentIDs))
	if err != nil {
		return err
	}
	for _, row := range upstreams {
		if usernameText(row, "source") != "csghub" {
			continue
		}
		metadata, _ := row["metadata"].(map[string]any)
		info, _ := metadata["internal_model_info"].(map[string]any)
		deploy := byID[usernameID(row, "source_id")]
		repo := s.repos[usernameID(deploy, "repo_id")]
		old := usernameText(info, "csghub_model_id")
		if repo == nil || old != usernameText(repo, "path") {
			continue
		}
		if usernameText(info, "legacy_model_id") == old && usernameText(info, "hf_path") == "" {
			s.models[old] = s.paths[old]
			id := usernameID(row, "llm_config_id")
			if s.configModels[id] == nil {
				s.configModels[id] = map[string]string{}
			}
			s.configModels[id][old] = s.paths[old]
		}
	}
	return nil
}

// identityReference requires both stable owner identity and an exact old display value.
func (s *usernameMigrationScope) identityReference(row map[string]any, field string) bool {
	if usernameText(row, field) != s.user.Username {
		return false
	}
	switch field {
	case "inviter_name":
		return usernameText(row, "inviter_uuid") == s.user.UUID
	case "invitee_name":
		return usernameText(row, "invitee_uuid") == s.user.UUID
	case "issue_name":
		return usernameText(row, "issue_uuid") == s.user.UUID
	case "target_name":
		return usernameText(row, "target_type") == "user" && usernameText(row, "target_uuid") == s.namespaceUUID
	case "user_name":
		return s.namespaceUUID != "" && usernameText(row, "user_uuid") == s.namespaceUUID
	}
	return usernameID(row, "user_id") == s.user.ID || usernameText(row, "user_uuid") == s.user.UUID || usernameText(row, "uuid") == s.user.UUID
}

// rewriteRow applies a closed field inventory without examining task or service status.
func (s *usernameMigrationScope) rewriteRow(spec usernameMigrationTable, row map[string]any) (map[string]any, error) {
	changes := map[string]any{}
	for _, field := range strings.Fields(spec.fields) {
		value, exists := row[field]
		if !exists || value == nil {
			continue
		}
		next := value
		text := usernameText(row, field)
		switch field {
		case "username", "user_name", "inviter_name", "invitee_name", "target_name", "issue_name":
			if s.identityReference(row, field) {
				next = s.user.Target
			}
		case "namespace", "owner_namespace", "target_namespace":
			if spec.table == "collections" && usernameID(row, "user_id") != s.user.ID {
				continue
			}
			if spec.table == "llm_config_model_grants" && (usernameText(row, "namespace_uuid") != s.namespaceUUID || usernameText(row, "namespace_type") != "user") {
				continue
			}
			if text == s.user.Username {
				next = s.user.Target
			}
		case "push_username":
			if text == s.user.Username && s.url(usernameText(row, "push_url")) != usernameText(row, "push_url") {
				next = s.user.Target
			}
		case "source_path", "target_path":
			side := strings.TrimSuffix(field, "_path")
			if repo := s.repos[usernameID(row, side+"_repo_id")]; repo != nil && text == usernameText(repo, "path") {
				next = s.paths[text]
			}
		case "local_repo_path", "fork_path", "git_path", "repo_path", "dataset_path":
			if !s.referenceOwnerMatches(spec.table, row) {
				continue
			}
			next = s.repoReference(text, "")
			if path, ok := s.gitPaths[text]; ok && text != "" {
				next = path
			}
		case "model_id":
			if model, ok := s.models[text]; ok {
				next = model
			}
		case "model_name":
			if spec.table == "llm_configs" {
				if model, ok := s.configModels[usernameID(row, "id")][text]; ok {
					next = model
				}
			} else if usernameText(row, "source") == "csghub" {
				if model, ok := s.models[text]; ok {
					next = model
				}
			}
		case "name":
			if spec.table == "agent_templates" && (usernameText(row, "type") == "code" || usernameText(row, "type") == "csgclaw") {
				next = s.repoReference(text, "code")
			}
		case "content_id":
			if usernameText(row, "type") == "code" {
				next = s.repoReference(text, "space")
			}
		case "entity_id":
			if usernameText(row, "entity_type") == "agent_model" {
				if model, ok := s.models[text]; ok {
					next = model
				}
			}
		case "result_url", "push_url", "url":
			next = s.url(text)
			if field == "result_url" {
				if ref := s.repoReference(text, "model"); ref != text {
					next = ref
				}
			}
		default:
			if spec.table == "ai_gateway_upstreams" && usernameText(row, "source") != "csghub" {
				continue
			}
			var err error
			next, err = s.configuration(row, field, value)
			if err != nil {
				return nil, err
			}
		}
		if !reflect.DeepEqual(value, next) {
			changes[field] = next
		}
	}
	return s.refreshFingerprints(spec.table, row, changes)
}

// refreshFingerprints keeps persisted configuration fingerprints consistent with their rewritten payloads.
func (s *usernameMigrationScope) refreshFingerprints(table string, row, changes map[string]any) (map[string]any, error) {
	if blueprint, changed := changes["blueprint"]; changed {
		data, err := json.Marshal(blueprint)
		if err != nil {
			return nil, err
		}
		hash := sha256.Sum256(data)
		changes["blueprint_sha256"] = hex.EncodeToString(hash[:])
	}
	if table == "gateway_mcp_servers" && len(changes) > 0 {
		merged := maps.Clone(row)
		maps.Copy(merged, changes)
		identity := usernameText(merged, "url")
		if service := usernameText(merged, "svc_name"); service != "" {
			identity = "deployment:" + strings.TrimSpace(service)
		}
		hash := sha256.New()
		_, _ = hash.Write([]byte(identity))
		if headers, ok := merged["headers"].(map[string]any); ok && len(headers) > 0 {
			encoded, err := json.Marshal(headers)
			if err != nil {
				return nil, err
			}
			_, _ = hash.Write(encoded)
		}
		changes["config_hash"] = hex.EncodeToString(hash.Sum(nil))[:32]
		if raw := usernameText(row, "updated_at"); raw != "" {
			at, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				return nil, errors.New("invalid MCP fingerprint timestamp")
			}
			changes["updated_at"] = at.Add(time.Microsecond).Format(time.RFC3339Nano)
		}
	}
	return changes, nil
}

// decodeUsernameJSON preserves large IDs and numbers in structured configuration.
func decodeUsernameJSON(raw string) (any, error) {
	var value any
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	err := decoder.Decode(&value)
	return value, err
}

// usernameEnvironment reads the map and name/value representations used by deployment configuration.
func usernameEnvironment(value any) map[string]string {
	values := map[string]string{}
	if text, ok := value.(string); ok {
		decoded, err := decodeUsernameJSON(text)
		if err != nil {
			return values
		}
		value = decoded
	}
	switch object := value.(type) {
	case map[string]any:
		for key, v := range object {
			if text, ok := v.(string); ok {
				values[key] = text
			}
		}
	case []any:
		for _, v := range object {
			if entry, ok := v.(map[string]any); ok {
				if text, ok := entry["value"].(string); ok {
					values[usernameText(entry, "name")] = text
				}
			}
		}
	}
	return values
}

// configuration preserves string-encoded JSON and variables-over-env precedence.
func (s *usernameMigrationScope) configuration(row map[string]any, field string, value any) (any, error) {
	decoded := value
	encodedString := false
	if text, ok := value.(string); ok {
		if text == "" {
			return value, nil
		}
		parsed, err := decodeUsernameJSON(text)
		if err != nil {
			// Executable strings are handled only as bounded arguments, never global text replacement.
			if strings.HasSuffix(field, "_cmds") {
				return s.command(text), nil
			}
			if s.containsReference(text) {
				return nil, fmt.Errorf("affected %s is not valid structured JSON", field)
			}
			return value, nil
		}
		decoded = parsed
		encodedString = true
	}
	var effective map[string]string
	if field == "env" || field == "variables" {
		effective = usernameEnvironment(row["env"])
		maps.Copy(effective, usernameEnvironment(row["variables"]))
	}
	var next any
	if field == "quotas" {
		next = s.tokenPlanQuotas(decoded)
	} else {
		next = s.walkConfiguration(decoded, field, effective, row)
	}
	if reflect.DeepEqual(decoded, next) {
		return value, nil
	}
	if encodedString {
		data, err := json.Marshal(next)
		return string(data), err
	}
	return next, nil
}

// tokenPlanQuotas rewrites public model IDs in plan and version quotas using the same mapping as period quotas.
// HF-backed public names absent from that mapping and all other quota fields remain unchanged.
func (s *usernameMigrationScope) tokenPlanQuotas(value any) any {
	quotas, ok := value.([]any)
	if !ok {
		return value
	}
	out := slices.Clone(quotas)
	for i, item := range quotas {
		quota, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if next, exists := s.models[usernameText(quota, "model_id")]; exists {
			copy := maps.Clone(quota)
			copy["model_id"] = next
			out[i] = copy
		}
	}
	return out
}

// containsReference tests exact path tokens only to report malformed affected data without modifying it.
func (s *usernameMigrationScope) containsReference(value string) bool {
	for _, token := range strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune(" \t\n\r\"'{}[],:=", r) }) {
		if s.repoReference(token, "") != token || s.url(token) != token {
			return true
		}
	}
	return false
}

// walkConfiguration rewrites documented semantic keys and retains opaque extension values and credentials.
func (s *usernameMigrationScope) walkConfiguration(value any, key string, effective map[string]string, row map[string]any) any {
	switch v := value.(type) {
	case string:
		if strings.HasSuffix(key, "_cmds") || key == "command" {
			return s.command(v)
		}
		return s.scalar(key, v, effective, row)
	case []any:
		env := effective
		if env == nil {
			env = usernameEnvironment(v)
		}
		out := make([]any, len(v))
		for i, item := range v {
			if entry, ok := item.(map[string]any); ok {
				if text, ok := entry["value"].(string); ok && usernameText(entry, "name") != "" {
					copy := maps.Clone(entry)
					copy["value"] = s.scalar(usernameText(entry, "name"), text, env, row)
					out[i] = copy
					continue
				}
			}
			out[i] = s.walkConfiguration(item, key, nil, row)
		}
		return out
	case map[string]any:
		env := effective
		if env == nil {
			env = usernameEnvironment(v)
		}
		out := maps.Clone(v)
		for name, item := range v {
			childKey := name
			if strings.HasSuffix(key, "_cmds") {
				childKey = key
			}
			if text, ok := item.(string); ok {
				out[name] = s.walkConfiguration(text, childKey, env, row)
			} else {
				out[name] = s.walkConfiguration(item, childKey, nil, row)
			}
		}
		return out
	}
	return value
}

// scalar recognizes local names and typed repository references, keeping remote model IDs intact.
func (s *usernameMigrationScope) scalar(key, value string, environment map[string]string, row map[string]any) string {
	endpointKey := map[string]string{"OPENAI_MODEL": "OPENAI_BASE_URL", "CLAW_EVAL_MODEL": "CLAW_EVAL_BASE_URL", "CLAW_EVAL_JUDGE_MODEL": "CLAW_EVAL_JUDGE_BASE_URL"}[key]
	if endpointKey != "" {
		if actual, ok := environment[key]; ok && actual != value {
			return value
		}
		if endpoint := environment[endpointKey]; endpoint != "" && !s.localOrigin(endpoint) {
			return value
		}
	}
	switch key {
	case "username", "Username", "CSGHUB_USER_NAME", "owner_username", "HF_USERNAME":
		if value == s.user.Username && (usernameID(row, "user_id") == s.user.ID || usernameText(row, "user_uuid") == s.user.UUID || usernameText(row, "source") == "csghub") {
			return s.user.Target
		}
	case "namespace", "Namespace", "owner_namespace", "hub-deploy-user":
		if value == s.user.Username {
			return s.user.Target
		}
	case "repo_path", "RepoPath", "REPO_ID", "csghub_model_id":
		return s.repoReference(value, "")
	case "SOURCE_DATASET", "TARGET_DATASET", "DATASET_ID", "dataset_path", "DatasetPath", "datasets", "Datasets", "DATASET_IDS":
		return s.referenceList(value, "dataset")
	case "repo_ids", "RepoIds":
		return s.referenceList(value, "")
	case "MODEL_ID", "model_path", "model_id":
		return s.repoReference(value, "model")
	case "model", "model_name", "legacy_model_id", "OPENAI_MODEL", "CLAW_EVAL_MODEL", "CLAW_EVAL_JUDGE_MODEL":
		// Public model names change only when mapped; HF-backed names remain unchanged.
		if next, ok := s.models[value]; ok {
			return next
		}
	case "MODEL_IDS":
		return s.referenceList(value, "model")
	case "CSGCLAW_LLM_MODELS":
		var models []string
		if json.Unmarshal([]byte(value), &models) != nil {
			return value
		}
		changed := false
		for i, model := range models {
			if next, ok := s.models[model]; ok && next != model {
				models[i] = next
				changed = true
			}
		}
		if changed {
			encoded, _ := json.Marshal(models)
			return string(encoded)
		}
	case "TEMPLATE_ID", "template_identifier", "template_name":
		prefix := ""
		ref := value
		if strings.HasPrefix(ref, "official.") {
			prefix = "official."
			ref = strings.TrimPrefix(ref, prefix)
		}
		return prefix + s.repoReference(ref, "code")
	case "HTTPCloneURL", "url", "URL", "base_url", "endpoint", "action_url", "CLAW_EVAL_BASE_URL", "CLAW_EVAL_JUDGE_BASE_URL":
		return s.url(value)
	case "ResourceID", "resource_id":
		if next, ok := s.models[strings.TrimPrefix(value, "csghub://serverless/")]; ok && strings.HasPrefix(value, "csghub://serverless/") {
			return "csghub://serverless/" + next
		}
	}
	return value
}

// referenceList supports exact scalar references and JSON arrays stored in string fields.
func (s *usernameMigrationScope) referenceList(value, kind string) string {
	var list []string
	if json.Unmarshal([]byte(value), &list) != nil {
		return s.repoReference(value, kind)
	}
	changed := false
	for i, old := range list {
		list[i] = s.repoReference(old, kind)
		changed = changed || list[i] != old
	}
	if !changed {
		return value
	}
	encoded, _ := json.Marshal(list)
	return string(encoded)
}

// command rewrites standalone literal paths/URLs and --flag=value arguments without interpreting shell code.
func (s *usernameMigrationScope) command(value string) string {
	var out strings.Builder
	for start := 0; start < len(value); {
		if strings.ContainsRune(" \t\n\r\"'`;|&()", rune(value[start])) {
			out.WriteByte(value[start])
			start++
			continue
		}
		end := start
		for end < len(value) && !strings.ContainsRune(" \t\n\r\"'`;|&()", rune(value[end])) {
			end++
		}
		token := value[start:end]
		prefix := ""
		candidate := token
		if key, rest, ok := strings.Cut(token, "="); ok {
			prefix = key + "="
			candidate = rest
		}
		next := s.url(candidate)
		if next == candidate {
			next = s.repoReference(candidate, "")
		}
		out.WriteString(prefix + next)
		start = end
	}
	return out.String()
}

// copyPrices preserves old billing history and copies prices by exact active local model paths.
// Billing keys use repository paths independently of HFPath and public model aliases.
func (s *usernameMigrationScope) copyPrices(ctx context.Context, tx bun.Tx, columns map[string]map[string]string) error {
	if len(s.paths) == 0 || columns["account_prices"] == nil {
		return nil
	}
	var resources []string
	for old := range s.paths {
		if s.hasRepoKind(old, "model") {
			resources = append(resources, "csghub://serverless/"+old)
		}
	}
	if len(resources) == 0 {
		return nil
	}
	slices.Sort(resources)
	rows, err := loadUsernameRows(ctx, tx, "account_prices", columns["account_prices"], `t.resource_id COLLATE "C" IN (?)`, bun.In(resources))
	if err != nil {
		return err
	}
	for _, row := range rows {
		resource := usernameText(row, "resource_id")
		oldPath, serverless := strings.CutPrefix(resource, "csghub://serverless/")
		newPath, mapped := s.paths[oldPath]
		if !serverless || !mapped || !s.hasRepoKind(oldPath, "model") || newPath == oldPath {
			continue
		}
		next := "csghub://serverless/" + newPath
		copy := maps.Clone(row)
		delete(copy, "id")
		copy["resource_id"] = next
		encoded, err := json.Marshal(copy)
		if err != nil {
			return err
		}
		fields := []string{}
		for field := range copy {
			fields = append(fields, quoteUsernameIdentifier(field))
		}
		sort.Strings(fields)
		_, err = tx.ExecContext(ctx, `INSERT INTO account_prices (`+strings.Join(fields, ",")+`) SELECT `+strings.Join(fields, ",")+` FROM jsonb_populate_record(NULL::account_prices,?::jsonb)`, string(encoded))
		if err != nil {
			return err
		}
	}
	return nil
}

// referenceOwnerMatches gives stable repository/dataset IDs precedence over stale path strings.
func (s *usernameMigrationScope) referenceOwnerMatches(table string, row map[string]any) bool {
	var repoID int64
	switch table {
	case "deploys", "dataviewers", "federation_adapter_sync_records":
		repoID = usernameID(row, "repo_id")
	case "mirrors":
		repoID = usernameID(row, "repository_id")
	case "dataset_purchase_tasks":
		repoID = s.datasets[usernameID(row, "dataset_id")]
	default:
		return true
	}
	_, exists := s.repos[repoID]
	return exists
}

// hasRepoKind allows different repository types to share the same exact namespace/name.
func (s *usernameMigrationScope) hasRepoKind(path, kind string) bool {
	if s.kinds[path] == kind {
		return true
	}
	for _, repo := range s.repos {
		if usernameText(repo, "path") == path && usernameText(repo, "repository_type") == kind {
			return true
		}
	}
	return false
}

// loadFileRuleCopies finds affected literal/regex rules in one query instead of one round trip per rule and model.
// Source rules stay untouched; target patterns retain the existing literal-versus-regex behavior.
func (s *usernameMigrationScope) loadFileRuleCopies(ctx context.Context, tx bun.Tx, columns map[string]string) ([]map[string]any, error) {
	if columns == nil {
		return nil, nil
	}
	var refs []map[string]string
	add := func(kind, old, next string) {
		refs = append(refs, map[string]string{
			"kind": kind, "old": old, "next": next, "literal_old": strings.ToLower(old),
			"literal_next": strings.ToLower(next), "regex_next": "^" + regexp.QuoteMeta(next) + "$",
		})
	}
	add("namespace", s.user.Username, s.user.Target)
	for _, old := range s.usernameReferenceKeys("model") {
		add("model_name", old, s.paths[old])
	}
	encoded, err := json.Marshal(refs)
	if err != nil {
		return nil, err
	}
	var copies []json.RawMessage
	err = tx.NewRaw(`SELECT to_jsonb(t) || jsonb_build_object('pattern', CASE
        WHEN t.pattern COLLATE "C"=r.literal_old COLLATE "C" THEN r.literal_next ELSE r.regex_next END)
      FROM repository_file_check_rules t
      JOIN jsonb_to_recordset(?::jsonb) AS r(kind text, old text, next text, literal_old text, literal_next text, regex_next text)
        ON t.rule_type COLLATE "C"=r.kind COLLATE "C"
      WHERE `+usernameMigrationActive(columns)+` AND (t.pattern COLLATE "C"=r.literal_old COLLATE "C"
         OR (r.old ~* t.pattern AND NOT r.next ~* t.pattern))
      ORDER BY t.id`, string(encoded)).Scan(ctx, &copies)
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, 0, len(copies))
	for _, raw := range copies {
		decoded, err := decodeUsernameJSON(string(raw))
		if err != nil {
			return nil, err
		}
		result = append(result, decoded.(map[string]any))
	}
	return result, nil
}

// copyFileRules retains shared source rules and preserves both literal whitelist entries and regex coverage.
func (s *usernameMigrationScope) copyFileRules(ctx context.Context, tx bun.Tx, columns map[string]map[string]string) error {
	table := "repository_file_check_rules"
	rows, err := s.loadFileRuleCopies(ctx, tx, columns[table])
	if err != nil {
		return err
	}
	for _, row := range rows {
		kind, targetPattern := usernameText(row, "rule_type"), usernameText(row, "pattern")
		var exists bool
		if err := tx.NewRaw(`SELECT EXISTS(SELECT 1 FROM repository_file_check_rules t WHERE rule_type COLLATE "C"=? COLLATE "C" AND pattern COLLATE "C"=? COLLATE "C" AND `+usernameMigrationActive(columns[table])+`)`, kind, targetPattern).Scan(ctx, &exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		copy := maps.Clone(row)
		delete(copy, "id")
		encoded, err := json.Marshal(copy)
		if err != nil {
			return err
		}
		fields := []string{}
		for field := range copy {
			fields = append(fields, quoteUsernameIdentifier(field))
		}
		sort.Strings(fields)
		if _, err := tx.ExecContext(ctx, `INSERT INTO repository_file_check_rules (`+strings.Join(fields, ",")+`) SELECT `+strings.Join(fields, ",")+` FROM jsonb_populate_record(NULL::repository_file_check_rules,?::jsonb)`, string(encoded)); err != nil {
			return err
		}
	}
	return nil
}
