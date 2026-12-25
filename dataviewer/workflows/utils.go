package workflows

import (
	"bufio"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"opencsg.com/csghub-server/common/types"
	dvCom "opencsg.com/csghub-server/dataviewer/common"
)

func TransferFileObject(file *dvCom.RepoFile, subsetName, splitName string) dvCom.FileObject {
	return dvCom.FileObject{
		RepoFile:        file.Path,
		Size:            file.Size,
		LastCommit:      file.LastCommitSHA,
		Lfs:             file.Lfs,
		LfsRelativePath: file.LfsRelativePath,
		SubsetName:      subsetName,
		SplitName:       splitName,
		DownloadSize:    file.DownloadSize,
		LfsSHA256:       file.LfsSHA256,
	}
}

func GetPatternFileList(path interface{}) []string {
	if path == nil {
		return []string{}
	}
	var (
		files []string
	)
	if slice, ok := path.([]interface{}); ok {
		for _, v := range slice {
			files = append(files, v.(string))
		}
	} else if slice, ok := path.([]string); ok {
		files = slice
	} else {
		files = []string{path.(string)}
	}
	return files
}

func ConvertRealFiles(splitFiles []string, filePaths []string, targetFiles map[string]*dvCom.RepoFile, subsetName, splitName string) []dvCom.FileObject {
	var phyFiles []dvCom.FileObject
	for _, filePattern := range splitFiles {
		if !strings.Contains(filePattern, dvCom.WILDCARD) || !doublestar.ValidatePathPattern(filePattern) {
			file, exists := targetFiles[filePattern]
			if exists {
				phyFiles = append(phyFiles, TransferFileObject(file, subsetName, splitName))
			}
			continue
		}

		for _, path := range filePaths {
			match, err := doublestar.PathMatch(filePattern, path)
			if err != nil {
				slog.Error("file pattern match", "error", err)
			}
			if match {
				file, exists := targetFiles[path]
				if exists {
					phyFiles = append(phyFiles, TransferFileObject(file, subsetName, splitName))
				}
			}
		}
	}
	slog.Debug("convert real files", slog.Any("splitFiles", splitFiles), slog.Any("phyFiles", phyFiles))
	return phyFiles
}

func GetCardDataMD5(finalCardData dvCom.CardData) string {
	hasher := md5.New()

	for _, subset := range finalCardData.Configs {
		fmt.Fprintf(hasher, "%s", subset.ConfigName)
		for _, split := range subset.DataFiles {
			fmt.Fprintf(hasher, "%s", split.Split)
		}
	}

	for _, info := range finalCardData.DatasetInfos {
		for _, split := range info.Splits {
			for _, file := range split.Origins {
				fmt.Fprintf(hasher, "%s-%s", file.RepoFile, file.LastCommit)
			}
		}
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

func GenerateWorkFlowID(req types.UpdateViewerReq) string {
	id := "dv-" + req.Namespace + "/" + req.Name + "-" + time.Now().Format("20060102.150405.000000000")
	return id
}

func getCacheRepoPath(ctx context.Context, cacheDir string, req types.UpdateViewerReq) string {
	wfCtx := activity.GetInfo(ctx)
	workflowID := wfCtx.WorkflowExecution.ID
	segments := strings.Split(workflowID, "-")
	timeSeq := segments[len(segments)-1]
	return filepath.Join(cacheDir, string(req.RepoType), req.Namespace, req.Name, timeSeq)
}

func nonRetryableCacheRootError(err error) error {
	return temporal.NewNonRetryableApplicationError(err.Error(), "InvalidDataViewerCacheRoot", err)
}

// getWorkflowCacheRoots returns the current and pre-resolution workflow cache
// roots in one call so callers cannot pass the same-typed roots in the wrong
// order.
func getWorkflowCacheRoots(ctx context.Context, cacheDir string, req types.UpdateViewerReq) (workflowCacheRoots, error) {
	current, err := getWorkflowCacheRoot(ctx, cacheDir, req)
	if err != nil {
		return workflowCacheRoots{}, err
	}
	legacy, err := getLegacyWorkflowCacheRoot(ctx, cacheDir, req)
	if err != nil {
		return workflowCacheRoots{}, err
	}
	return workflowCacheRoots{current: current, legacy: legacy}, nil
}

// getWorkflowCacheRoot returns the current workflow cache directory and
// verifies it stays inside the configured cache root.
func getWorkflowCacheRoot(ctx context.Context, cacheDir string, req types.UpdateViewerReq) (string, error) {
	cacheRepoPath, err := resolveWorkflowCacheRoot(ctx, cacheDir, req)
	if err != nil {
		return "", nonRetryableCacheRootError(err)
	}
	return cacheRepoPath, nil
}

func resolveWorkflowCacheRoot(ctx context.Context, cacheDir string, req types.UpdateViewerReq) (string, error) {
	if !activity.IsActivity(ctx) {
		return "", fmt.Errorf("workflow cache root requires an activity context")
	}
	resolvedCacheDir, err := resolveCacheRoot(cacheDir)
	if err != nil {
		return "", fmt.Errorf("cache repo path for repo %s/%s: %w", req.Namespace, req.Name, err)
	}
	cacheRepoPath := getCacheRepoPath(ctx, resolvedCacheDir, req)
	if err := ensurePathWithinRoot(resolvedCacheDir, cacheRepoPath); err != nil {
		return "", fmt.Errorf("cache repo path for repo %s/%s: %w", req.Namespace, req.Name, err)
	}
	if err := ensureNoSymlinkEscape(resolvedCacheDir, cacheRepoPath); err != nil {
		return "", fmt.Errorf("cache repo path for repo %s/%s: %w", req.Namespace, req.Name, err)
	}
	if err := validateCachePathLiteral("workflow cache path", cacheRepoPath); err != nil {
		return "", fmt.Errorf("cache repo path for repo %s/%s: %w", req.Namespace, req.Name, err)
	}
	return cacheRepoPath, nil
}

// getLegacyWorkflowCacheRoot rebuilds the cache directory used before the cache
// root was resolved. It only recognizes activity results produced by an older
// worker; filesystem operations must use getWorkflowCacheRoot instead.
func getLegacyWorkflowCacheRoot(ctx context.Context, cacheDir string, req types.UpdateViewerReq) (string, error) {
	cacheRepoPath, err := resolveLegacyWorkflowCacheRoot(ctx, cacheDir, req)
	if err != nil {
		return "", nonRetryableCacheRootError(err)
	}
	return cacheRepoPath, nil
}

func resolveLegacyWorkflowCacheRoot(ctx context.Context, cacheDir string, req types.UpdateViewerReq) (string, error) {
	if !activity.IsActivity(ctx) {
		return "", fmt.Errorf("workflow cache root requires an activity context")
	}
	if cacheDir == "" {
		return "", fmt.Errorf("cache dir must not be empty")
	}
	cacheRepoPath := getCacheRepoPath(ctx, cacheDir, req)
	if err := ensurePathWithinRoot(cacheDir, cacheRepoPath); err != nil {
		return "", fmt.Errorf("legacy cache repo path for repo %s/%s: %w", req.Namespace, req.Name, err)
	}
	return cacheRepoPath, nil
}

func CopyJsonArray(writeFile *os.File, reader io.ReadCloser, limitSize int64) (int64, error) {
	decoder := json.NewDecoder(reader)
	token, err := decoder.Token()
	if err != nil || token != json.Delim('[') {
		return 0, fmt.Errorf("invalid json array object error: %w", err)
	}
	writer := NewFileWriter(writeFile)
	encoder := json.NewEncoder(writer)
	_, err = writer.Write([]byte{'['})
	if err != nil {
		return 0, fmt.Errorf("write json begin delimiter error: %w", err)
	}
	count := 0
	var copyedBytes int64
	for decoder.More() {
		if copyedBytes >= limitSize {
			break
		}
		var obj map[string]interface{}
		if err := decoder.Decode(&obj); err != nil {
			return 0, fmt.Errorf("parse json object error: %w", err)
		}
		if count > 0 {
			_, err = writer.Write([]byte{','})
			if err != nil {
				return 0, fmt.Errorf("write comma error: %w", err)
			}
		}

		err = encoder.Encode(obj)
		if err != nil {
			return 0, fmt.Errorf("encode json object error: %w", err)
		}
		count++
		copyedBytes += int64(writer.GetWriteBytes())
	}
	_, err = writer.Write([]byte{']'})
	if err != nil {
		return 0, fmt.Errorf("write json end delimiter error: %w", err)
	}
	return copyedBytes, nil
}

func CopyFileContext(writeFile *os.File, reader io.ReadCloser, limitSize int64) (int64, error) {
	var copyedBytes int64
	scanner := bufio.NewScanner(reader)
	writer := bufio.NewWriter(writeFile)

	for scanner.Scan() {
		if copyedBytes >= limitSize {
			break
		}
		line := scanner.Text()
		n, err := fmt.Fprintln(writer, line)
		if err != nil {
			return copyedBytes, fmt.Errorf("write content by line error: %w", err)
		}
		err = writer.Flush()
		if err != nil {
			return 0, fmt.Errorf("flush data error: %w", err)
		}
		copyedBytes += int64(n)
	}

	return copyedBytes, nil
}

func GetThreadNum(totalDataSize int64, maxThreadNum int) int {
	threadNum := int(totalDataSize / DataSizePerThread)
	if threadNum < 1 {
		threadNum = 1
	} else if threadNum > maxThreadNum {
		threadNum = maxThreadNum
	}
	return threadNum
}
