package workflows

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	dvCom "opencsg.com/csghub-server/dataviewer/common"
)

const (
	maxCardPathSegmentLength    = 255
	cacheSplitExportSuffix      = "_export"
	maxSplitPathSegmentLength   = maxCardPathSegmentLength - len(cacheSplitExportSuffix)
	maxCacheFileExtensionLength = 16
	cacheStoragePrefix          = "_x_"
	cacheDirPermission          = 0o750
	cacheFilePermission         = 0o600
)

// validatePathSegmentCore holds the rules shared by every value that becomes a
// single filesystem path segment. Callers add the checks specific to their
// source.
func validatePathSegmentCore(field, value string) error {
	switch {
	case value == "":
		return fmt.Errorf("%s must not be empty", field)
	case len(value) > maxCardPathSegmentLength:
		return fmt.Errorf("%s must not exceed %d bytes", field, maxCardPathSegmentLength)
	case strings.IndexByte(value, 0) >= 0:
		return fmt.Errorf("%s must not contain NUL bytes", field)
	case value == "." || value == "..":
		return fmt.Errorf("%s %q must be a single path segment", field, value)
	case strings.ContainsAny(value, `/\`):
		return fmt.Errorf("%s %q must not contain path separators", field, value)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s %q must not contain control characters", field, value)
		}
	}
	return nil
}

// validateCardPathSegment rejects any dataset card value that could escape the
// intended cache directory when used as a path segment.
func validateCardPathSegment(field, value string) error {
	if filepath.IsAbs(value) || filepath.VolumeName(value) != "" {
		return fmt.Errorf("%s %q must not be an absolute path", field, value)
	}
	return validatePathSegmentCore(field, value)
}

// cacheStorageSegment maps a logical card name to a cache directory name. DuckDB
// expands glob metacharacters in local paths, so any name containing them is
// replaced by a fixed-length hash. Names that already start with the reserved
// prefix are hashed too, so a logical name can never collide with an encoded
// name. Safe names keep their original value to preserve existing cache paths.
// Workflows that downloaded data under an older worker using a reserved prefix
// or glob metacharacters cannot resume from the old directory and should be
// drained before upgrading.
func cacheStorageSegment(name string) string {
	if !strings.HasPrefix(name, cacheStoragePrefix) && !strings.ContainsAny(name, "*?[]{}") {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	return cacheStoragePrefix + hex.EncodeToString(sum[:])
}

// validateSplitPathSegment validates a split name and reserves room for the
// export directory suffix.
func validateSplitPathSegment(value string) error {
	if err := validateCardPathSegment("split", value); err != nil {
		return err
	}
	if storage := cacheStorageSegment(value); len(storage) > maxSplitPathSegmentLength {
		return fmt.Errorf("split must not exceed %d bytes so its export directory fits within %d bytes", maxSplitPathSegmentLength, maxCardPathSegmentLength)
	}
	return nil
}

// validateSplitPathLayout rejects duplicate split names, cache storage
// collisions, and export directories that overlap with another split's download
// directory.
func validateSplitPathLayout(splitNames []string) error {
	storageNames := make(map[string]string, len(splitNames))
	for _, splitName := range splitNames {
		storage := cacheStorageSegment(splitName)
		if existing, ok := storageNames[storage]; ok {
			if existing == splitName {
				return fmt.Errorf("split %q is duplicated", splitName)
			}
			return fmt.Errorf("split %q conflicts with split %q", splitName, existing)
		}
		storageNames[storage] = splitName
	}
	for _, splitName := range splitNames {
		storage := cacheStorageSegment(splitName)
		if existing, ok := storageNames[storage+cacheSplitExportSuffix]; ok {
			return fmt.Errorf("split %q export directory conflicts with split %q", splitName, existing)
		}
	}
	return nil
}

// validateCacheFileName verifies a generated local file name before it is
// joined to a split directory. It must stay a single literal path segment.
func validateCacheFileName(name string) error {
	const field = "local file name"
	if err := validatePathSegmentCore(field, name); err != nil {
		return err
	}
	if strings.ContainsAny(name, "*?[]{}") {
		return fmt.Errorf("%s %q must not contain glob metacharacters", field, name)
	}
	return nil
}

// cacheFileExtension returns the original extension when it is safe to use in a
// local file name. Extensions carrying glob metacharacters are dropped; DuckDB
// detects CSV and JSON content from the file body, so the extension is not
// security relevant.
func cacheFileExtension(ext string) string {
	if len(ext) <= 1 || len(ext) > maxCacheFileExtensionLength {
		return ""
	}
	body := ext[1:]
	if strings.ContainsAny(body, `/\*?[]{}`) || strings.IndexByte(body, 0) >= 0 {
		return ""
	}
	for _, r := range body {
		if unicode.IsControl(r) {
			return ""
		}
	}
	return ext
}

// ensurePathWithinRoot verifies that target is root itself or a descendant of
// root after path cleaning.
func ensurePathWithinRoot(root, target string) error {
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(target)
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil {
		return fmt.Errorf("resolve path %q relative to root %q: %w", cleanTarget, cleanRoot, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("path %q escapes root %q", cleanTarget, cleanRoot)
	}
	return nil
}

// ensureNoSymlinkEscape rejects symlinks in existing components between root
// and target so filesystem operations cannot be redirected outside root.
func ensureNoSymlinkEscape(root, target string) error {
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(target)
	if err := ensurePathWithinRoot(cleanRoot, cleanTarget); err != nil {
		return err
	}
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil {
		return fmt.Errorf("resolve path %q relative to root %q: %w", cleanTarget, cleanRoot, err)
	}

	info, err := os.Lstat(cleanRoot)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("path root %q must not be a symbolic link", cleanRoot)
		}
	case os.IsNotExist(err):
		// The root will be created by the caller; there is nothing to inspect.
	default:
		return fmt.Errorf("inspect path %q: %w", cleanRoot, err)
	}

	current := cleanRoot
	for _, segment := range strings.Split(rel, string(filepath.Separator)) {
		if segment == "" || segment == "." {
			continue
		}
		current = filepath.Join(current, segment)
		info, err := os.Lstat(current)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return fmt.Errorf("inspect path %q: %w", current, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("path %q must not contain symbolic links", current)
		}
	}
	return nil
}

// joinPathWithinRoot joins root and segments, then confirms the cleaned result
// cannot escape root or pass through a symlink.
func joinPathWithinRoot(root string, segments ...string) (string, error) {
	if root == "" {
		return "", fmt.Errorf("path root must not be empty")
	}
	target := filepath.Join(append([]string{filepath.Clean(root)}, segments...)...)
	if err := ensurePathWithinRoot(root, target); err != nil {
		return "", err
	}
	if err := ensureNoSymlinkEscape(root, target); err != nil {
		return "", err
	}
	return target, nil
}

// validateCachePathLiteral rejects glob metacharacters in a path that will be
// handed to DuckDB. DuckDB expands these characters even in a single-element
// file list, so a literal local path must not contain them.
func validateCachePathLiteral(field, path string) error {
	if strings.ContainsAny(path, "*?[]{}") {
		return fmt.Errorf("%s %q must not contain glob metacharacters", field, path)
	}
	return nil
}

// resolvePathIdentity resolves symlinks in the longest existing prefix of path
// and makes it absolute. It is used to compare historical and current layouts
// that may differ only by a symbolic link or a relative prefix.
func resolvePathIdentity(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve path %q: %w", path, err)
	}

	remaining := []string{}
	current := abs
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			return filepath.Join(append([]string{resolved}, remaining...)...), nil
		}
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("resolve path %q: %w", current, err)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return abs, nil
		}
		remaining = append([]string{filepath.Base(current)}, remaining...)
		current = parent
	}
}

// sameResolvedPath reports whether two paths refer to the same location after
// resolving symbolic links in their existing prefixes.
func sameResolvedPath(a, b string) (bool, error) {
	resolvedA, err := resolvePathIdentity(a)
	if err != nil {
		return false, err
	}
	resolvedB, err := resolvePathIdentity(b)
	if err != nil {
		return false, err
	}
	return resolvedA == resolvedB, nil
}

// resolveCacheRoot resolves symlinks in the configured cache root so all
// workflow paths use one real directory. The configured root may not exist yet,
// so the nearest existing ancestor is resolved and the remaining components are
// appended unchanged. Glob metacharacters are rejected because DuckDB expands
// them when the resulting path is passed as a local file location.
func resolveCacheRoot(cacheDir string) (string, error) {
	if cacheDir == "" {
		return "", fmt.Errorf("cache dir must not be empty")
	}
	resolved, err := resolvePathIdentity(cacheDir)
	if err != nil {
		return "", fmt.Errorf("resolve cache dir %q: %w", cacheDir, err)
	}
	if err := validateCachePathLiteral("cache root", resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

// cacheSplitPath builds the local cache path for one subset/split pair.
func cacheSplitPath(root, configName, splitName string) (string, error) {
	if err := validateCardPathSegment("config_name", configName); err != nil {
		return "", err
	}
	if err := validateSplitPathSegment(splitName); err != nil {
		return "", err
	}
	return joinPathWithinRoot(root, cacheStorageSegment(configName), cacheStorageSegment(splitName))
}

// cacheSplitPaths builds both the download and export paths for one
// subset/split pair.
func cacheSplitPaths(root, configName, splitName string) (splitPath, exportPath string, err error) {
	splitPath, err = cacheSplitPath(root, configName, splitName)
	if err != nil {
		return "", "", err
	}
	exportPath, err = joinPathWithinRoot(root, cacheStorageSegment(configName), cacheStorageSegment(splitName)+cacheSplitExportSuffix)
	if err != nil {
		return "", "", err
	}
	return splitPath, exportPath, nil
}

// legacyCacheSplitPaths rebuilds the layout used by activity results recorded
// before the cache root was resolved and card names were mapped to storage
// names. It is only used to recognize those historical paths, never to perform
// filesystem operations.
func legacyCacheSplitPaths(legacyRoot, configName, splitName string) (splitPath, exportPath string, err error) {
	if legacyRoot == "" {
		return "", "", fmt.Errorf("legacy cache root must not be empty")
	}
	if err := validateCardPathSegment("config_name", configName); err != nil {
		return "", "", err
	}
	if err := validateSplitPathSegment(splitName); err != nil {
		return "", "", err
	}
	splitPath = filepath.Join(legacyRoot, configName, splitName)
	exportPath = filepath.Join(legacyRoot, configName, splitName+cacheSplitExportSuffix)
	if err := ensurePathWithinRoot(legacyRoot, splitPath); err != nil {
		return "", "", err
	}
	if err := ensurePathWithinRoot(legacyRoot, exportPath); err != nil {
		return "", "", err
	}
	return splitPath, exportPath, nil
}

// validateCardConfigPathSegments validates the README configs that the workflow
// actually consumes.
func validateCardConfigPathSegments(card *dvCom.CardData) error {
	if card == nil {
		return nil
	}
	seenConfigs := make(map[string]struct{}, len(card.Configs))
	for configIndex, config := range card.Configs {
		if err := validateCardPathSegment("config_name", config.ConfigName); err != nil {
			return fmt.Errorf("configs[%d]: %w", configIndex, err)
		}
		if _, exists := seenConfigs[config.ConfigName]; exists {
			return fmt.Errorf("configs[%d]: config_name %q is duplicated", configIndex, config.ConfigName)
		}
		seenConfigs[config.ConfigName] = struct{}{}
		splitNames := make([]string, 0, len(config.DataFiles))
		for fileIndex, dataFile := range config.DataFiles {
			if err := validateSplitPathSegment(dataFile.Split); err != nil {
				return fmt.Errorf("configs[%d].data_files[%d]: %w", configIndex, fileIndex, err)
			}
			splitNames = append(splitNames, dataFile.Split)
		}
		if err := validateSplitPathLayout(splitNames); err != nil {
			return fmt.Errorf("configs[%d]: %w", configIndex, err)
		}
	}
	return nil
}

// validateCardPathSegments validates every card field that later becomes a
// local path segment.
func validateCardPathSegments(card *dvCom.CardData) error {
	if err := validateCardConfigPathSegments(card); err != nil {
		return err
	}
	if card == nil {
		return nil
	}
	seenConfigs := make(map[string]struct{}, len(card.DatasetInfos))
	for configIndex, info := range card.DatasetInfos {
		if err := validateCardPathSegment("config_name", info.ConfigName); err != nil {
			return fmt.Errorf("dataset_info[%d]: %w", configIndex, err)
		}
		if _, exists := seenConfigs[info.ConfigName]; exists {
			return fmt.Errorf("dataset_info[%d]: config_name %q is duplicated", configIndex, info.ConfigName)
		}
		seenConfigs[info.ConfigName] = struct{}{}
		splitNames := make([]string, 0, len(info.Splits))
		for splitIndex, split := range info.Splits {
			if err := validateSplitPathSegment(split.Name); err != nil {
				return fmt.Errorf("dataset_info[%d].splits[%d]: %w", configIndex, splitIndex, err)
			}
			splitNames = append(splitNames, split.Name)
		}
		if err := validateSplitPathLayout(splitNames); err != nil {
			return fmt.Errorf("dataset_info[%d]: %w", configIndex, err)
		}
	}
	return nil
}

// validateDownloadCardPathSegments validates every downloaded card field that
// later becomes a local path segment.
func validateDownloadCardPathSegments(card *dvCom.DownloadCard) error {
	if card == nil {
		return nil
	}
	seenConfigs := make(map[string]struct{}, len(card.Subsets))
	for subsetIndex, subset := range card.Subsets {
		if err := validateCardPathSegment("config_name", subset.ConfigName); err != nil {
			return fmt.Errorf("subsets[%d]: %w", subsetIndex, err)
		}
		if _, exists := seenConfigs[subset.ConfigName]; exists {
			return fmt.Errorf("subsets[%d]: config_name %q is duplicated", subsetIndex, subset.ConfigName)
		}
		seenConfigs[subset.ConfigName] = struct{}{}
		splitNames := make([]string, 0, len(subset.Splits))
		for splitIndex, split := range subset.Splits {
			if err := validateSplitPathSegment(split.Name); err != nil {
				return fmt.Errorf("subsets[%d].splits[%d]: %w", subsetIndex, splitIndex, err)
			}
			splitNames = append(splitNames, split.Name)
		}
		if err := validateSplitPathLayout(splitNames); err != nil {
			return fmt.Errorf("subsets[%d]: %w", subsetIndex, err)
		}
	}
	return nil
}

// workflowCacheRoots bundles the current and pre-resolution workflow cache
// roots so callers cannot swap the same-typed roots by mistake.
type workflowCacheRoots struct {
	current string
	legacy  string
}

// downloadSplitPaths returns the validated local cache paths for a downloaded
// split. It accepts activity results produced with the current resolved root as
// well as results recorded before cache root resolution, as long as the
// historical layout resolves to the same location. Filesystem operations always
// use the current layout.
func downloadSplitPaths(roots workflowCacheRoots, configName string, split dvCom.DownloadSplit) (splitPath, exportPath string, err error) {
	splitPath, exportPath, err = cacheSplitPaths(roots.current, configName, split.Name)
	if err != nil {
		return "", "", err
	}
	legacySplitPath, _, err := legacyCacheSplitPaths(roots.legacy, configName, split.Name)
	if err != nil {
		return "", "", err
	}

	usesLegacyLayout := false
	for _, file := range split.Files {
		if err := validateCacheFileName(file.LocalFileName); err != nil {
			return "", "", fmt.Errorf("split %q file %q: %w", split.Name, file.RepoFile, err)
		}
		switch {
		case filepath.Clean(file.LocalRepoPath) == filepath.Clean(roots.current):
		case filepath.Clean(file.LocalRepoPath) == filepath.Clean(roots.legacy):
			usesLegacyLayout = true
		default:
			return "", "", fmt.Errorf("split %q file %q local repo path %q does not match workflow cache root %q",
				split.Name, file.RepoFile, file.LocalRepoPath, roots.current)
		}
		if _, err := joinPathWithinRoot(splitPath, file.LocalFileName); err != nil {
			return "", "", fmt.Errorf("invalid local file path for split %q: %w", split.Name, err)
		}
	}
	if split.LocalPath != "" {
		switch {
		case filepath.Clean(split.LocalPath) == filepath.Clean(splitPath):
		case filepath.Clean(split.LocalPath) == filepath.Clean(legacySplitPath):
			usesLegacyLayout = true
		default:
			return "", "", fmt.Errorf("split %q local path %q does not match workflow cache root %q", split.Name, split.LocalPath, roots.current)
		}
	}
	if usesLegacyLayout {
		same, err := sameResolvedPath(legacySplitPath, splitPath)
		if err != nil {
			return "", "", fmt.Errorf("compare legacy and current cache paths for split %q: %w", split.Name, err)
		}
		if !same {
			return "", "", fmt.Errorf("legacy cache path %q for split %q does not resolve to current cache path %q",
				legacySplitPath, split.Name, splitPath)
		}
	}
	return splitPath, exportPath, nil
}
