package workflows

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	dvCom "opencsg.com/csghub-server/dataviewer/common"
)

func TestValidateCardPathSegment(t *testing.T) {
	valid := []string{
		"default",
		"train",
		"test-00000",
		"v1.0",
		"_split",
		".hidden",
		"数据集",
		"train split",
		"config:1",
		"e\u0301",
	}
	for _, value := range valid {
		t.Run("valid_"+value, func(t *testing.T) {
			require.NoError(t, validateCardPathSegment("config_name", value))
		})
	}

	invalid := []struct {
		name    string
		value   string
		message string
	}{
		{name: "empty", value: "", message: "must not be empty"},
		{name: "dot", value: ".", message: "single path segment"},
		{name: "dot_dot", value: "..", message: "single path segment"},
		{name: "nul", value: "bad\x00name", message: "NUL"},
		{name: "forward_slash", value: "foo/bar", message: "path separators"},
		{name: "backslash", value: `foo\bar`, message: "path separators"},
		{name: "parent_traversal", value: "../../etc", message: "path separators"},
		{name: "absolute", value: "/tmp/evil", message: "absolute path"},
		{name: "windows_absolute", value: `C:\evil`, message: "path separators"},
		{name: "overlong", value: strings.Repeat("a", maxCardPathSegmentLength+1), message: "must not exceed"},
		{name: "multibyte_overlong", value: strings.Repeat("数", maxCardPathSegmentLength/3+1), message: "must not exceed"},
		{name: "newline", value: "bad\nname", message: "control characters"},
		{name: "tab", value: "bad\tname", message: "control characters"},
	}
	for _, testCase := range invalid {
		t.Run("invalid_"+testCase.name, func(t *testing.T) {
			err := validateCardPathSegment("config_name", testCase.value)
			require.ErrorContains(t, err, "config_name")
			require.ErrorContains(t, err, testCase.message)
		})
	}
}

func TestValidateSplitPathSegment(t *testing.T) {
	require.NoError(t, validateSplitPathSegment(strings.Repeat("a", maxSplitPathSegmentLength)))

	err := validateSplitPathSegment(strings.Repeat("a", maxSplitPathSegmentLength+1))
	require.ErrorContains(t, err, "export directory")
}

func TestValidateSplitPathLayout(t *testing.T) {
	require.NoError(t, validateSplitPathLayout(nil))
	require.NoError(t, validateSplitPathLayout([]string{"train", "test"}))
	require.NoError(t, validateSplitPathLayout([]string{"train_export", "test"}))

	err := validateSplitPathLayout([]string{"train", "train"})
	require.ErrorContains(t, err, "duplicated")

	err = validateSplitPathLayout([]string{"train", "train_export"})
	require.ErrorContains(t, err, "conflicts")
}

func TestJoinPathWithinRoot(t *testing.T) {
	root := t.TempDir()

	target, err := joinPathWithinRoot(root, "default", "train")
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "default", "train"), target)

	target, err = joinPathWithinRoot(root, "default", "..", "other")
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "other"), target)

	_, err = joinPathWithinRoot(root, "..", "evil")
	require.ErrorContains(t, err, "escapes root")

	_, err = joinPathWithinRoot(root, "default", "..", "..", "evil")
	require.ErrorContains(t, err, "escapes root")

	_, err = joinPathWithinRoot("", "default")
	require.ErrorContains(t, err, "must not be empty")
}

func TestJoinPathWithinRootRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "link")))

	_, err := joinPathWithinRoot(root, "link", "train")
	require.ErrorContains(t, err, "symbolic links")
}

func TestCacheSplitPaths(t *testing.T) {
	root := t.TempDir()

	splitPath, exportPath, err := cacheSplitPaths(root, "default", "train")
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "default", "train"), splitPath)
	require.Equal(t, filepath.Join(root, "default", "train_export"), exportPath)

	_, _, err = cacheSplitPaths(root, "../evil", "train")
	require.ErrorContains(t, err, "config_name")

	_, _, err = cacheSplitPaths(root, "default", "train/../../evil")
	require.ErrorContains(t, err, "split")
}

func TestValidateCardPathSegments(t *testing.T) {
	require.NoError(t, validateCardPathSegments(nil))
	require.NoError(t, validateCardPathSegments(&dvCom.CardData{}))

	valid := &dvCom.CardData{
		Configs: []dvCom.ConfigData{
			{
				ConfigName: "default",
				DataFiles:  []dvCom.DataFiles{{Split: "train"}},
			},
		},
		DatasetInfos: []dvCom.DatasetInfo{
			{
				ConfigName: "default",
				Splits:     []dvCom.Split{{Name: "train"}},
			},
		},
	}
	require.NoError(t, validateCardPathSegments(valid))

	err := validateCardPathSegments(&dvCom.CardData{
		Configs: []dvCom.ConfigData{
			{ConfigName: "../evil", DataFiles: []dvCom.DataFiles{{Split: "train"}}},
		},
	})
	require.ErrorContains(t, err, "config_name")

	err = validateCardPathSegments(&dvCom.CardData{
		Configs: []dvCom.ConfigData{
			{ConfigName: "default", DataFiles: []dvCom.DataFiles{{Split: "a/b"}}},
		},
	})
	require.ErrorContains(t, err, "split")

	err = validateCardPathSegments(&dvCom.CardData{
		DatasetInfos: []dvCom.DatasetInfo{
			{ConfigName: "default", Splits: []dvCom.Split{{Name: ".."}}},
		},
	})
	require.ErrorContains(t, err, "dataset_info[0].splits[0]")

	err = validateCardPathSegments(&dvCom.CardData{
		Configs: []dvCom.ConfigData{
			{ConfigName: "default", DataFiles: []dvCom.DataFiles{{Split: "train"}, {Split: "train"}}},
		},
	})
	require.ErrorContains(t, err, "duplicated")

	err = validateCardPathSegments(&dvCom.CardData{
		Configs: []dvCom.ConfigData{
			{ConfigName: "default", DataFiles: []dvCom.DataFiles{{Split: "train"}}},
			{ConfigName: "default", DataFiles: []dvCom.DataFiles{{Split: "test"}}},
		},
	})
	require.ErrorContains(t, err, "config_name \"default\" is duplicated")

	err = validateCardPathSegments(&dvCom.CardData{
		DatasetInfos: []dvCom.DatasetInfo{
			{ConfigName: "default", Splits: []dvCom.Split{{Name: "train"}}},
			{ConfigName: "default", Splits: []dvCom.Split{{Name: "test"}}},
		},
	})
	require.ErrorContains(t, err, "config_name \"default\" is duplicated")

	err = validateCardPathSegments(&dvCom.CardData{
		DatasetInfos: []dvCom.DatasetInfo{
			{ConfigName: "default", Splits: []dvCom.Split{{Name: "train"}, {Name: "train_export"}}},
		},
	})
	require.ErrorContains(t, err, "conflicts")

	// The same config name may appear once in configs and once in dataset_info;
	// they describe the same logical config and are validated independently.
	require.NoError(t, validateCardPathSegments(&dvCom.CardData{
		Configs:      []dvCom.ConfigData{{ConfigName: "default", DataFiles: []dvCom.DataFiles{{Split: "train"}}}},
		DatasetInfos: []dvCom.DatasetInfo{{ConfigName: "default", Splits: []dvCom.Split{{Name: "train"}}}},
	}))
}

func TestValidateCardConfigPathSegments(t *testing.T) {
	// README dataset_info is not consumed by the workflow, so entry validation
	// ignores its values.
	require.NoError(t, validateCardConfigPathSegments(&dvCom.CardData{
		DatasetInfos: []dvCom.DatasetInfo{
			{ConfigName: "../evil", Splits: []dvCom.Split{{Name: "../evil"}}},
		},
	}))

	err := validateCardConfigPathSegments(&dvCom.CardData{
		Configs: []dvCom.ConfigData{
			{ConfigName: "../evil", DataFiles: []dvCom.DataFiles{{Split: "train"}}},
		},
	})
	require.ErrorContains(t, err, "config_name")
}

func TestValidateDownloadCardPathSegments(t *testing.T) {
	require.NoError(t, validateDownloadCardPathSegments(nil))
	require.NoError(t, validateDownloadCardPathSegments(&dvCom.DownloadCard{}))

	card := &dvCom.DownloadCard{
		Subsets: []dvCom.DownloadSubset{
			{ConfigName: "default", Splits: []dvCom.DownloadSplit{{Name: "train"}}},
		},
	}
	require.NoError(t, validateDownloadCardPathSegments(card))

	err := validateDownloadCardPathSegments(&dvCom.DownloadCard{
		Subsets: []dvCom.DownloadSubset{
			{ConfigName: "../evil", Splits: []dvCom.DownloadSplit{{Name: "train"}}},
		},
	})
	require.ErrorContains(t, err, "config_name")

	err = validateDownloadCardPathSegments(&dvCom.DownloadCard{
		Subsets: []dvCom.DownloadSubset{
			{ConfigName: "default", Splits: []dvCom.DownloadSplit{{Name: "train/test"}}},
		},
	})
	require.ErrorContains(t, err, "split")

	err = validateDownloadCardPathSegments(&dvCom.DownloadCard{
		Subsets: []dvCom.DownloadSubset{
			{ConfigName: "default", Splits: []dvCom.DownloadSplit{{Name: "train"}, {Name: "train_export"}}},
		},
	})
	require.ErrorContains(t, err, "conflicts")

	err = validateDownloadCardPathSegments(&dvCom.DownloadCard{
		Subsets: []dvCom.DownloadSubset{
			{ConfigName: "default", Splits: []dvCom.DownloadSplit{{Name: "train"}}},
			{ConfigName: "default", Splits: []dvCom.DownloadSplit{{Name: "test"}}},
		},
	})
	require.ErrorContains(t, err, "config_name \"default\" is duplicated")
}

func TestDownloadSplitPaths(t *testing.T) {
	root := t.TempDir()
	split := dvCom.DownloadSplit{
		Name:      "train",
		LocalPath: filepath.Join(root, "default", "train"),
		Files: []dvCom.FileObject{{
			RepoFile:      "a.json",
			LocalRepoPath: root,
			LocalFileName: "00000.json",
		}},
	}

	splitPath, exportPath, err := downloadSplitPaths(workflowCacheRoots{current: root, legacy: root}, "default", split)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "default", "train"), splitPath)
	require.Equal(t, filepath.Join(root, "default", "train_export"), exportPath)

	split.Name = "../evil"
	_, _, err = downloadSplitPaths(workflowCacheRoots{current: root, legacy: root}, "default", split)
	require.ErrorContains(t, err, "split")
	split.Name = "train"

	split.Files[0].LocalRepoPath = filepath.Join(root, "other")
	_, _, err = downloadSplitPaths(workflowCacheRoots{current: root, legacy: root}, "default", split)
	require.ErrorContains(t, err, "does not match workflow cache root")

	split.Files[0].LocalRepoPath = root
	split.LocalPath = filepath.Join(root, "other")
	_, _, err = downloadSplitPaths(workflowCacheRoots{current: root, legacy: root}, "default", split)
	require.ErrorContains(t, err, "does not match workflow cache root")

	split.LocalPath = filepath.Join(root, "default", "train")
	split.Files[0].LocalFileName = "../00000.json"
	_, _, err = downloadSplitPaths(workflowCacheRoots{current: root, legacy: root}, "default", split)
	require.ErrorContains(t, err, "path separators")

	split.Files[0].LocalFileName = ""
	_, _, err = downloadSplitPaths(workflowCacheRoots{current: root, legacy: root}, "default", split)
	require.ErrorContains(t, err, "must not be empty")

	split.Files[0].LocalFileName = "00000.*"
	_, _, err = downloadSplitPaths(workflowCacheRoots{current: root, legacy: root}, "default", split)
	require.ErrorContains(t, err, "glob metacharacters")
}

func TestCacheStorageSegment(t *testing.T) {
	for _, name := range []string{"default", "train split", "数据集", "config:1"} {
		require.Equal(t, name, cacheStorageSegment(name))
	}

	for _, name := range []string{"train*", "a[1]", "a?b", "a{b}", "_x_abc"} {
		storage := cacheStorageSegment(name)
		require.True(t, strings.HasPrefix(storage, cacheStoragePrefix), name)
		require.False(t, strings.ContainsAny(storage, "*?[]{}"), name)
		require.Equal(t, storage, cacheStorageSegment(name), name)
	}

	require.NotEqual(t, cacheStorageSegment("a*"), cacheStorageSegment("a?"))
}

func TestCacheSplitPathsAvoidsGlobMetacharacters(t *testing.T) {
	root := t.TempDir()

	splitPath, exportPath, err := cacheSplitPaths(root, "config*[1]", "train?")
	require.NoError(t, err)
	require.False(t, strings.ContainsAny(splitPath, "*?[]{}"))
	require.False(t, strings.ContainsAny(exportPath, "*?[]{}"))
	require.Equal(t, cacheStorageSegment("config*[1]"), filepath.Base(filepath.Dir(splitPath)))
	require.Equal(t, cacheStorageSegment("train?")+cacheSplitExportSuffix, filepath.Base(exportPath))
}

func TestCacheFileExtension(t *testing.T) {
	require.Equal(t, ".json", cacheFileExtension(".json"))
	require.Equal(t, ".csv", cacheFileExtension(".csv"))
	require.Equal(t, ".JSON", cacheFileExtension(".JSON"))
	require.Equal(t, "", cacheFileExtension(""))
	require.Equal(t, "", cacheFileExtension("."))
	require.Equal(t, "", cacheFileExtension(".*"))
	require.Equal(t, "", cacheFileExtension(".[1]"))
	require.Equal(t, "", cacheFileExtension(".verylongextensionname"))
}

func TestResolveCacheRoot(t *testing.T) {
	realRoot := t.TempDir()
	linkParent := t.TempDir()
	link := filepath.Join(linkParent, "cache")
	require.NoError(t, os.Symlink(realRoot, link))

	expectedRealRoot, err := filepath.EvalSymlinks(realRoot)
	require.NoError(t, err)

	resolved, err := resolveCacheRoot(link)
	require.NoError(t, err)
	require.Equal(t, expectedRealRoot, resolved)

	resolved, err = resolveCacheRoot(filepath.Join(link, "nested", "workflow"))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(expectedRealRoot, "nested", "workflow"), resolved)

	_, err = resolveCacheRoot("")
	require.ErrorContains(t, err, "must not be empty")
}

func TestJoinPathWithinRootRejectsSymlinkRoot(t *testing.T) {
	realRoot := t.TempDir()
	linkParent := t.TempDir()
	link := filepath.Join(linkParent, "cache")
	require.NoError(t, os.Symlink(realRoot, link))

	_, err := joinPathWithinRoot(link, "default")
	require.ErrorContains(t, err, "must not be a symbolic link")
}

func TestDownloadSplitPathsAcceptsLegacyCacheRoot(t *testing.T) {
	root := t.TempDir()
	linkRoot := filepath.Join(t.TempDir(), "cache")
	require.NoError(t, os.Symlink(root, linkRoot))

	split := dvCom.DownloadSplit{
		Name:       "train",
		LocalPath:  filepath.Join(linkRoot, "default", "train"),
		ExportPath: filepath.Join(linkRoot, "default", "train_export"),
		Files: []dvCom.FileObject{{
			RepoFile:      "a.json",
			LocalRepoPath: linkRoot,
			LocalFileName: "00000.json",
		}},
	}

	splitPath, exportPath, err := downloadSplitPaths(workflowCacheRoots{current: root, legacy: linkRoot}, "default", split)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "default", "train"), splitPath)
	require.Equal(t, filepath.Join(root, "default", "train_export"), exportPath)
}

func TestDownloadSplitPathsAcceptsRelativeLegacyCacheRoot(t *testing.T) {
	root := t.TempDir()
	workingDir, err := os.Getwd()
	require.NoError(t, err)
	relativeRoot, err := filepath.Rel(workingDir, root)
	require.NoError(t, err)

	split := dvCom.DownloadSplit{
		Name:      "train",
		LocalPath: filepath.Join(relativeRoot, "default", "train"),
		Files: []dvCom.FileObject{{
			RepoFile:      "a.json",
			LocalRepoPath: relativeRoot,
			LocalFileName: "00000.json",
		}},
	}

	splitPath, _, err := downloadSplitPaths(workflowCacheRoots{current: root, legacy: relativeRoot}, "default", split)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "default", "train"), splitPath)
}

func TestDownloadSplitPathsRejectsLegacyLayoutAtAnotherLocation(t *testing.T) {
	root := t.TempDir()
	otherRoot := t.TempDir()

	split := dvCom.DownloadSplit{
		Name:      "train",
		LocalPath: filepath.Join(otherRoot, "default", "train"),
		Files: []dvCom.FileObject{{
			RepoFile:      "a.json",
			LocalRepoPath: otherRoot,
			LocalFileName: "00000.json",
		}},
	}

	_, _, err := downloadSplitPaths(workflowCacheRoots{current: root, legacy: otherRoot}, "default", split)
	require.ErrorContains(t, err, "does not resolve to current cache path")
}

func TestDownloadSplitPathsRejectsMappedLegacyName(t *testing.T) {
	root := t.TempDir()
	linkRoot := filepath.Join(t.TempDir(), "cache")
	require.NoError(t, os.Symlink(root, linkRoot))

	split := dvCom.DownloadSplit{
		Name:      "train?",
		LocalPath: filepath.Join(linkRoot, "default", "train?"),
		Files: []dvCom.FileObject{{
			RepoFile:      "a.json",
			LocalRepoPath: linkRoot,
			LocalFileName: "00000.json",
		}},
	}

	_, _, err := downloadSplitPaths(workflowCacheRoots{current: root, legacy: linkRoot}, "default", split)
	require.ErrorContains(t, err, "does not resolve to current cache path")
}

func TestResolveCacheRootRejectsGlobMetacharacters(t *testing.T) {
	for _, name := range []string{"cache*", "cache?", "cache[1]", "cache{a}"} {
		_, err := resolveCacheRoot(filepath.Join(t.TempDir(), name))
		require.ErrorContains(t, err, "glob metacharacters", name)
	}

	target := filepath.Join(t.TempDir(), "cache[1]")
	require.NoError(t, os.MkdirAll(target, 0o750))
	link := filepath.Join(t.TempDir(), "cache")
	require.NoError(t, os.Symlink(target, link))

	_, err := resolveCacheRoot(link)
	require.ErrorContains(t, err, "glob metacharacters")
}
