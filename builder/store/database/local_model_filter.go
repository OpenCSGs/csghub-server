package database

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/schema"
	"opencsg.com/csghub-server/common/types"
)

const (
	localModelFilterRouteVideo = "video"
	localModelFilterRouteImage = "image"
	localModelFilterRouteASR   = "asr"
	localModelFilterRouteTTS   = "tts"
	localModelFilterRouteText  = "text"
)

// localModelFilterRouteNames maps each non-text route to the task tag names that
// put a repository on that route.
var localModelFilterRouteNames = map[string][]string{
	localModelFilterRouteVideo: {"image-to-video", "text-to-video", "video-text-to-text"},
	localModelFilterRouteImage: {"text-to-image", "image-to-image"},
	localModelFilterRouteASR:   {"automatic-speech-recognition"},
	localModelFilterRouteTTS:   {"text-to-speech"},
}

// localModelFilterNamedArgs binds the placeholders produced by
// localModelFilterSQLBuilder. Named placeholders keep the argument order
// independent of how the expressions are assembled into the final predicate.
type localModelFilterNamedArgs map[string]any

func (a localModelFilterNamedArgs) AppendNamedArg(fmter schema.Formatter, b []byte, name string) ([]byte, bool) {
	v, ok := a[name]
	if !ok {
		return b, false
	}
	return fmter.AppendQuery(b, "?", v), true
}

type localModelFilterSQLBuilder struct {
	named map[string]any
	seq   int
}

func newLocalModelFilterSQLBuilder() *localModelFilterSQLBuilder {
	return &localModelFilterSQLBuilder{named: make(map[string]any)}
}

func (b *localModelFilterSQLBuilder) bind(v any) string {
	name := fmt.Sprintf("lr%d", b.seq)
	b.seq++
	b.named[name] = v
	return "?" + name
}

func (b *localModelFilterSQLBuilder) bindIn(ids []int64) string {
	if len(ids) == 0 {
		return "(NULL)"
	}
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, b.bind(id))
	}
	return "(" + strings.Join(parts, ",") + ")"
}

func (b *localModelFilterSQLBuilder) bindStrings(values []string) string {
	if len(values) == 0 {
		return "(NULL)"
	}
	parts := make([]string, 0, len(values))
	for _, v := range values {
		parts = append(parts, b.bind(v))
	}
	return "(" + strings.Join(parts, ",") + ")"
}

func (b *localModelFilterSQLBuilder) matchAny(expr string, values []string) string {
	return b.regexAny(expr, values, false)
}

func (b *localModelFilterSQLBuilder) matchAnyLower(expr string, values []string) string {
	return b.regexAny(expr, values, true)
}

// matchAny folds a vocabulary into one alternation instead of one LIKE per
// keyword. The list endpoint evaluates these expressions for every row of the
// page query, and dozens of separate LIKE passes dominated the scan cost.
// Matching stays substring-based, so `%keyword%` and `(keyword)` agree.
func (b *localModelFilterSQLBuilder) regexAny(expr string, values []string, lower bool) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		if lower {
			v = strings.ToLower(v)
		}
		if v == "" {
			continue
		}
		parts = append(parts, regexpEscape(v))
	}
	if len(parts) == 0 {
		return "FALSE"
	}
	return fmt.Sprintf("%s ~ %s", expr, b.bind("("+strings.Join(parts, "|")+")"))
}

func tagExists(alias string, ids []int64, b *localModelFilterSQLBuilder) string {
	if len(ids) == 0 {
		return "FALSE"
	}
	return fmt.Sprintf("EXISTS (SELECT 1 FROM repository_tags rt WHERE rt.repository_id = %s.id AND rt.count > 0 AND rt.tag_id IN %s)", alias, b.bindIn(ids))
}

type localModelFilterCommon struct {
	hasGGUF        string
	hasSafetensors string
	hasPyTorch     string
	hasAnyGGUF     string
	hasNative      string
	isGGUF         string
	isText         string
	isImage        string
	isASR          string
	isTTS          string
	isVideo        string

	classLower string
	archRaw    string
	imageClass string
	asrName    string
	ttsName    string
	ttsToken   string
	asrArch    string
	ttsArch    string
	// unsupportedClass matches class names Lite treats as unsupported diffusers
	// pipelines; ttsBackendName matches backend-only TTS repositories by path.
	unsupportedClass string
	ttsBackendName   string

	// exprJoin and taskJoin compute the shared string expressions and the
	// routing task once per row. The task expression contains dozens of
	// keyword matches; inlining it into P, N and every candidate branch
	// multiplied that work per row and turned the page query into a
	// multi-second scan.
	exprJoin string
	taskJoin string
}

func buildLocalModelFilterCommon(alias string, c *types.LocalModelFilterCriteria, ids *types.LocalModelFilterTagIDs, b *localModelFilterSQLBuilder) *localModelFilterCommon {
	e := &localModelFilterCommon{}
	e.hasGGUF = tagExists(alias, ids.GGUF, b)
	e.hasSafetensors = tagExists(alias, ids.Safetensors, b)
	e.hasPyTorch = tagExists(alias, ids.PyTorch, b)
	e.hasAnyGGUF = tagExists(alias, ids.AnyGGUF, b)
	e.hasNative = tagExists(alias, ids.Native, b)
	bigThree := fmt.Sprintf("(%s OR %s OR %s)", e.hasGGUF, e.hasSafetensors, e.hasPyTorch)
	e.isGGUF = fmt.Sprintf("(%s OR (NOT %s AND %s))", e.hasGGUF, bigThree, e.hasAnyGGUF)

	e.classLower = "lr_expr.class_lower"
	e.archRaw = "lr_expr.arch"
	pathLower := fmt.Sprintf("LOWER(%s.path)", alias)
	// One lateral computes every string expression the rules share: the path is
	// lowered and normalized once, and the metadata string columns are lowered
	// once, instead of repeating regexp_replace/LOWER for each rule.
	e.exprJoin = fmt.Sprintf(`LEFT JOIN LATERAL (SELECT
%s AS lower_path,
regexp_replace(%s, '[-_. ]', '', 'g') AS path_norm,
',' || regexp_replace(%s, '[-_./\s]', ',', 'g') || ',' AS path_tokens,
LOWER(COALESCE(lr_metadata.class_name, '')) AS class_lower,
COALESCE(lr_metadata.architecture, '') AS arch) lr_expr ON TRUE`, pathLower, pathLower, pathLower)
	pathNorm := "lr_expr.path_norm"
	pathLowerExpr := "lr_expr.lower_path"

	e.imageClass = fmt.Sprintf("(%s OR %s)",
		b.matchAnyLower(e.classLower, c.ImagePipelineSubstrings),
		b.matchAnyLower(e.classLower, c.ImageClassFallbackSubstrings),
	)

	e.asrName = b.matchAny(pathNorm, normalizeFamilies(c.ASRNameFamilies))
	e.ttsName = b.matchAny(pathNorm, normalizeFamilies(c.TTSNameFamilies))
	e.ttsToken = "FALSE"
	if len(c.TTSNameTokens) > 0 {
		parts := make([]string, 0, len(c.TTSNameTokens))
		for _, token := range c.TTSNameTokens {
			parts = append(parts, fmt.Sprintf("%s ~ %s", pathLowerExpr, b.bind(fmt.Sprintf("(^|[^a-z0-9])%s([^a-z0-9]|$)", regexpEscape(token)))))
		}
		e.ttsToken = "(" + strings.Join(parts, " OR ") + ")"
	}
	e.asrArch = b.matchAny(e.archRaw, c.ASRArchSubstrings)
	e.ttsArch = b.matchAny(e.archRaw, c.TTSTaskArchSubstrings)
	e.unsupportedClass = b.matchAnyLower(e.classLower, c.ImageUnsupportedClassSubstrings)
	e.ttsBackendName = b.matchAny(pathLowerExpr, c.TTSBackendNameSubstrings)

	routeTag := func(route string) string { return tagExists(alias, ids.RouteTags[route], b) }
	taskExpr := fmt.Sprintf(`CASE
WHEN %s THEN '%s'
WHEN %s THEN '%s'
WHEN %s THEN '%s'
WHEN %s THEN '%s'
WHEN %s THEN '%s'
WHEN %s THEN '%s'
WHEN %s THEN '%s'
WHEN %s THEN '%s'
WHEN %s THEN '%s'
ELSE '%s' END`,
		routeTag(localModelFilterRouteVideo), localModelFilterRouteVideo,
		routeTag(localModelFilterRouteImage), localModelFilterRouteImage,
		routeTag(localModelFilterRouteASR), localModelFilterRouteASR,
		routeTag(localModelFilterRouteTTS), localModelFilterRouteTTS,
		e.asrName, localModelFilterRouteASR,
		fmt.Sprintf("(%s OR %s)", e.ttsName, e.ttsToken), localModelFilterRouteTTS,
		e.imageClass, localModelFilterRouteImage,
		e.asrArch, localModelFilterRouteASR,
		e.ttsArch, localModelFilterRouteTTS,
		localModelFilterRouteText,
	)

	e.taskJoin = fmt.Sprintf("LEFT JOIN LATERAL (SELECT %s AS task) lr_task ON TRUE", taskExpr)

	e.isText = fmt.Sprintf("(lr_task.task = '%s')", localModelFilterRouteText)
	e.isImage = fmt.Sprintf("(lr_task.task = '%s')", localModelFilterRouteImage)
	e.isASR = fmt.Sprintf("(lr_task.task = '%s')", localModelFilterRouteASR)
	e.isTTS = fmt.Sprintf("(lr_task.task = '%s')", localModelFilterRouteTTS)
	e.isVideo = fmt.Sprintf("(lr_task.task = '%s')", localModelFilterRouteVideo)
	return e
}

type localModelFilterJoin struct {
	sql  string
	args localModelFilterNamedArgs
}

type localModelFilterFilter struct {
	joins []localModelFilterJoin
	p     string
	n     string
	named localModelFilterNamedArgs
}

// localModelFilterPredicates holds the applicability and verdict expressions
// that the three-state predicate and the candidate branches both need. They are
// built once per criteria so the two rule sets cannot drift apart.
type localModelFilterPredicates struct {
	hasQuantArray string
	quantArray    string
	miniRaw       string
	miniBytes     string
	sizeProxy     string
	paramsProxy   string

	memApplicable         string
	diskApplicable        string
	archApplicable        string
	paramsApplicable      string
	quantApplicable       string
	missingSizeApplicable string

	pMem, nMem         string
	pDisk, nDisk       string
	pArch, nArch       string
	pParams, nParams   string
	pGGUFMem, nGGUFMem string
}

// buildLocalModelFilterPredicates builds the shared expressions with the given
// builder so its binds and the predicate that consumes them stay consistent.
func buildLocalModelFilterPredicates(c *types.LocalModelFilterCriteria, e *localModelFilterCommon, b *localModelFilterSQLBuilder) *localModelFilterPredicates {
	memBudget := c.MaxMemoryBytes
	diskBudget := c.DiskFreeBytes
	pred := &localModelFilterPredicates{
		hasQuantArray: "(lr_metadata.id IS NOT NULL AND jsonb_typeof(lr_metadata.quantizations) = 'array')",
		quantArray:    localModelFilterQuantizations(),
		miniRaw:       "COALESCE(lr_metadata.mini_gpu_memory_gb,0)",
		paramsProxy:   "(lr_metadata.model_params_valid AND lr_metadata.model_params > 0)",
	}
	pred.miniBytes = fmt.Sprintf("(%s * 1073741824)", pred.miniRaw)
	pred.sizeProxy = fmt.Sprintf(`(CASE WHEN COALESCE(lr_stats.total_size,0) > 0 THEN COALESCE(lr_stats.total_size,0)
WHEN %s THEN lr_metadata.model_params * 2000000000
ELSE 0 END)`, pred.paramsProxy)

	convertParts := fmt.Sprintf("%s AND NOT %s AND NOT %s", e.isText, e.isGGUF, e.hasNative)
	pred.archApplicable = fmt.Sprintf("(%s)", convertParts)
	pred.paramsApplicable = fmt.Sprintf("(%s AND %f > 0)", convertParts, c.ParamsCap)
	pred.memApplicable = fmt.Sprintf("(NOT %s AND %d > 0)", e.isGGUF, memBudget)
	pred.diskApplicable = fmt.Sprintf("(NOT %s AND %d > 0)", e.isGGUF, diskBudget)
	pred.quantApplicable = fmt.Sprintf("(NOT %s AND NOT %s)", e.isGGUF, e.hasNative)
	pred.missingSizeApplicable = fmt.Sprintf("(NOT %s AND (%d > 0 OR (%d > 0 AND %s <= 0 AND NOT %s)))",
		e.isGGUF, diskBudget, memBudget, pred.miniRaw, pred.paramsProxy)

	pred.pMem, pred.nMem = "FALSE", "FALSE"
	if memBudget > 0 {
		pred.pMem = fmt.Sprintf("(((%s > 0 AND %s <= %d) OR (%s <= 0 AND %s > 0)) AND (%s = 0 OR %s <= %d))",
			pred.miniBytes, pred.miniBytes, memBudget, pred.miniBytes, pred.sizeProxy, pred.sizeProxy, pred.sizeProxy, memBudget)
		pred.nMem = fmt.Sprintf("((%s > 0 AND %s > %d) OR (%s > 0 AND %s > %d))",
			pred.miniBytes, pred.miniBytes, memBudget, pred.sizeProxy, pred.sizeProxy, memBudget)
	}

	multExpr := fmt.Sprintf("(CASE WHEN %s AND NOT %s AND NOT %s THEN %d ELSE 1 END)", e.isText, e.isGGUF, e.hasNative, c.DiskMultiplier)
	pred.pDisk, pred.nDisk = "FALSE", "FALSE"
	if diskBudget > 0 {
		pred.pDisk = fmt.Sprintf("(COALESCE(lr_stats.total_size,0) > 0 AND COALESCE(lr_stats.total_size,0)::numeric * %s <= %d)", multExpr, diskBudget)
		pred.nDisk = fmt.Sprintf("(COALESCE(lr_stats.total_size,0) > 0 AND COALESCE(lr_stats.total_size,0)::numeric * %s > %d)", multExpr, diskBudget)
	}

	pred.pArch = fmt.Sprintf("(lr_metadata.id IS NOT NULL AND %s <> '' AND %s IN %s)", e.archRaw, e.archRaw, b.bindStrings(c.ConvertArchitectures))
	pred.nArch = fmt.Sprintf("(lr_metadata.id IS NOT NULL AND %s <> '' AND %s NOT IN %s)", e.archRaw, e.archRaw, b.bindStrings(c.ConvertArchitectures))

	pred.pParams, pred.nParams = "FALSE", "FALSE"
	if c.ParamsCap > 0 {
		pred.pParams = fmt.Sprintf("(lr_metadata.id IS NOT NULL AND lr_metadata.model_params_valid AND lr_metadata.model_params <= %f)", c.ParamsCap)
		pred.nParams = fmt.Sprintf("(lr_metadata.id IS NOT NULL AND lr_metadata.model_params_valid AND lr_metadata.model_params > %f)", c.ParamsCap)
	}

	quantMini := localModelFilterQuantMini()
	pred.pGGUFMem, pred.nGGUFMem = "FALSE", "FALSE"
	if memBudget > 0 {
		pred.pGGUFMem = fmt.Sprintf("(%s AND EXISTS (SELECT 1 FROM jsonb_array_elements(%s) q WHERE %s > 0 AND %s <= %d))",
			pred.hasQuantArray, pred.quantArray, quantMini, quantMini, memBudget)
		pred.nGGUFMem = fmt.Sprintf("(%s AND EXISTS (SELECT 1 FROM jsonb_array_elements(%s) q WHERE %s > 0) AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(%s) q WHERE %s > 0 AND %s <= %d))",
			pred.hasQuantArray, pred.quantArray, quantMini, pred.quantArray, quantMini, quantMini, memBudget)
	}
	return pred
}

func buildLocalModelFilterFilter(alias string, c *types.LocalModelFilterCriteria, ids *types.LocalModelFilterTagIDs) *localModelFilterFilter {
	b := newLocalModelFilterSQLBuilder()
	joins := []localModelFilterJoin{
		{sql: fmt.Sprintf("LEFT JOIN metadata AS lr_metadata ON lr_metadata.repository_id = %s.id", alias)},
		{sql: fmt.Sprintf("LEFT JOIN repository_statistics AS lr_stats ON lr_stats.repository_id = %s.id AND lr_stats.branch = %s.default_branch", alias, alias)},
	}
	e := buildLocalModelFilterCommon(alias, c, ids, b)
	joins = append(joins,
		localModelFilterJoin{sql: e.exprJoin},
		localModelFilterJoin{sql: e.taskJoin, args: b.named},
	)
	unsupportedClass := e.unsupportedClass
	ttsBackendName := e.ttsBackendName

	// Step 2b: only repositories without any big-three or gguf-named tag fall
	// back to the unsupported format/runtime tag lists.
	unsupportedFormat := fmt.Sprintf("(NOT (%s OR %s OR %s) AND NOT %s AND (%s OR %s))",
		e.hasGGUF, e.hasSafetensors, e.hasPyTorch, e.hasAnyGGUF,
		tagExists(alias, ids.UnsupportedFramework, b), tagExists(alias, ids.UnsupportedRuntime, b))

	formatsContains := func(name string) bool { return containsString(c.Formats, name) }
	otherFrameworkIn := "FALSE"
	if len(c.Formats) > 0 {
		otherFrameworkIn = fmt.Sprintf(`EXISTS (SELECT 1 FROM repository_tags rt
JOIN tags t ON t.id = rt.tag_id
WHERE rt.repository_id = %s.id AND rt.count > 0 AND t.scope = 'model'
  AND LOWER(t.category) IN ('framework','runtime_framework')
  AND LOWER(t.name) IN %s)`, alias, b.bindStrings(c.Formats))
	}
	fmtInFormats := fmt.Sprintf(`(CASE
WHEN %s THEN %s
WHEN %s THEN %s
WHEN %s THEN %s
WHEN %s THEN %s
ELSE %s END)`,
		e.hasGGUF, boolSQL(formatsContains("gguf")),
		e.hasSafetensors, boolSQL(formatsContains("safetensors")),
		e.hasPyTorch, boolSQL(formatsContains("pytorch")),
		e.hasAnyGGUF, boolSQL(formatsContains("gguf")),
		otherFrameworkIn,
	)
	fmtPass := fmt.Sprintf("(%s OR %s)", fmtInFormats, e.hasNative)

	ggufNonText := fmt.Sprintf("(%s AND %s)", e.isGGUF, b.matchAnyLower(fmt.Sprintf("LOWER(%s.name)", alias), c.GGUFNonTextKeywords))
	ggufImage := fmt.Sprintf("(%s AND (%s OR %s IN %s OR %s OR %s))",
		e.isGGUF, e.isImage, "LOWER(COALESCE(lr_metadata.architecture, ''))", b.bindStrings(c.DiffusionGGUFArchitectures), e.imageClass, unsupportedClass)

	pred := buildLocalModelFilterPredicates(c, e, b)
	memBudget := c.MaxMemoryBytes

	pImage := fmt.Sprintf("(lr_metadata.id IS NOT NULL AND (%s OR (%s = '' AND %t)))", e.imageClass, e.classLower, c.AllowEmptyImageClass)
	nImage := fmt.Sprintf("(lr_metadata.id IS NOT NULL AND (%s OR (%s <> '' AND NOT %s)))", unsupportedClass, e.classLower, e.imageClass)

	ttsBackendArch := b.matchAny(e.archRaw, c.TTSBackendArchSubstrings)
	pTTS := fmt.Sprintf("((lr_metadata.id IS NOT NULL AND %s) OR %s)", ttsBackendArch, ttsBackendName)
	nTTS := fmt.Sprintf("(lr_metadata.id IS NOT NULL AND NOT %s AND NOT %s)", ttsBackendName, ttsBackendArch)

	quantMatch := b.matchAny("lr_expr.lower_path", c.QuantSubstrings)
	tokenParts := make([]string, 0, len(c.QuantTokens))
	for _, token := range c.QuantTokens {
		tokenParts = append(tokenParts, fmt.Sprintf("lr_expr.path_tokens LIKE %s ESCAPE '\\'",
			b.bind("%,"+escapeLikePattern(token)+",%")))
	}
	if len(tokenParts) > 0 {
		quantMatch = "(" + quantMatch + " OR " + strings.Join(tokenParts, " OR ") + ")"
	}

	taskAllowed := fmt.Sprintf(`(
(%s AND (%s OR %s)) OR
(%s AND %s) OR
(%s AND %s))`,
		e.isImage, boolSQL(containsString(c.Tasks, types.LocalModelFilterSupportedTaskImage)), boolSQL(containsString(c.Tasks, types.LocalModelFilterSupportedTaskImageToImage)),
		e.isASR, boolSQL(containsString(c.Tasks, types.LocalModelFilterSupportedTaskASR)),
		e.isTTS, boolSQL(containsString(c.Tasks, types.LocalModelFilterSupportedTaskTTS)),
	)

	pParts := []string{
		fmt.Sprintf("(NOT %s OR %s)", e.isText, fmtPass),
		fmt.Sprintf("(NOT %s OR %s)", pred.paramsApplicable, pred.pParams),
		fmt.Sprintf("(NOT %s OR %s)", pred.memApplicable, pred.pMem),
		fmt.Sprintf("(NOT %s OR %s)", pred.diskApplicable, pred.pDisk),
		fmt.Sprintf("(NOT %s OR %s)", pred.archApplicable, pred.pArch),
		fmt.Sprintf("(NOT %s OR %s)", pred.archApplicable, boolSQL(c.ConvertEnabled)),
		fmt.Sprintf("(NOT %s OR %s)", e.isImage, pImage),
		fmt.Sprintf("(NOT %s OR %s)", e.isTTS, pTTS),
		fmt.Sprintf("(NOT %s OR %s)", pred.quantApplicable, fmt.Sprintf("NOT %s", quantMatch)),
		fmt.Sprintf("(NOT %s OR %s)", fmt.Sprintf("(%s AND %d > 0)", e.isGGUF, memBudget), pred.pGGUFMem),
	}
	nParts := []string{
		e.isVideo,
		fmt.Sprintf("((%s OR %s OR %s) AND NOT %s)", e.isImage, e.isASR, e.isTTS, taskAllowed),
		fmt.Sprintf("(%s AND NOT %s)", e.isText, fmtPass),
		ggufNonText,
		ggufImage,
		fmt.Sprintf("(%s AND %s)", pred.paramsApplicable, pred.nParams),
		fmt.Sprintf("(%s AND %s)", pred.memApplicable, pred.nMem),
		fmt.Sprintf("(%s AND %s)", pred.diskApplicable, pred.nDisk),
		fmt.Sprintf("(%s AND %s)", pred.archApplicable, pred.nArch),
		fmt.Sprintf("(%s AND NOT %t)", pred.archApplicable, c.ConvertEnabled),
		fmt.Sprintf("(%s AND %s)", e.isImage, nImage),
		fmt.Sprintf("(%s AND %s)", e.isTTS, nTTS),
		fmt.Sprintf("(%s AND %s)", e.isText, unsupportedClass),
		unsupportedFormat,
		fmt.Sprintf("(%s AND %s)", pred.quantApplicable, quantMatch),
		fmt.Sprintf("(%s AND %s)", fmt.Sprintf("(%s AND %d > 0)", e.isGGUF, memBudget), pred.nGGUFMem),
	}

	return &localModelFilterFilter{
		joins: joins,
		p:     strings.Join(pParts, " AND "),
		n:     strings.Join(nParts, " OR "),
		named: b.named,
	}
}

func boolSQL(v bool) string {
	if v {
		return "TRUE"
	}
	return "FALSE"
}

// localModelFilterQuantizations returns a JSONB array expression that is safe to
// pass to jsonb_array_length and jsonb_array_elements. PostgreSQL does not
// guarantee AND evaluation order, so a sibling jsonb_typeof(...) = 'array'
// guard does not protect those calls: the planner may evaluate the length or
// the set-returning function first and fail on an object/string/NULL value.
func localModelFilterQuantizations() string {
	return "CASE WHEN jsonb_typeof(lr_metadata.quantizations) = 'array' THEN lr_metadata.quantizations ELSE '[]'::jsonb END"
}

// localModelFilterQuantMini reads one quantizations entry's mini GPU memory in
// bytes, treating a non-numeric value as 0.
func localModelFilterQuantMini() string {
	return `(CASE WHEN (q->>'mini_gpu_memory_gb') ~ '^[0-9]+(\.[0-9]+){0,1}$' THEN (q->>'mini_gpu_memory_gb')::numeric ELSE 0 END) * 1073741824`
}

func containsString(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

func normalizeFamilies(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.ToLower(strings.NewReplacer("-", "", "_", "", ".", "", " ", "").Replace(v))
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func regexpEscape(v string) string {
	return strings.NewReplacer(`\`, `\\`, `.`, `\.`, `+`, `\+`, `*`, `\*`, `?`, `\?`, `(`, `\(`, `)`, `\)`, `[`, `\[`, `]`, `\]`, `{`, `\{`, `}`, `\}`, `^`, `\^`, `$`, `\$`, `|`, `\|`).Replace(v)
}

func (s *repoStoreImpl) ensureLocalModelFilterTagIDs(ctx context.Context, c *types.LocalModelFilterCriteria) error {
	if c == nil || c.TagIDs != nil {
		return nil
	}
	ids, err := s.resolveLocalModelFilterTagIDs(ctx, c)
	if err != nil {
		return err
	}
	c.TagIDs = ids
	return nil
}

func (s *repoStoreImpl) resolveLocalModelFilterTagIDs(ctx context.Context, c *types.LocalModelFilterCriteria) (*types.LocalModelFilterTagIDs, error) {
	needed := make(map[string]struct{})
	add := func(names ...string) {
		for _, name := range names {
			if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
				needed[name] = struct{}{}
			}
		}
	}
	add("gguf", "safetensors", "pytorch")
	add(c.NativeFormats...)
	add(c.Formats...)
	add(c.UnsupportedFormatTags...)
	add(c.UnsupportedRuntimeTags...)
	for _, names := range localModelFilterRouteNames {
		add(names...)
	}
	for alias := range c.TaskAliases {
		add(alias)
	}

	names := make([]string, 0, len(needed))
	for name := range needed {
		names = append(names, name)
	}
	sort.Strings(names)

	var tags []Tag
	if len(names) > 0 {
		// Only the names the rules actually use are loaded, and both sides are
		// compared lower-case so a historical tag with mixed case still matches.
		err := s.db.Operator.Core.NewSelect().
			Model(&tags).
			Where("scope = ?", "model").
			Where("LOWER(name) IN (?)", bun.In(names)).
			Scan(ctx)
		if err != nil {
			return nil, err
		}
	}

	return localModelFilterTagIDsFromTags(tags, c), nil
}

// localModelFilterTagIDsFromTags maps the loaded tag rows onto the IDs the rules
// use. It is pure so the mapping can be tested without a database.
func localModelFilterTagIDsFromTags(tags []Tag, c *types.LocalModelFilterCriteria) *types.LocalModelFilterTagIDs {
	byCategoryName := make(map[string][]int64)
	byName := make(map[string][]int64)
	for i := range tags {
		t := &tags[i]
		name := strings.ToLower(t.Name)
		category := strings.ToLower(t.Category)
		byName[name] = append(byName[name], t.ID)
		if category == "framework" || category == "runtime_framework" || category == "task" {
			byCategoryName[category+"/"+name] = append(byCategoryName[category+"/"+name], t.ID)
		}
	}

	ids := &types.LocalModelFilterTagIDs{RouteTags: make(map[string][]int64)}
	// Any-category "gguf" tags are the list-side fallback: some upstreams expose
	// the format only as a task tag. The same fallback must not cover
	// safetensors/pytorch, because task:pytorch is not a format hint.
	ids.AnyGGUF = append(ids.AnyGGUF, byName["gguf"]...)
	for _, name := range []string{"gguf", "safetensors", "pytorch"} {
		for _, category := range []string{"framework", "runtime_framework"} {
			switch name {
			case "gguf":
				ids.GGUF = append(ids.GGUF, byCategoryName[category+"/"+name]...)
			case "safetensors":
				ids.Safetensors = append(ids.Safetensors, byCategoryName[category+"/"+name]...)
			case "pytorch":
				ids.PyTorch = append(ids.PyTorch, byCategoryName[category+"/"+name]...)
			}
		}
	}
	for _, name := range c.NativeFormats {
		for _, category := range []string{"framework", "runtime_framework"} {
			ids.Native = append(ids.Native, byCategoryName[category+"/"+strings.ToLower(name)]...)
		}
	}
	for _, name := range c.UnsupportedFormatTags {
		ids.UnsupportedFramework = append(ids.UnsupportedFramework, byCategoryName["framework/"+strings.ToLower(name)]...)
	}
	for _, name := range c.UnsupportedRuntimeTags {
		ids.UnsupportedRuntime = append(ids.UnsupportedRuntime, byCategoryName["runtime_framework/"+strings.ToLower(name)]...)
	}

	for route, names := range localModelFilterRouteNames {
		for _, name := range names {
			ids.RouteTags[route] = append(ids.RouteTags[route], byCategoryName["task/"+name]...)
		}
	}
	for alias, target := range c.TaskAliases {
		target = strings.ToLower(strings.TrimSpace(target))
		for _, route := range []string{localModelFilterRouteVideo, localModelFilterRouteImage, localModelFilterRouteASR, localModelFilterRouteTTS} {
			for _, name := range localModelFilterRouteNames[route] {
				if name == target {
					ids.RouteTags[route] = append(ids.RouteTags[route], byCategoryName["task/"+strings.ToLower(alias)]...)
				}
			}
		}
	}
	for route := range ids.RouteTags {
		ids.RouteTags[route] = uniqueInt64(ids.RouteTags[route])
	}
	ids.GGUF = uniqueInt64(ids.GGUF)
	ids.Safetensors = uniqueInt64(ids.Safetensors)
	ids.PyTorch = uniqueInt64(ids.PyTorch)
	ids.AnyGGUF = uniqueInt64(ids.AnyGGUF)
	ids.Native = uniqueInt64(ids.Native)
	ids.UnsupportedFramework = uniqueInt64(ids.UnsupportedFramework)
	ids.UnsupportedRuntime = uniqueInt64(ids.UnsupportedRuntime)
	return ids
}

func uniqueInt64(in []int64) []int64 {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(in))
	out := make([]int64, 0, len(in))
	for _, v := range in {
		if v == 0 {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

// applyLocalModelFilterFilter appends the three-state predicate. The caller must
// add f.joins. Nil criteria leaves the query untouched.
func applyLocalModelFilterFilter(q *bun.SelectQuery, alias string, c *types.LocalModelFilterCriteria) {
	if c == nil || c.TagIDs == nil {
		return
	}
	f := buildLocalModelFilterFilter(alias, c, c.TagIDs)
	for _, join := range f.joins {
		if len(join.args) > 0 {
			q.Join(join.sql, join.args)
			continue
		}
		q.Join(join.sql)
	}
	q.Where("("+f.p+") AND NOT ("+f.n+")", f.named)
}

type localModelFilterCandidateBranch struct {
	reason string
	cond   string
	named  localModelFilterNamedArgs
}

func localModelFilterCandidateBranches(c *types.LocalModelFilterCriteria, ids *types.LocalModelFilterTagIDs) []localModelFilterCandidateBranch {
	b := newLocalModelFilterSQLBuilder()
	e := buildLocalModelFilterCommon("repository", c, ids, b)
	pred := buildLocalModelFilterPredicates(c, e, b)

	newBranch := func(reason, cond string) localModelFilterCandidateBranch {
		return localModelFilterCandidateBranch{reason: reason, cond: cond, named: b.named}
	}

	memBudget := c.MaxMemoryBytes
	classLower := e.classLower
	quantEmpty := fmt.Sprintf("(jsonb_array_length(%s) = 0)", pred.quantArray)

	var out []localModelFilterCandidateBranch

	archMissing := fmt.Sprintf("(%s AND (lr_metadata.id IS NULL OR COALESCE(lr_metadata.architecture,'') = ''))", pred.archApplicable)
	imageMissing := fmt.Sprintf("(%s AND (lr_metadata.id IS NULL OR (%s = '' AND %t)))", e.isImage, classLower, !c.AllowEmptyImageClass)
	ttsMissing := fmt.Sprintf("(%s AND lr_metadata.id IS NULL AND NOT %s)", e.isTTS, e.ttsBackendName)
	out = append(out, newBranch(types.LocalModelFilterReasonMissingArchitecture, fmt.Sprintf("(%s OR %s OR %s)", archMissing, imageMissing, ttsMissing)))

	if c.ModelParamsMin == nil && c.ModelParamsMax == nil && c.ParamsCap > 0 {
		cond := fmt.Sprintf("(%s AND (lr_metadata.id IS NULL OR NOT lr_metadata.model_params_valid))", pred.archApplicable)
		out = append(out, newBranch(types.LocalModelFilterReasonMissingParams, cond))
	}

	condSize := fmt.Sprintf("(%s AND NOT EXISTS (SELECT 1 FROM repository_statistics s WHERE s.repository_id = repository.id AND s.branch = repository.default_branch AND s.total_size > 0))", pred.missingSizeApplicable)
	out = append(out, newBranch(types.LocalModelFilterReasonMissingSize, condSize))

	if memBudget > 0 {
		condMemory := fmt.Sprintf("(%s AND %s AND jsonb_array_length(%s) > 0 AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(%s) q WHERE %s > 0))", e.isGGUF, pred.hasQuantArray, pred.quantArray, pred.quantArray, localModelFilterQuantMini())
		out = append(out, newBranch(types.LocalModelFilterReasonMissingMemory, condMemory))

		condDual := fmt.Sprintf("(%s AND %s AND %s)", e.isGGUF, e.hasSafetensors, quantEmpty)
		out = append(out, newBranch(types.LocalModelFilterReasonDualFormat, condDual))

		condGGUFMissing := fmt.Sprintf("(%s AND NOT %s AND %s)", e.isGGUF, e.hasSafetensors, quantEmpty)
		out = append(out, newBranch(types.LocalModelFilterReasonGGUFMetadataMissing, condGGUFMissing))
	}
	return out
}

// ListLocalModelFilterCandidates runs the six narrow missing-data branches in
// parallel and merges them into the deterministic candidate order. The result
// reports whether the candidate set is truncated or the deadline hit before any
// branch completed.
func (s *repoStoreImpl) ListLocalModelFilterCandidates(ctx context.Context, repoType types.RepositoryType, scope *RepositoryAccessScope, filter *types.RepoFilter, excludePaths []string) (*types.LocalModelFilterCandidateResult, error) {
	if filter.LocalModelFilter == nil {
		return &types.LocalModelFilterCandidateResult{}, nil
	}
	if err := s.ensureLocalModelFilterTagIDs(ctx, filter.LocalModelFilter); err != nil {
		return nil, err
	}
	shared := buildLocalModelFilterFilter("repository", filter.LocalModelFilter, filter.LocalModelFilter.TagIDs)
	branches := localModelFilterCandidateBranches(filter.LocalModelFilter, filter.LocalModelFilter.TagIDs)

	type branchResult struct {
		reason string
		repos  []*Repository
		err    error
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make(chan branchResult, len(branches))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, br := range branches {
		wg.Add(1)
		go func(br localModelFilterCandidateBranch) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-runCtx.Done():
				results <- branchResult{reason: br.reason, err: runCtx.Err()}
				return
			}
			branchRepos, branchErr := s.queryLocalModelFilterBranch(runCtx, repoType, scope, filter, excludePaths, shared, br)
			results <- branchResult{reason: br.reason, repos: branchRepos, err: branchErr}
		}(br)
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	merged := make(map[int64]*Repository)
	reasons := make(map[int64]string)
	truncated := false
	completed := 0
	var firstErr error
	for res := range results {
		if res.err != nil {
			if firstErr == nil && ctx.Err() == nil && !errors.Is(res.err, context.Canceled) {
				firstErr = res.err
				cancel()
			}
			continue
		}
		completed++
		if len(res.repos) >= types.LocalModelFilterCandidateBranchLimit {
			truncated = true
		}
		for _, repo := range res.repos {
			if _, ok := merged[repo.ID]; !ok {
				merged[repo.ID] = repo
				reasons[repo.ID] = res.reason
			} else if reasonPriority(res.reason) < reasonPriority(reasons[repo.ID]) {
				reasons[repo.ID] = res.reason
			}
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	if completed < len(branches) {
		if completed == 0 {
			return &types.LocalModelFilterCandidateResult{TimedOut: true}, nil
		}
		truncated = true
	}

	out := make([]types.LocalModelFilterCandidateRepo, 0, len(merged))
	for id, repo := range merged {
		out = append(out, types.LocalModelFilterCandidateRepo{
			ID:            repo.ID,
			Path:          repo.Path,
			Name:          repo.Name,
			Nickname:      repo.Nickname,
			Description:   repo.Description,
			DefaultBranch: repo.DefaultBranch,
			Source:        repo.Source,
			Private:       repo.Private,
			License:       repo.License,
			Downloads:     repo.DownloadCount,
			Likes:         repo.Likes,
			UpdatedAt:     repo.UpdatedAt,
			CreatedAt:     repo.CreatedAt,
			Reason:        reasons[id],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := reasonPriority(out[i].Reason), reasonPriority(out[j].Reason)
		if ri != rj {
			return ri < rj
		}
		if out[i].Downloads != out[j].Downloads {
			return out[i].Downloads > out[j].Downloads
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > types.LocalModelFilterCandidateLimit {
		out = out[:types.LocalModelFilterCandidateLimit]
		truncated = true
	}
	return &types.LocalModelFilterCandidateResult{Candidates: out, Truncated: truncated}, nil
}

func (s *repoStoreImpl) queryLocalModelFilterBranch(ctx context.Context, repoType types.RepositoryType, scope *RepositoryAccessScope, filter *types.RepoFilter, excludePaths []string, shared *localModelFilterFilter, br localModelFilterCandidateBranch) ([]*Repository, error) {
	var repos []*Repository
	q := s.db.Operator.Core.NewSelect().
		Column("repository.*").
		Model(&repos).
		// EXISTS instead of INNER JOIN models: the join forced a full scan plus
		// sort, while EXISTS lets the planner walk the download-count index and
		// stop after the branch limit.
		Where("EXISTS (SELECT 1 FROM models WHERE models.repository_id = repository.id)").
		Where("repository.repository_type = ?", repoType).
		Where("repository.deleted_at IS NULL")
	if scope != nil {
		applyRepositoryAccessFilter(q, "repository", *scope)
	} else {
		q.Where("repository.private = ?", false)
	}
	applyExplicitModelParamsFilter(q, repoType, "repository", filter)
	applyLocalModelFilterTags(q, "repository", filter)
	applyLocalModelFilterSearch(q, filter, s.DbDriver == "pg", s.SearchConfiguration)
	if filter.Sort == "trending" && strings.TrimSpace(filter.Search) == "" {
		q.Where("EXISTS (SELECT 1 FROM recom_repo_scores rrs WHERE rrs.repository_id = repository.id AND rrs.weight_name = ?)", RecomWeightTotal)
	}
	for _, join := range shared.joins {
		if len(join.args) > 0 {
			q.Join(join.sql, join.args)
			continue
		}
		q.Join(join.sql)
	}
	q.Where("NOT ("+shared.p+") AND NOT ("+shared.n+")", shared.named)
	q.Where(br.cond, br.named)
	if len(excludePaths) > 0 {
		q.Where("repository.path NOT IN (?)", bun.In(excludePaths))
	}
	q.OrderExpr("repository.download_count DESC, repository.id DESC").Limit(types.LocalModelFilterCandidateBranchLimit)

	if err := q.Scan(ctx); err != nil {
		return nil, err
	}
	return repos, nil
}

type localModelFilterTagCondition struct {
	cond string
	args []any
}

func localModelFilterTagConditions(alias string, filter *types.RepoFilter) []localModelFilterTagCondition {
	conditions := make([]localModelFilterTagCondition, 0, len(filter.Tags))
	for _, tag := range filter.Tags {
		cond := fmt.Sprintf("EXISTS (SELECT 1 FROM repository_tags lrt JOIN tags lt ON lt.id = lrt.tag_id WHERE lrt.repository_id = %s.id", alias)
		var args []any
		if tag.Category != "" {
			cond += " AND lt.category = ?"
			args = append(args, tag.Category)
		}
		if tag.Name != "" {
			cond += " AND lt.name = ?"
			args = append(args, tag.Name)
		}
		if tag.Group != "" {
			cond += " AND lt.group = ?"
			args = append(args, tag.Group)
		}
		cond += ")"
		conditions = append(conditions, localModelFilterTagCondition{cond: cond, args: args})
	}
	return conditions
}

func applyLocalModelFilterTags(q *bun.SelectQuery, alias string, filter *types.RepoFilter) {
	for _, condition := range localModelFilterTagConditions(alias, filter) {
		q.Where(condition.cond, condition.args...)
	}
}

func applyLocalModelFilterSearch(q *bun.SelectQuery, filter *types.RepoFilter, useVector bool, searchConfiguration string) {
	search := strings.TrimSpace(strings.ToLower(filter.Search))
	if search == "" {
		return
	}
	if useVector {
		applyVectorSearchPredicate(q, search, searchConfiguration)
		return
	}
	applyLikeSearchPredicate(q, search)
}

func reasonPriority(reason string) int {
	switch reason {
	case types.LocalModelFilterReasonMissingArchitecture:
		return 0
	case types.LocalModelFilterReasonMissingParams:
		return 1
	case types.LocalModelFilterReasonMissingSize:
		return 2
	case types.LocalModelFilterReasonMissingMemory:
		return 3
	case types.LocalModelFilterReasonDualFormat:
		return 4
	case types.LocalModelFilterReasonGGUFMetadataMissing:
		return 5
	default:
		return 6
	}
}
