package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const localModelFilterMaxBodyBytes = 1 << 20

var localModelFilterTaskVocabulary = []string{
	types.LocalModelFilterSupportedTaskText,
	types.LocalModelFilterSupportedTaskImage,
	types.LocalModelFilterSupportedTaskImageToImage,
	types.LocalModelFilterSupportedTaskASR,
	types.LocalModelFilterSupportedTaskTTS,
	types.LocalModelFilterSupportedTaskImageToVideo,
	types.LocalModelFilterSupportedTaskTextToVideo,
	types.LocalModelFilterSupportedTaskVideoText,
}

// ListLocalModelFilter godoc
// @Security     ApiKey
// @Summary      List models that can run locally on the caller hardware
// @Description  Returns confirmed-runnable models plus candidates that the client must check locally.
// @Tags         Model
// @Accept       json
// @Produce      json
// @Param        request body types.LocalModelFilterRequest true "local model filter request"
// @Success      200  {object}  types.LocalModelFilterResponse "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      404  {object}  types.APIBadRequest "Endpoint disabled or unsupported database"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /models/local_filter [post]
func (h *ModelHandler) ListLocalModelFilter(ctx *gin.Context) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, localModelFilterMaxBodyBytes)
	var req types.LocalModelFilterRequest
	if err := ctx.ShouldBindJSON(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, errorx.Ctx().Set("param", "body")))
		return
	}
	if err := normalizeLocalModelFilterRequest(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad local model filter request", "error", err)
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, errorx.Ctx().Set("param", "local_filter")))
		return
	}
	resp, err := h.model.ListLocalModelFilter(ctx.Request.Context(), &req, httpbase.GetCurrentUser(ctx))
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Failed to list local model filter models", "error", err)
		httpbase.ServerError(ctx, err)
		return
	}
	httpbase.OK(ctx, resp)
}

func normalizeLocalModelFilterRequest(req *types.LocalModelFilterRequest) error {
	if req.Page < 0 {
		return errors.New("page must not be negative")
	}
	if req.Page == 0 {
		req.Page = 1
	}
	if req.Per < 0 {
		return errors.New("per must not be negative")
	}
	if req.Per == 0 {
		req.Per = types.LocalModelFilterDefaultPer
	}
	if req.Per > types.LocalModelFilterMaxPer {
		return fmt.Errorf("per must be <= %d", types.LocalModelFilterMaxPer)
	}
	if (req.Page - 1) > math.MaxInt/req.Per {
		return errors.New("page is too large")
	}

	caps := &req.Capabilities
	if len(caps.Formats) == 0 {
		return errors.New("capabilities.formats is required")
	}
	if err := rejectEmptyEntries(caps.Formats, "capabilities.formats"); err != nil {
		return err
	}
	formats, err := normalizeTagList(caps.Formats, "formats", types.LocalModelFilterMaxVocabulary)
	if err != nil {
		return err
	}
	if slices.Contains(formats, "unknown") {
		return errors.New("capabilities.formats must not contain unknown")
	}
	caps.Formats = formats

	if err := rejectEmptyEntries(caps.NativeFormats, "capabilities.native_formats"); err != nil {
		return err
	}
	nativeFormats, err := normalizeTagList(caps.NativeFormats, "native_formats", types.LocalModelFilterMaxVocabulary)
	if err != nil {
		return err
	}
	for _, native := range nativeFormats {
		if !slices.Contains(formats, native) {
			return fmt.Errorf("native_formats %q must be included in formats", native)
		}
	}
	caps.NativeFormats = nativeFormats

	if err := normalizeTasks(caps); err != nil {
		return err
	}

	caps.Convert.Enabled = defaultBool(caps.Convert.Enabled, true)
	if caps.Convert.DiskMultiplier == 0 {
		caps.Convert.DiskMultiplier = types.LocalModelFilterDefaultDiskMultiplier
	}
	if caps.Convert.DiskMultiplier < 1 || caps.Convert.DiskMultiplier > types.LocalModelFilterMaxDiskMultiplier {
		return fmt.Errorf("capabilities.convert.disk_multiplier must be between 1 and %d", types.LocalModelFilterMaxDiskMultiplier)
	}
	architectures, err := normalizeList(caps.Convert.Architectures, "capabilities.convert.architectures", types.LocalModelFilterMaxArchitectures)
	if err != nil {
		return err
	}
	if *caps.Convert.Enabled && len(architectures) == 0 {
		return errors.New("capabilities.convert.architectures is required when convert is enabled")
	}
	caps.Convert.Architectures = architectures

	if err := normalizeAliases(caps); err != nil {
		return err
	}

	lowerLists := map[string]*[]string{
		"image_pipeline_substrings":          &caps.ImagePipelineSubstrings,
		"image_class_fallback_substrings":    &caps.ImageClassFallbackSubstrings,
		"image_unsupported_class_substrings": &caps.ImageUnsupportedClassSubstrings,
		"quant_substrings":                   &caps.QuantSubstrings,
		"quant_tokens":                       &caps.QuantTokens,
		"gguf_non_text_keywords":             &caps.GGUFNonTextKeywords,
		"tts_name_tokens":                    &caps.TTSNameTokens,
		"tts_backend_name_substrings":        &caps.TTSBackendNameSubstrings,
		"unsupported_format_tags":            &caps.UnsupportedFormatTags,
		"unsupported_runtime_tags":           &caps.UnsupportedRuntimeTags,
	}
	for name, list := range lowerLists {
		normalized, err := normalizeTagList(*list, "capabilities."+name, types.LocalModelFilterMaxVocabulary)
		if err != nil {
			return err
		}
		*list = normalized
	}

	caseSensitiveLists := map[string]*[]string{
		"asr_name_families":            &caps.ASRNameFamilies,
		"asr_arch_substrings":          &caps.ASRArchSubstrings,
		"tts_name_families":            &caps.TTSNameFamilies,
		"tts_task_arch_substrings":     &caps.TTSTaskArchSubstrings,
		"tts_backend_arch_substrings":  &caps.TTSBackendArchSubstrings,
		"diffusion_gguf_architectures": &caps.DiffusionGGUFArchitectures,
	}
	for name, list := range caseSensitiveLists {
		normalized, err := normalizeList(*list, "capabilities."+name, types.LocalModelFilterMaxVocabulary)
		if err != nil {
			return err
		}
		*list = normalized
	}

	caps.AllowEmptyImageClass = defaultBool(caps.AllowEmptyImageClass, true)

	if len(req.Hardware.GPUs) > types.LocalModelFilterMaxGPUs {
		return fmt.Errorf("hardware.gpus must not exceed %d entries", types.LocalModelFilterMaxGPUs)
	}
	if req.Hardware.FreeDiskBytes < 0 || req.Hardware.RAMBytes < 0 {
		return errors.New("hardware budgets must not be negative")
	}
	if req.Hardware.FreeDiskBytes > types.LocalModelFilterMaxDiskBytes {
		return errors.New("hardware.free_disk_bytes exceeds the supported limit")
	}
	if req.Hardware.RAMBytes > types.LocalModelFilterMaxMemoryBytes {
		return errors.New("hardware.ram_bytes exceeds the supported limit")
	}
	for _, gpu := range req.Hardware.GPUs {
		if gpu.VRAMBytes < 0 {
			return errors.New("hardware.gpus[].vram_bytes must not be negative")
		}
		if gpu.VRAMBytes > types.LocalModelFilterMaxMemoryBytes {
			return errors.New("hardware.gpus[].vram_bytes exceeds the supported limit")
		}
	}

	if len(req.Filters.Tags) > types.LocalModelFilterMaxTags {
		return fmt.Errorf("filters.tags must not exceed %d entries", types.LocalModelFilterMaxTags)
	}
	for i := range req.Filters.Tags {
		tag := &req.Filters.Tags[i]
		tag.Category = strings.ToLower(strings.TrimSpace(tag.Category))
		tag.Name = strings.ToLower(strings.TrimSpace(tag.Name))
		tag.Group = strings.TrimSpace(tag.Group)
		if tag.Category != "framework" && tag.Category != "task" {
			return fmt.Errorf("filters.tags category %q must be framework or task", tag.Category)
		}
		if tag.Name == "" {
			return errors.New("filters.tags name must not be empty")
		}
		if len(tag.Name) > types.LocalModelFilterMaxVocabularyItemLength {
			return fmt.Errorf("filters.tags name must not exceed %d characters", types.LocalModelFilterMaxVocabularyItemLength)
		}
	}
	req.Filters.Search = strings.TrimSpace(req.Filters.Search)
	if req.Filters.Sort == "" {
		req.Filters.Sort = types.LocalModelFilterDefaultSort
	}
	if !slices.Contains(types.Sorts, req.Filters.Sort) {
		return fmt.Errorf("filters.sort must be one of %v", types.Sorts)
	}
	if req.Filters.ModelParamsMin != nil && req.Filters.ModelParamsMax != nil &&
		*req.Filters.ModelParamsMin > *req.Filters.ModelParamsMax {
		return errors.New("filters.model_params_min must not exceed filters.model_params_max")
	}

	if len(req.ExcludePaths) > types.LocalModelFilterMaxExcludePaths {
		return fmt.Errorf("exclude_paths must not exceed %d entries", types.LocalModelFilterMaxExcludePaths)
	}
	// Normalize the cursor the same way the Lite client does: the store matches
	// paths exactly, so a stray space or trailing slash would silently stop
	// excluding a candidate and repeat it on the next page.
	excludePaths := make([]string, 0, len(req.ExcludePaths))
	seenExcludePaths := make(map[string]struct{}, len(req.ExcludePaths))
	for _, path := range req.ExcludePaths {
		path = strings.Trim(strings.TrimSpace(path), "/")
		if path == "" {
			continue
		}
		if len(path) > types.LocalModelFilterMaxExcludePathLength {
			return fmt.Errorf("exclude_paths entries must not exceed %d characters", types.LocalModelFilterMaxExcludePathLength)
		}
		if _, ok := seenExcludePaths[path]; ok {
			continue
		}
		seenExcludePaths[path] = struct{}{}
		excludePaths = append(excludePaths, path)
	}
	req.ExcludePaths = excludePaths

	if len(req.Boost.Orgs) > types.LocalModelFilterMaxBoostOrgs {
		return fmt.Errorf("boost.orgs must not exceed %d entries", types.LocalModelFilterMaxBoostOrgs)
	}
	orgs, err := normalizeList(req.Boost.Orgs, "boost.orgs", types.LocalModelFilterMaxBoostOrgs)
	if err != nil {
		return err
	}
	req.Boost.Orgs = orgs
	return nil
}

func normalizeTasks(caps *types.LocalModelFilterCapabilities) error {
	tasks, err := normalizeTagList(caps.Tasks, "capabilities.tasks", types.LocalModelFilterMaxVocabulary)
	if err != nil {
		return err
	}
	caps.Tasks = tasks
	return nil
}

func normalizeAliases(caps *types.LocalModelFilterCapabilities) error {
	if len(caps.TaskAliases) > types.LocalModelFilterMaxTaskAliases {
		return fmt.Errorf("capabilities.task_aliases must not exceed %d entries", types.LocalModelFilterMaxTaskAliases)
	}
	aliases := make(map[string]string, len(caps.TaskAliases))
	for alias, target := range caps.TaskAliases {
		key := strings.ToLower(strings.TrimSpace(alias))
		value := strings.ToLower(strings.TrimSpace(target))
		if key == "" || value == "" {
			return errors.New("capabilities.task_aliases keys and values must not be empty")
		}
		if len(key) > types.LocalModelFilterMaxVocabularyItemLength || len(value) > types.LocalModelFilterMaxVocabularyItemLength {
			return errors.New("capabilities.task_aliases entries are too long")
		}
		if !slices.Contains(localModelFilterTaskVocabulary, value) {
			return fmt.Errorf("capabilities.task_aliases target %q is not a supported task", value)
		}
		aliases[key] = value
	}
	caps.TaskAliases = aliases
	return nil
}

// rejectEmptyEntries keeps required tag vocabularies from silently collapsing
// to an empty list: normalizeList drops empty items, and an empty formats list
// would exclude every model instead of returning 400.
func rejectEmptyEntries(values []string, name string) error {
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s must not contain empty entries", name)
		}
	}
	return nil
}

func normalizeTagList(values []string, name string, limit int) ([]string, error) {
	normalized, err := normalizeList(values, name, limit)
	if err != nil {
		return nil, err
	}
	for i := range normalized {
		normalized[i] = strings.ToLower(normalized[i])
	}
	slices.Sort(normalized)
	return slices.Compact(normalized), nil
}

func normalizeList(values []string, name string, limit int) ([]string, error) {
	if len(values) > limit {
		return nil, fmt.Errorf("%s must not exceed %d entries", name, limit)
	}
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if len(value) > types.LocalModelFilterMaxVocabularyItemLength {
			return nil, fmt.Errorf("%s entries must not exceed %d characters", name, types.LocalModelFilterMaxVocabularyItemLength)
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	slices.Sort(out)
	return out, nil
}

func defaultBool(value *bool, fallback bool) *bool {
	if value == nil {
		return &fallback
	}
	return value
}
