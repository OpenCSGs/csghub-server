package component

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	storecache "opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/common/types"
)

const (
	datasetSnapshotTTL            = 15 * time.Minute
	defaultDatasetSnapshotTimeout = 5 * time.Minute
	datasetSnapshotChunkSize      = 512
)

// ErrDatasetSnapshotUnavailable indicates that a snapshot cannot be read or published.
var ErrDatasetSnapshotUnavailable = errors.New("dataset metadata snapshot unavailable")

// Limit full snapshots being built concurrently by this API process.
var datasetSnapshotBuildSlots = make(chan struct{}, 2)

type datasetTreePage struct {
	key          string
	number, size int
}

func (p datasetTreePage) bounds(count int) (start, end int) {
	if count <= 0 || p.number-1 > (count-1)/p.size {
		return count, count
	}
	start = (p.number - 1) * p.size
	return start, start + min(p.size, count-start)
}

// Only the fields used by the ModelScope listing are persisted.
type datasetSnapshotFile struct {
	Name string `json:"n"`
	Path string `json:"p"`
	Type string `json:"t"`
	Size int64  `json:"s"`
	LFS  bool   `json:"l,omitempty"`
	OID  string `json:"o,omitempty"`
}

type datasetSnapshotManifest struct {
	Generation string `json:"generation"`
	Count      int    `json:"count"`
}

func (m datasetSnapshotManifest) chunkKey(key string, index int) string {
	return fmt.Sprintf("%s:%s:%d", key, m.Generation, index)
}

func (c *repoComponentImpl) datasetSnapshotPage(ctx context.Context, tree types.GetTreeRequest, page datasetTreePage) (*types.GetRepoFileTreeResp, error) {
	cache := c.repositoryAccessCache
	if cache == nil {
		return nil, ErrDatasetSnapshotUnavailable
	}
	result, err := readDatasetSnapshotPage(ctx, cache, page)
	if err == nil {
		return result, nil
	}
	if !errors.Is(err, redis.Nil) {
		return nil, fmt.Errorf("%w: %w", ErrDatasetSnapshotUnavailable, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// A disconnected caller can stop waiting while other callers still need the snapshot.
	build := c.datasetSnapshotBuilds.DoChan(page.key, func() (any, error) {
		return nil, c.ensureDatasetSnapshot(context.WithoutCancel(ctx), cache, tree, page)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case buildResult := <-build:
		if buildResult.Err != nil {
			return nil, buildResult.Err
		}
	}
	result, err = readDatasetSnapshotPage(ctx, cache, page)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDatasetSnapshotUnavailable, err)
	}
	return result, nil
}

func (c *repoComponentImpl) ensureDatasetSnapshot(ctx context.Context, cache storecache.RedisClient, tree types.GetTreeRequest, page datasetTreePage) error {
	timeout := defaultDatasetSnapshotTimeout
	if c.config != nil && c.config.Git.DatasetSnapshotTimeout > 0 {
		timeout = time.Duration(c.config.Git.DatasetSnapshotTimeout) * time.Second
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Recheck under the Redis lock so API replicas do not build the same snapshot.
	var buildErr error
	lockErr := cache.WaitLockToRun(ctx, page.key, timeout+10*time.Second, func(ctx context.Context) error {
		if _, err := readDatasetSnapshotPage(ctx, cache, page); !errors.Is(err, redis.Nil) {
			return err
		}
		buildErr = c.buildDatasetSnapshot(ctx, cache, tree, page.key, timeout)
		return buildErr
	})
	if buildErr != nil {
		return buildErr
	}
	if lockErr != nil {
		return fmt.Errorf("%w: %w", ErrDatasetSnapshotUnavailable, lockErr)
	}
	return nil
}

func (c *repoComponentImpl) buildDatasetSnapshot(ctx context.Context, cache storecache.RedisClient, tree types.GetTreeRequest, key string, timeout time.Duration) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case datasetSnapshotBuildSlots <- struct{}{}:
		defer func() { <-datasetSnapshotBuildSlots }()
	default:
		return ErrDatasetSnapshotUnavailable
	}
	// Reserve a shared retry marker before doing any Git work. If Redis is
	// refusing writes, skip enumeration. A failed build leaves a brief backoff
	// visible to every API instance.
	retryKey := key + ":retry"
	reserved, err := cache.SetNX(ctx, retryKey, "1", timeout+10*time.Second)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDatasetSnapshotUnavailable, err)
	}
	if !reserved {
		return ErrDatasetSnapshotUnavailable
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if err != nil {
			_ = cache.Expire(cleanupCtx, retryKey, 30*time.Second)
			return
		}
		_ = cache.Del(cleanupCtx, retryKey)
	}()

	tree.Limit, tree.Cursor, tree.Unpaged = 0, "", true
	listing, err := c.git.GetTree(ctx, tree)
	if err != nil {
		return err
	}
	if listing == nil {
		listing = &types.GetRepoFileTreeResp{}
	}
	if listing.Cursor != "" {
		return errors.New("unpaged dataset enumeration unexpectedly returned a cursor")
	}
	if err := storeDatasetSnapshot(ctx, cache, key, listing.Files, datasetSnapshotTTL+timeout+time.Minute); err != nil {
		return fmt.Errorf("%w: %w", ErrDatasetSnapshotUnavailable, err)
	}
	return nil
}

func readDatasetSnapshotPage(ctx context.Context, cache storecache.RedisClient, page datasetTreePage) (*types.GetRepoFileTreeResp, error) {
	raw, err := cache.Get(ctx, page.key)
	if err != nil {
		return nil, err
	}
	var manifest datasetSnapshotManifest
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil || manifest.Generation == "" || manifest.Count < 0 {
		return nil, redis.Nil
	}

	start, end := page.bounds(manifest.Count)
	result := &types.GetRepoFileTreeResp{Files: make([]*types.File, 0, end-start)}
	for pos := start; pos < end; {
		index := pos / datasetSnapshotChunkSize
		raw, err := cache.Get(ctx, manifest.chunkKey(page.key, index))
		if err != nil {
			return nil, err
		}
		var chunk []datasetSnapshotFile
		base := index * datasetSnapshotChunkSize
		if err := json.Unmarshal([]byte(raw), &chunk); err != nil || len(chunk) != min(datasetSnapshotChunkSize, manifest.Count-base) {
			return nil, redis.Nil
		}
		next := min(end, base+len(chunk))
		for _, file := range chunk[pos-base : next-base] {
			result.Files = append(result.Files, &types.File{
				Name: file.Name, Path: file.Path, Type: file.Type, Size: file.Size, Lfs: file.LFS, LfsSHA256: file.OID,
			})
		}
		pos = next
	}
	return result, nil
}

func storeDatasetSnapshot(ctx context.Context, cache storecache.RedisClient, key string, files []*types.File, chunkTTL time.Duration) error {
	const chunksPerWrite = 16
	manifest := datasetSnapshotManifest{Generation: uuid.NewString(), Count: len(files)}
	for block := 0; block < len(files); block += chunksPerWrite * datasetSnapshotChunkSize {
		end := min(block+chunksPerWrite*datasetSnapshotChunkSize, len(files))
		_, err := cache.Pipelined(ctx, func(pipe redis.Pipeliner) error {
			for start := block; start < end; start += datasetSnapshotChunkSize {
				raw, err := encodeDatasetSnapshotChunk(files[start:min(start+datasetSnapshotChunkSize, end)])
				if err != nil {
					return err
				}
				pipe.Set(ctx, manifest.chunkKey(key, start/datasetSnapshotChunkSize), raw, chunkTTL)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}

	// Publish only once all chunks are reachable. Chunks outlive their manifest.
	raw, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	return cache.SetEx(ctx, key, string(raw), datasetSnapshotTTL)
}

func encodeDatasetSnapshotChunk(files []*types.File) ([]byte, error) {
	chunk := make([]datasetSnapshotFile, len(files))
	for i, file := range files {
		chunk[i] = datasetSnapshotFile{Name: file.Name, Path: file.Path, Type: file.Type, Size: file.Size, LFS: file.Lfs, OID: file.LfsSHA256}
	}
	return json.Marshal(chunk)
}
