package database

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

var (
	localModelFilterTestDBOnce sync.Once
	localModelFilterTestDB     *DB
	localModelFilterTestDBErr  error
)

// testLocalModelFilterDB returns a query-only SQLite handle. The tests only format
// SQL strings, so no tables are created.
func testLocalModelFilterDB(t *testing.T) *DB {
	t.Helper()
	localModelFilterTestDBOnce.Do(func() {
		localModelFilterTestDB, localModelFilterTestDBErr = NewDB(context.Background(), DBConfig{
			Dialect:          DialectSQLite,
			DSN:              "file:local_filter_test?mode=memory&cache=shared",
			DisableAuditHook: true,
		})
	})
	require.NoError(t, localModelFilterTestDBErr)
	return localModelFilterTestDB
}

var localModelFilterPlaceholder = regexp.MustCompile(`\?lr\d+`)

func testLocalModelFilterCriteria() *types.LocalModelFilterCriteria {
	return &types.LocalModelFilterCriteria{
		HardwareApplied:                 true,
		DiskFreeBytes:                   100 << 30,
		MaxMemoryBytes:                  32 << 30,
		MaxDownloadBytes:                50 << 30,
		ParamsCap:                       16,
		DiskMultiplier:                  2,
		Formats:                         []string{"gguf", "safetensors"},
		NativeFormats:                   []string{"mlx"},
		Tasks:                           []string{"text-generation", "text-to-image"},
		ConvertEnabled:                  true,
		ConvertArchitectures:            []string{"LlamaForCausalLM"},
		TaskAliases:                     map[string]string{"stable-diffusion": "text-to-image"},
		ImagePipelineSubstrings:         []string{"pipeline"},
		ImageClassFallbackSubstrings:    []string{"pipeline"},
		ImageUnsupportedClassSubstrings: []string{"videodiffusion"},
		ASRNameFamilies:                 []string{"Whisper-large-v3"},
		ASRArchSubstrings:               []string{"WhisperForConditionalGeneration"},
		TTSNameFamilies:                 []string{"kokoro"},
		TTSNameTokens:                   []string{"tts"},
		TTSTaskArchSubstrings:           []string{"ParlerTTSForConditionalGeneration"},
		TTSBackendArchSubstrings:        []string{"KokoroForConditionalGeneration"},
		TTSBackendNameSubstrings:        []string{"kokoro"},
		DiffusionGGUFArchitectures:      []string{"FluxForConditionalGeneration"},
		AllowEmptyImageClass:            true,
		UnsupportedFormatTags:           []string{"onnx"},
		UnsupportedRuntimeTags:          []string{"paddle"},
		QuantSubstrings:                 []string{"4bit"},
		QuantTokens:                     []string{"q4_k_m"},
		GGUFNonTextKeywords:             []string{"flux"},
		TagIDs: &types.LocalModelFilterTagIDs{
			GGUF:                 []int64{1},
			Safetensors:          []int64{2},
			PyTorch:              []int64{3},
			AnyGGUF:              []int64{4},
			Native:               []int64{5},
			UnsupportedFramework: []int64{6},
			UnsupportedRuntime:   []int64{7},
			RouteTags: map[string][]int64{
				localModelFilterRouteVideo: {8},
				localModelFilterRouteImage: {9},
				localModelFilterRouteASR:   {10},
				localModelFilterRouteTTS:   {11},
			},
		},
	}
}

func requireBoundPlaceholders(t *testing.T, sql string, named localModelFilterNamedArgs) {
	t.Helper()
	placeholders := localModelFilterPlaceholder.FindAllString(sql, -1)
	require.NotEmpty(t, placeholders)
	for _, placeholder := range placeholders {
		name := placeholder[1:]
		_, ok := named[name]
		require.Truef(t, ok, "placeholder %s has no bound argument", placeholder)
	}
}

func requireNoDanglingNamedArgs(t *testing.T, sql string, named localModelFilterNamedArgs) {
	t.Helper()
	used := make(map[string]struct{}, len(named))
	for _, placeholder := range localModelFilterPlaceholder.FindAllString(sql, -1) {
		used[placeholder[1:]] = struct{}{}
	}
	for name := range named {
		_, ok := used[name]
		require.Truef(t, ok, "named argument %s is not used by the SQL", name)
	}
}

func TestBuildLocalModelFilterFilter_BindsEveryPlaceholder(t *testing.T) {
	criteria := testLocalModelFilterCriteria()
	filter := buildLocalModelFilterFilter("repository", criteria, criteria.TagIDs)

	require.Len(t, filter.joins, 4)
	require.Contains(t, filter.joins[0].sql, "LEFT JOIN metadata AS lr_metadata")
	require.Contains(t, filter.joins[1].sql, "LEFT JOIN repository_statistics AS lr_stats")
	require.Contains(t, filter.joins[2].sql, "LEFT JOIN LATERAL")
	require.Contains(t, filter.joins[2].sql, "lr_expr")
	require.Contains(t, filter.joins[3].sql, "LEFT JOIN LATERAL")
	require.Contains(t, filter.joins[3].sql, "lr_task")

	require.Contains(t, filter.p, "lr_metadata.id IS NOT NULL")
	require.Contains(t, filter.p, "repository.id IN (SELECT rt.repository_id FROM repository_tags rt")
	require.Contains(t, filter.n, "repository.id IN (SELECT rt.repository_id FROM repository_tags rt")
	// The tag subquery must stay uncorrelated so PostgreSQL can hash it once
	// instead of running an index lookup for every candidate row.
	require.NotContains(t, filter.p+" "+filter.n, "repository_tags rt WHERE rt.repository_id")

	joinSQL := ""
	for _, join := range filter.joins {
		joinSQL += " " + join.sql
	}
	requireBoundPlaceholders(t, filter.p+" "+filter.n+joinSQL, filter.named)
	requireNoDanglingNamedArgs(t, filter.p+" "+filter.n+joinSQL, filter.named)
}

func TestBuildLocalModelFilterFilter_FoldsVocabularyIntoRegex(t *testing.T) {
	criteria := testLocalModelFilterCriteria()
	filter := buildLocalModelFilterFilter("repository", criteria, criteria.TagIDs)
	sql := filter.p + " " + filter.n

	require.Contains(t, sql, "lr_expr.class_lower ~ ?")
	require.Contains(t, sql, "lr_expr.arch ~ ?")
	require.Contains(t, filter.joins[3].sql, "lr_expr.path_norm ~ ?")
	// Keyword vocabularies are one alternation each; only the quant token
	// boundary match still needs LIKE (once in P and once in N).
	require.Equal(t, 2*len(criteria.QuantTokens), strings.Count(sql, " LIKE "))
	require.NotContains(t, sql, "%pipeline%")
}

func TestBuildLocalModelFilterFilter_ZeroBudgetsSkipHardwareRules(t *testing.T) {
	criteria := testLocalModelFilterCriteria()
	criteria.MaxMemoryBytes = 0
	criteria.DiskFreeBytes = 0
	criteria.MaxDownloadBytes = 0
	criteria.ParamsCap = 0
	filter := buildLocalModelFilterFilter("repository", criteria, criteria.TagIDs)

	require.NotContains(t, filter.p, "jsonb_array_elements")
	require.NotContains(t, filter.n, "jsonb_array_elements")
	require.NotContains(t, filter.p, "model_params <=")
	require.NotContains(t, filter.p, "total_size")
	requireBoundPlaceholders(t, filter.p+" "+filter.n, filter.named)
}

func TestLocalModelFilterCandidateBranches(t *testing.T) {
	criteria := testLocalModelFilterCriteria()
	branches := localModelFilterCandidateBranches(criteria, criteria.TagIDs)
	require.Len(t, branches, 6)

	reasons := make(map[string]struct{}, len(branches))
	for _, branch := range branches {
		reasons[branch.reason] = struct{}{}
		require.NotEmpty(t, branch.cond)
		require.NotEmpty(t, branch.named)
		requireBoundPlaceholders(t, branch.cond, branch.named)
	}
	for _, reason := range []string{
		types.LocalModelFilterReasonMissingArchitecture,
		types.LocalModelFilterReasonMissingParams,
		types.LocalModelFilterReasonMissingSize,
		types.LocalModelFilterReasonMissingMemory,
		types.LocalModelFilterReasonDualFormat,
		types.LocalModelFilterReasonGGUFMetadataMissing,
	} {
		_, ok := reasons[reason]
		require.Truef(t, ok, "missing candidate branch %s", reason)
	}

	zeroBudget := testLocalModelFilterCriteria()
	zeroBudget.MaxMemoryBytes = 0
	zeroBudget.ParamsCap = 0
	require.Len(t, localModelFilterCandidateBranches(zeroBudget, zeroBudget.TagIDs), 2)
}

func TestLocalModelFilterRulesSharePredicates(t *testing.T) {
	criteria := testLocalModelFilterCriteria()
	b := newLocalModelFilterSQLBuilder()
	e := buildLocalModelFilterCommon("repository", criteria, criteria.TagIDs, b)
	pred := buildLocalModelFilterPredicates(criteria, e, b)

	// The predicate and the candidate branches must embed the same strings, so a
	// rule change cannot land in only one of the two rule sets.
	filter := buildLocalModelFilterFilter("repository", criteria, criteria.TagIDs)
	for name, expr := range map[string]string{
		"memApplicable":    pred.memApplicable,
		"diskApplicable":   pred.diskApplicable,
		"archApplicable":   pred.archApplicable,
		"paramsApplicable": pred.paramsApplicable,
		"quantApplicable":  pred.quantApplicable,
		"hasQuantArray":    pred.hasQuantArray,
		"quantArray":       pred.quantArray,
		"miniBytes":        pred.miniBytes,
		"sizeProxy":        pred.sizeProxy,
		"paramsProxy":      pred.paramsProxy,
	} {
		require.Containsf(t, filter.p+" "+filter.n, expr, "predicate must use the shared %s expression", name)
	}

	var candidateConds []string
	for _, branch := range localModelFilterCandidateBranches(criteria, criteria.TagIDs) {
		candidateConds = append(candidateConds, branch.cond)
	}
	joined := strings.Join(candidateConds, "\n")
	for name, expr := range map[string]string{
		"archApplicable":        pred.archApplicable,
		"missingSizeApplicable": pred.missingSizeApplicable,
		"hasQuantArray":         pred.hasQuantArray,
		"quantArray":            pred.quantArray,
	} {
		require.Containsf(t, joined, expr, "candidate branches must use the shared %s expression", name)
	}
}

func TestLocalModelFilterCandidateBranches_SkipMissingParamsWithExplicitRange(t *testing.T) {
	criteria := testLocalModelFilterCriteria()
	min := 1.0
	criteria.ModelParamsMin = &min
	branches := localModelFilterCandidateBranches(criteria, criteria.TagIDs)
	for _, branch := range branches {
		require.NotEqual(t, types.LocalModelFilterReasonMissingParams, branch.reason)
	}
}

func TestLocalModelFilterTagConditionsUseExists(t *testing.T) {
	conditions := localModelFilterTagConditions("repository", &types.RepoFilter{
		Tags: []types.TagReq{
			{Category: "task", Name: "text-to-image"},
			{Category: "framework", Name: "gguf"},
		},
	})
	require.Len(t, conditions, 2)
	for _, condition := range conditions {
		require.Contains(t, condition.cond, "EXISTS (SELECT 1 FROM repository_tags")
		require.Contains(t, condition.cond, "repository.id")
		require.Len(t, condition.args, 2)
	}
}

func TestApplyExplicitModelParamsFilter(t *testing.T) {
	db := testLocalModelFilterDB(t)

	max := 10.0
	min := 2.0
	q := db.Operator.Core.NewSelect().Model((*Repository)(nil))
	applyExplicitModelParamsFilter(q, types.ModelRepo, "repository", &types.RepoFilter{
		ModelParamsMin: &min,
		ModelParamsMax: &max,
	})
	sql := q.String()
	require.Contains(t, sql, "INNER JOIN metadata AS range_metadata")
	require.Contains(t, sql, "range_metadata.model_params_valid = TRUE")
	require.Contains(t, sql, "range_metadata.model_params >= 2")
	require.Contains(t, sql, "range_metadata.model_params <= 10")

	// The candidate query is not a model list: the helper must not touch it.
	q = db.Operator.Core.NewSelect().Model((*Repository)(nil))
	applyExplicitModelParamsFilter(q, types.DatasetRepo, "repository", &types.RepoFilter{ModelParamsMax: &max})
	require.NotContains(t, q.String(), "range_metadata")
}

func TestApplyLocalModelFilterBoost(t *testing.T) {
	db := testLocalModelFilterDB(t)

	q := db.Operator.Core.NewSelect().Model((*Repository)(nil))
	applyLocalModelFilterBoost(q, "repository", &types.RepoFilter{
		LocalModelFilter: &types.LocalModelFilterCriteria{BoostOrgs: []string{"nvidia", "amd"}},
	})
	sql := q.String()
	require.Contains(t, sql, "CASE WHEN split_part(repository.path, '/', 1) IN ('nvidia', 'amd') THEN 0 ELSE 1 END")

	// No local-model-filter criteria means the old APIs keep their SQL unchanged.
	q = db.Operator.Core.NewSelect().Model((*Repository)(nil))
	applyLocalModelFilterBoost(q, "repository", &types.RepoFilter{})
	require.NotContains(t, q.String(), "split_part")
}

func TestApplyLocalModelFilterSearchUsesDataPredicate(t *testing.T) {
	db := testLocalModelFilterDB(t)

	q := db.Operator.Core.NewSelect().Model((*Repository)(nil))
	applyLocalModelFilterSearch(q, &types.RepoFilter{Search: "Flux"}, true, "opencsgchinese")
	require.Contains(t, q.String(), "repository.search_vector @@")

	q = db.Operator.Core.NewSelect().Model((*Repository)(nil))
	applyLocalModelFilterSearch(q, &types.RepoFilter{Search: "Flux"}, false, "")
	require.Contains(t, q.String(), "LOWER(repository.path) LIKE '%flux%'")
}

func TestReasonPriority(t *testing.T) {
	order := []string{
		types.LocalModelFilterReasonMissingArchitecture,
		types.LocalModelFilterReasonMissingParams,
		types.LocalModelFilterReasonMissingSize,
		types.LocalModelFilterReasonMissingMemory,
		types.LocalModelFilterReasonDualFormat,
		types.LocalModelFilterReasonGGUFMetadataMissing,
	}
	for i := 1; i < len(order); i++ {
		require.Less(t, reasonPriority(order[i-1]), reasonPriority(order[i]))
	}
}

func TestLocalModelFilterTagIDsFromTags(t *testing.T) {
	tags := []Tag{
		{ID: 1, Name: "GGUF", Category: "framework"},
		{ID: 2, Name: "safetensors", Category: "framework"},
		{ID: 3, Name: "gguf", Category: "runtime_framework"},
		{ID: 4, Name: "text-to-image", Category: "task"},
		{ID: 5, Name: "automatic-speech-recognition", Category: "task"},
		{ID: 6, Name: "stable-diffusion", Category: "task"},
		{ID: 7, Name: "text-to-speech", Category: "task"},
		{ID: 8, Name: "mlx", Category: "framework"},
		{ID: 9, Name: "onnx", Category: "framework"},
		{ID: 10, Name: "paddle", Category: "runtime_framework"},
	}
	c := &types.LocalModelFilterCriteria{
		NativeFormats:          []string{"MLX"},
		UnsupportedFormatTags:  []string{"onnx"},
		UnsupportedRuntimeTags: []string{"paddle"},
		TaskAliases:            map[string]string{"stable-diffusion": "text-to-image"},
	}

	ids := localModelFilterTagIDsFromTags(tags, c)

	// A task tag must reach RouteTags; missing this made every task route empty.
	require.Equal(t, []int64{4, 6}, ids.RouteTags[localModelFilterRouteImage])
	require.Equal(t, []int64{5}, ids.RouteTags[localModelFilterRouteASR])
	require.Equal(t, []int64{7}, ids.RouteTags[localModelFilterRouteTTS])
	require.Empty(t, ids.RouteTags[localModelFilterRouteVideo])

	// Format IDs are matched case-insensitively, both framework and runtime.
	require.Equal(t, []int64{1, 3}, ids.GGUF)
	require.Equal(t, []int64{2}, ids.Safetensors)
	require.Equal(t, []int64{1, 3}, ids.AnyGGUF)
	require.Equal(t, []int64{8}, ids.Native)
	require.Equal(t, []int64{9}, ids.UnsupportedFramework)
	require.Equal(t, []int64{10}, ids.UnsupportedRuntime)
}

func TestBuildLocalModelFilterFilter_UsesAliasInTagSubquery(t *testing.T) {
	criteria := testLocalModelFilterCriteria()
	filter := buildLocalModelFilterFilter("r", criteria, criteria.TagIDs)
	sql := filter.p + " " + filter.n

	require.Contains(t, sql, "r.id IN (SELECT rt.repository_id FROM repository_tags rt")
	require.NotContains(t, sql, "repository.id IN (SELECT rt.repository_id FROM repository_tags rt")
}
