package workflows

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"opencsg.com/csghub-server/common/types"
	dvCom "opencsg.com/csghub-server/dataviewer/common"
)

func TestUtils_GetPatternFileList(t *testing.T) {
	path := interface{}([]string{"a", "b"})

	output := GetPatternFileList(path)

	require.Equal(t, 2, len(output))

	path = interface{}("c")

	output = GetPatternFileList(path)

	require.Equal(t, 1, len(output))
}

func TestUtils_ConvertRealFiles(t *testing.T) {
	exists := map[string]*dvCom.RepoFile{}
	paths := []string{
		"foo/a.csv",
		"foo/b.csv",
		"foo/a.json",
		"bar/c.csv",
		"bar/d.csv",
		"bar/a.json",
		"foo/v1/e.csv",
		"foo/v2/f.csv",
		"foo/v1/t1/g.csv",
	}
	for _, path := range paths {
		exists[path] = &dvCom.RepoFile{File: &types.File{Path: path}}
	}
	// not exists files
	paths = append(paths, "foo/zz.csv")
	paths = append(paths, "bar/qq.csv")

	cases := []struct {
		split    string
		expected []string
	}{
		{split: "foobar/a.csv", expected: []string{}},
		{split: "foo/a.csv", expected: []string{"foo/a.csv"}},
		{split: "foo/*.csv", expected: []string{"foo/a.csv", "foo/b.csv"}},
		{split: "bar/*.csv", expected: []string{"bar/c.csv", "bar/d.csv"}},
		{split: "foo/**/*.csv", expected: []string{
			"foo/a.csv", "foo/b.csv", "foo/v1/e.csv", "foo/v2/f.csv",
			"foo/v1/t1/g.csv",
		}},
		{split: "bar/**/*.csv", expected: []string{"bar/c.csv", "bar/d.csv"}},
	}

	for _, c := range cases {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			match := ConvertRealFiles([]string{c.split}, paths, exists, "default", "test")
			paths := []string{}
			for _, f := range match {
				paths = append(paths, f.RepoFile)
			}
			require.Equal(t, c.expected, paths)
		})
	}
}

func TestUtils_GetCardDataMD5(t *testing.T) {
	card := dvCom.CardData{
		DatasetInfos: []dvCom.DatasetInfo{
			{
				ConfigName: "train",
				Splits: []dvCom.Split{
					{
						Origins: []dvCom.FileObject{
							{
								RepoFile:   "a/1.parquet",
								LastCommit: "abc",
							},
						},
					},
				},
			},
		},
	}

	out := GetCardDataMD5(card)

	require.Equal(t, "e096cecdbd943760b46ac073b6fd8d24", out)
}

func TestUtils_GetThreadNum(t *testing.T) {
	t.Run("min thread num", func(t *testing.T) {
		num := GetThreadNum(0, 2)
		require.Equal(t, 1, num)
	})

	t.Run("normal thread num", func(t *testing.T) {
		num := GetThreadNum(DataSizePerThread*4, 8)
		require.Equal(t, 4, num)
	})

	t.Run("max thread num", func(t *testing.T) {
		num := GetThreadNum(DataSizePerThread*10, 8)
		require.Equal(t, 8, num)
	})

}

func TestUtils_CopyFileContext(t *testing.T) {
	tempFile := "/tmp/write_tmp_line_file"

	t.Run("whole file", func(t *testing.T) {
		writeFile, err := os.Create(tempFile)
		require.Nil(t, err)

		defer os.Remove(tempFile)

		reader := io.NopCloser(strings.NewReader("it is not possible.\nIf it is odd."))

		len, err := CopyFileContext(writeFile, reader, 100)
		require.Nil(t, err)
		require.Equal(t, int64(34), len)

		data, err := os.ReadFile(tempFile)

		require.Nil(t, err)
		require.Equal(t, "it is not possible.\nIf it is odd.\n", string(data))
	})

	t.Run("partial file", func(t *testing.T) {
		writeFile, err := os.Create(tempFile)
		require.Nil(t, err)

		defer os.Remove(tempFile)

		reader := io.NopCloser(strings.NewReader("it is not possible.\nIf it is odd."))

		len, err := CopyFileContext(writeFile, reader, 20)
		require.Nil(t, err)
		require.Equal(t, int64(20), len)

		data, err := os.ReadFile(tempFile)

		require.Nil(t, err)
		require.Equal(t, "it is not possible.\n", string(data))
	})

}

func TestUtils_CopyJsonArray(t *testing.T) {
	tempFile := "/tmp/write_tmp_json_file"

	t.Run("whole file", func(t *testing.T) {
		writeFile, err := os.Create(tempFile)
		require.Nil(t, err)

		defer os.Remove(tempFile)

		reader := io.NopCloser(strings.NewReader("[{\"a\": 1}, {\"b\": 2}]"))

		len, err := CopyJsonArray(writeFile, reader, 100)
		require.Nil(t, err)
		require.Equal(t, int64(16), len)

		data, err := os.ReadFile(tempFile)
		require.Nil(t, err)
		require.Equal(t, "[{\"a\":1}\n,{\"b\":2}\n]", string(data))
	})

	t.Run("partial file", func(t *testing.T) {
		writeFile, err := os.Create(tempFile)
		require.Nil(t, err)

		defer os.Remove(tempFile)

		reader := io.NopCloser(strings.NewReader("[{\"a\": 1}, {\"b\": 2}]"))

		len, err := CopyJsonArray(writeFile, reader, 5)
		require.Nil(t, err)
		require.Equal(t, int64(8), len)

		data, err := os.ReadFile(tempFile)
		require.Nil(t, err)
		require.Equal(t, "[{\"a\":1}\n]", string(data))
	})

}

func TestUtils_WorkflowCacheRoots(t *testing.T) {
	type workflowCacheRootsResult struct {
		Current string
		Legacy  string
	}
	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		RepoType:  types.DatasetRepo,
	}

	runRoots := func(t *testing.T, cacheDir string, req types.UpdateViewerReq) (string, string, error) {
		t.Helper()
		suite := &testsuite.WorkflowTestSuite{}
		env := suite.NewTestActivityEnvironment()
		fn := func(ctx context.Context, cacheDir string, req types.UpdateViewerReq) (workflowCacheRootsResult, error) {
			roots, err := getWorkflowCacheRoots(ctx, cacheDir, req)
			return workflowCacheRootsResult{Current: roots.current, Legacy: roots.legacy}, err
		}
		env.RegisterActivity(fn)
		value, err := env.ExecuteActivity(fn, cacheDir, req)
		if err != nil {
			return "", "", err
		}
		var result workflowCacheRootsResult
		require.NoError(t, value.Get(&result))
		return result.Current, result.Legacy, nil
	}

	t.Run("requires activity context", func(t *testing.T) {
		_, err := getWorkflowCacheRoot(context.Background(), t.TempDir(), req)
		require.ErrorContains(t, err, "activity context")

		_, err = getLegacyWorkflowCacheRoot(context.Background(), t.TempDir(), req)
		require.ErrorContains(t, err, "activity context")
	})

	t.Run("returns current and legacy roots", func(t *testing.T) {
		cacheDir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		current, legacy, err := runRoots(t, cacheDir, req)
		require.NoError(t, err)
		require.NotEmpty(t, current)
		require.NotEmpty(t, legacy)
		require.True(t, strings.HasPrefix(current, cacheDir))
		require.True(t, strings.HasPrefix(legacy, cacheDir))
	})

	t.Run("rejects a symlink below the resolved root", func(t *testing.T) {
		cacheDir := t.TempDir()
		require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(cacheDir, string(req.RepoType))))

		_, _, err := runRoots(t, cacheDir, req)
		require.ErrorContains(t, err, "symbolic links")
		requireNonRetryable(t, err)
	})

	t.Run("rejects glob metacharacters in the workflow cache path", func(t *testing.T) {
		badReq := req
		badReq.Namespace = "bad*name"

		_, _, err := runRoots(t, t.TempDir(), badReq)
		require.ErrorContains(t, err, "glob metacharacters")
		requireNonRetryable(t, err)
	})

	t.Run("rejects an empty cache dir", func(t *testing.T) {
		_, _, err := runRoots(t, "", req)
		require.ErrorContains(t, err, "must not be empty")
		requireNonRetryable(t, err)
	})
}

func requireNonRetryable(t *testing.T, err error) {
	t.Helper()
	var appErr *temporal.ApplicationError
	require.ErrorAs(t, err, &appErr)
	require.True(t, appErr.NonRetryable())
}
