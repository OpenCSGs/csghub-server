package component

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const (
	// simreadyPackagingFile marks a folder as a SimReady package, at any depth.
	simreadyPackagingFile = "com.nvidia.simready.packaging.json"
	// simreadyRootUsdsFile declares the package preview entry points.
	simreadyRootUsdsFile = ".metadata/com.nvidia.simready.root_usds.json"
	// simreadyThumbsDir is the NVIDIA thumbnail convention relative to the
	// package's root USD file.
	simreadyThumbsDir = ".thumbs/256x256"
	// simreadyThumbMaxBytes mirrors the SimReady thumbnail limit; larger
	// thumbnails are skipped.
	simreadyThumbMaxBytes = 4 << 20
	// simreadyManifestMaxBytes bounds the root USD manifest read. A manifest
	// missing from the git tree index or larger than this cap is never
	// fetched, so an oversized blob cannot be pulled into API memory; the
	// package falls back to its largest USD file instead.
	simreadyManifestMaxBytes = 1 << 20
	// simreadyMaxAssets caps the gallery served to the dataset page card.
	simreadyMaxAssets = 15
	// simreadyCacheTTL bounds how long a scanned index is reused between pushes.
	simreadyCacheTTL = 5 * time.Minute
	// simreadyCacheMaxEntries bounds the cache footprint. Writes beyond the
	// bound evict the soonest-to-expire entries, so repositories that are no
	// longer visited stop holding memory in long-running processes.
	simreadyCacheMaxEntries = 256
	// simreadyScanBudget bounds one full repository scan, covering the
	// recursive tree walk plus manifest reads. It must stay above the
	// per-RPC git timeouts so only genuinely stuck scans are cut off; a
	// budget-exceeded scan fails, is not cached, and the next request
	// rescans.
	simreadyScanBudget = 60 * time.Second
)

type simReadyCacheEntry struct {
	resp      *types.SimReadyAssetsResp
	expiresAt time.Time
}

// simReadyCache is a process-local TTL cache with a capacity bound. Expired
// entries are dropped on read and on write instead of lingering until the
// same key is overwritten.
type simReadyCache struct {
	mu      sync.Mutex
	entries map[string]simReadyCacheEntry
	max     int
}

func newSimReadyCache(maxEntries int) *simReadyCache {
	if maxEntries < 1 {
		maxEntries = 1
	}
	return &simReadyCache{entries: make(map[string]simReadyCacheEntry), max: maxEntries}
}

func (c *simReadyCache) get(key string, now time.Time) (*types.SimReadyAssetsResp, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	return entry.resp, true
}

func (c *simReadyCache) set(key string, resp *types.SimReadyAssetsResp, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, entry := range c.entries {
		if !now.Before(entry.expiresAt) {
			delete(c.entries, k)
		}
	}
	for len(c.entries) >= c.max {
		evictKey := ""
		var evictExpiresAt time.Time
		for k, entry := range c.entries {
			if evictKey == "" || entry.expiresAt.Before(evictExpiresAt) {
				evictKey, evictExpiresAt = k, entry.expiresAt
			}
		}
		delete(c.entries, evictKey)
	}
	c.entries[key] = simReadyCacheEntry{resp: resp, expiresAt: now.Add(simreadyCacheTTL)}
}

var simReadyAssetsCache = newSimReadyCache(simreadyCacheMaxEntries)

// simReadyScanFlight merges concurrent cold-cache scans for the same cache
// key. A burst of first visits to one repository and ref costs a single git
// tree walk plus manifest reads instead of one scan per request.
var simReadyScanFlight singleflight.Group

// SimReadyAssets returns the SimReady package index of a repository for the
// dataset page 3D assets card. The index is scanned from the git tree on
// first request and cached briefly, so repeated page views do not rescan.
// Concurrent requests for the same repository and ref share one in-flight
// scan: the shared result is written to the cache once, and the scan runs
// detached from any single request under an overall time budget.
func (c *repoComponentImpl) SimReadyAssets(ctx context.Context, req *types.SimReadyAssetsReq) (*types.SimReadyAssetsResp, error) {
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		if isRepositoryContentNotFound(err) {
			return nil, errorx.ErrNotFound
		}
		return nil, fmt.Errorf("failed to find repo, error: %w", err)
	}

	permission, err := c.CheckUserRepoPermission(ctx, req.CurrentUser, repo, rebac.RepositoryCanRead)
	if err != nil {
		return nil, fmt.Errorf("failed to get user repo permission, error: %w", err)
	}
	if !permission {
		return nil, errorx.ErrForbiddenMsg("users do not have permission to access simready assets in this repo")
	}

	ref := req.Ref
	if ref == "" {
		ref = repo.DefaultBranch
	}

	cacheKey := fmt.Sprintf("%s/%s/%d:%s", req.Namespace, req.Name, repo.ID, ref)
	now := time.Now()
	if resp, ok := simReadyAssetsCache.get(cacheKey, now); ok {
		return resp, nil
	}

	flightResult, err, _ := simReadyScanFlight.Do(cacheKey, func() (any, error) {
		// A request that missed the cache just before an earlier scan
		// finished can become this flight's leader after that scan's key
		// was removed; the double check reuses the fresh result instead of
		// scanning again.
		if resp, ok := simReadyAssetsCache.get(cacheKey, time.Now()); ok {
			return resp, nil
		}
		// Detach from the triggering request so one disconnecting client
		// cannot fail the shared scan, and bound the whole scan.
		scanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), simreadyScanBudget)
		defer cancel()
		resp, err := c.scanSimReadyAssets(scanCtx, req, ref)
		if err != nil {
			return nil, err
		}
		// The leader caches the shared result; a failed scan stays uncached
		// so the next request rescans.
		simReadyAssetsCache.set(cacheKey, resp, time.Now())
		return resp, nil
	})
	if err != nil {
		return nil, err
	}
	resp, ok := flightResult.(*types.SimReadyAssetsResp)
	if !ok {
		return nil, fmt.Errorf("invalid simready assets scan result")
	}
	return resp, nil
}

func (c *repoComponentImpl) scanSimReadyAssets(ctx context.Context, req *types.SimReadyAssetsReq, ref string) (*types.SimReadyAssetsResp, error) {
	files, err := getAllFiles(ctx, req.Namespace, req.Name, "", req.RepoType, ref, c.git.GetTree)
	if err != nil {
		return nil, fmt.Errorf("failed to walk %s repository tree: %w", req.RepoType, err)
	}

	readFile := func(filePath string) (string, error) {
		return c.git.GetRepoFileRaw(ctx, gitserver.GetRepoInfoByPathReq{
			Namespace: req.Namespace,
			Name:      req.Name,
			Ref:       ref,
			Path:      filePath,
			RepoType:  req.RepoType,
			// Hard cap for the case the tree index is stale: gitaly then
			// refuses to transfer the blob instead of streaming it into
			// API memory.
			MaxFileSize: simreadyManifestMaxBytes,
		})
	}

	assets, total, err := scanSimReadyPackages(files, readFile, req.Name)
	if err != nil {
		return nil, err
	}
	return &types.SimReadyAssetsResp{PackageCount: total, Assets: assets}, nil
}

// scanSimReadyPackages groups repository files into SimReady packages and
// picks each package's root USD file and thumbnail. rootPackageName names the
// package whose packaging manifest sits in the repository root. It is pure
// apart from readFile, which resolves a package's root USD manifest when the
// tree index says it exists and is within simreadyManifestMaxBytes.
func scanSimReadyPackages(files []*types.File, readFile func(string) (string, error), rootPackageName string) ([]types.SimReadyAsset, int, error) {
	byPath := make(map[string]*types.File, len(files))
	packageDirs := make(map[string]struct{})
	for _, file := range files {
		byPath[file.Path] = file
		if path.Base(file.Path) == simreadyPackagingFile {
			// path.Dir yields "." for a packaging file in the repository
			// root, so root packages share the same dir representation.
			packageDirs[strings.TrimSuffix(path.Dir(file.Path), "/")] = struct{}{}
		}
	}

	// Collect each package's largest USD candidate in a single pass, so the
	// manifest-less fallback does not rescan the whole tree per package.
	largestUSD := make(map[string]*types.File, len(packageDirs))
	for filePath, file := range byPath {
		if !isUSDPath(filePath) {
			continue
		}
		for _, dir := range simReadyAncestorPackageDirs(filePath, packageDirs) {
			if best, ok := largestUSD[dir]; !ok || file.Size > best.Size {
				largestUSD[dir] = file
			}
		}
	}

	var assets []types.SimReadyAsset
	for dir := range packageDirs {
		asset, ok := buildSimReadyAsset(dir, byPath, largestUSD, readFile)
		if !ok {
			continue
		}
		if dir == "." {
			// The repository-root package has no folder of its own; it is
			// named after the repository.
			asset.Name = rootPackageName
		}
		assets = append(assets, asset)
	}

	sort.Slice(assets, func(i, j int) bool { return assets[i].Name < assets[j].Name })
	total := len(assets)
	if len(assets) > simreadyMaxAssets {
		assets = assets[:simreadyMaxAssets]
	}
	return assets, total, nil
}

// simReadyAncestorPackageDirs returns the package directories containing
// filePath, walking its ancestor directories. "." denotes the repository
// root, which contains every file.
func simReadyAncestorPackageDirs(filePath string, packageDirs map[string]struct{}) []string {
	var dirs []string
	for dir := path.Dir(filePath); ; dir = path.Dir(dir) {
		if _, ok := packageDirs[dir]; ok {
			dirs = append(dirs, dir)
		}
		if dir == "." || dir == "/" || dir == "" {
			return dirs
		}
	}
}

// buildSimReadyAsset resolves one package's preview entry and thumbnail.
// A package without a previewable root USD file is skipped entirely.
func buildSimReadyAsset(dir string, byPath map[string]*types.File, largestUSD map[string]*types.File, readFile func(string) (string, error)) (types.SimReadyAsset, bool) {
	rootUSD := resolveSimReadyRootUSD(dir, byPath, largestUSD, readFile)
	if rootUSD == "" {
		return types.SimReadyAsset{}, false
	}

	asset := types.SimReadyAsset{
		Name:    path.Base(dir),
		USDPath: rootUSD,
	}
	if thumb, ok := simReadyThumbnail(rootUSD, byPath); ok {
		asset.ThumbnailPath = thumb
	}
	return asset, true
}

// resolveSimReadyRootUSD prefers the root declared by the package manifest.
// The git tree index gates the manifest fetch: a manifest missing from the
// tree or larger than simreadyManifestMaxBytes is never read, so oversized
// blobs stay in git storage, and the package falls back to its largest USD
// file like a package without .metadata. When the manifest declares entries
// but none of them is present in the tree (for example the root USD was
// deleted), the package has no preview entry: falling back to an arbitrary
// payload USD would advertise an incomplete stage, so the package is
// reported as not previewable. Packages without a usable manifest still
// fall back to the largest USD file collected for the package when the
// index was built, so packages that skip .metadata keep previewing.
func resolveSimReadyRootUSD(dir string, byPath map[string]*types.File, largestUSD map[string]*types.File, readFile func(string) (string, error)) string {
	manifestPath := path.Join(dir, simreadyRootUsdsFile)
	if manifestFile, ok := byPath[manifestPath]; ok && manifestFile.Size <= simreadyManifestMaxBytes {
		if content, err := readFile(manifestPath); err == nil {
			var manifest struct {
				Entries []string `json:"entries"`
			}
			if json.Unmarshal([]byte(content), &manifest) == nil && len(manifest.Entries) > 0 {
				for _, entry := range manifest.Entries {
					candidate := path.Join(dir, strings.TrimPrefix(entry, "./"))
					if file, ok := byPath[candidate]; ok && isUSDPath(file.Path) {
						return file.Path
					}
				}
				return ""
			}
		}
	}

	if best := largestUSD[dir]; best != nil {
		return best.Path
	}
	return ""
}

// simReadyThumbnail follows the NVIDIA convention: a PNG named after the
// root USD file under .thumbs/256x256 next to it, at most 4 MB.
func simReadyThumbnail(rootUSD string, byPath map[string]*types.File) (string, bool) {
	thumbPath := path.Join(path.Dir(rootUSD), simreadyThumbsDir, path.Base(rootUSD)+".png")
	if file, ok := byPath[thumbPath]; ok && file.Size <= simreadyThumbMaxBytes {
		return file.Path, true
	}
	return "", false
}

func isUSDPath(filePath string) bool {
	switch strings.ToLower(path.Ext(filePath)) {
	case ".usd", ".usda", ".usdc", ".usdz":
		return true
	}
	return false
}
