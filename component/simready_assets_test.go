package component

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func fileAt(path string, size int64) *types.File {
	return &types.File{Path: path, Type: "file", Size: size}
}

func TestScanSimReadyPackages(t *testing.T) {
	files := []*types.File{
		fileAt("box_b08/com.nvidia.simready.packaging.json", 569),
		fileAt("box_b08/.metadata/com.nvidia.simready.root_usds.json", 104),
		fileAt("box_b08/simready_usd/sm_box.usd", 26500),
		fileAt("box_b08/simready_usd/.thumbs/256x256/sm_box.usd.png", 1024*1024),
		fileAt("box_b08/simready_usd/Textures/albedo.png", 8*1024*1024),
		// Package without .metadata: root usd falls back to the largest USD file.
		fileAt("crate_a02/com.nvidia.simready.packaging.json", 500),
		fileAt("crate_a02/simready_usd/sm_crate.usda", 5000),
		fileAt("crate_a02/simready_usd/payload.usd", 9000),
		fileAt("crate_a02/simready_usd/.thumbs/256x256/payload.usd.png", 2048),
		// Package whose manifest-declared root USD was deleted: no preview
		// entry, the larger payload USD must not become the fallback root.
		fileAt("stool_a01/com.nvidia.simready.packaging.json", 500),
		fileAt("stool_a01/.metadata/com.nvidia.simready.root_usds.json", 120),
		fileAt("stool_a01/simready_usd/payloads/geometries.usd", 7*1024*1024),
		fileAt("stool_a01/simready_usd/.thumbs/256x256/sm_stool.usd.png", 2048),
		// Oversize thumbnail is skipped.
		fileAt("sink_a01/com.nvidia.simready.packaging.json", 500),
		fileAt("sink_a01/root.usd", 100),
		fileAt("sink_a01/.thumbs/256x256/root.usd.png", 5*1024*1024),
		// Loose USD files outside any package are ignored.
		fileAt("loose/model.usd", 400),
		fileAt("README.md", 12),
	}
	manifests := map[string]string{
		"box_b08/.metadata/com.nvidia.simready.root_usds.json":   `{"format_version":"1.0","entries":["simready_usd/sm_box.usd"]}`,
		"stool_a01/.metadata/com.nvidia.simready.root_usds.json": `{"format_version":"1.0","entries":["simready_usd/sm_stool.usd"]}`,
	}

	readFile := func(path string) (string, error) {
		if content, ok := manifests[path]; ok {
			return content, nil
		}
		return "", errNotFoundForTest
	}

	assets, total, err := scanSimReadyPackages(files, readFile, "repo")
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if total != 3 {
		t.Fatalf("total packages = %d, want 3", total)
	}
	if len(assets) != 3 {
		t.Fatalf("assets = %d, want 3", len(assets))
	}

	// Sorted by name: box_b08, crate_a02, sink_a01. stool_a01 is skipped:
	// its declared root USD is gone, so the package is not previewable even
	// though a larger payload USD file remains.
	if assets[0].Name != "box_b08" || assets[0].USDPath != "box_b08/simready_usd/sm_box.usd" {
		t.Fatalf("unexpected first asset: %+v", assets[0])
	}
	if assets[0].ThumbnailPath != "box_b08/simready_usd/.thumbs/256x256/sm_box.usd.png" {
		t.Fatalf("manifest package thumbnail = %q", assets[0].ThumbnailPath)
	}

	// Fallback root: the largest USD file wins, and the matching thumbnail is kept.
	if assets[1].USDPath != "crate_a02/simready_usd/payload.usd" {
		t.Fatalf("fallback root = %q, want payload.usd", assets[1].USDPath)
	}
	if assets[1].ThumbnailPath != "crate_a02/simready_usd/.thumbs/256x256/payload.usd.png" {
		t.Fatalf("fallback thumbnail = %q", assets[1].ThumbnailPath)
	}

	// Oversize thumbnail is dropped but the package stays.
	if assets[2].ThumbnailPath != "" {
		t.Fatalf("oversize thumbnail = %q, want empty", assets[2].ThumbnailPath)
	}
}

func TestScanSimReadyPackagesCapsGallery(t *testing.T) {
	var files []*types.File
	for i := 0; i < simreadyMaxAssets+5; i++ {
		base := "pkg" + string(rune('a'+i))
		files = append(files,
			fileAt(base+"/com.nvidia.simready.packaging.json", 10),
			fileAt(base+"/root.usd", 10),
		)
	}

	assets, total, err := scanSimReadyPackages(files, func(string) (string, error) { return "", errNotFoundForTest }, "repo")
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if total != simreadyMaxAssets+5 {
		t.Fatalf("total = %d, want %d", total, simreadyMaxAssets+5)
	}
	if len(assets) != simreadyMaxAssets {
		t.Fatalf("assets = %d, want %d", len(assets), simreadyMaxAssets)
	}
}

func TestScanSimReadyPackagesWithoutPackages(t *testing.T) {
	files := []*types.File{
		fileAt("README.md", 12),
		fileAt("data/train.parquet", 4000),
		fileAt("loose/model.usd", 400),
	}

	assets, total, err := scanSimReadyPackages(files, func(string) (string, error) { return "", errNotFoundForTest }, "repo")
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if total != 0 || len(assets) != 0 {
		t.Fatalf("assets = %d, total = %d, want empty", len(assets), total)
	}
}

// TestScanSimReadyPackagesRootPackageWithManifest verifies a packaging
// manifest in the repository root: paths are repository-relative without a
// "./" prefix, the manifest entry resolves against the git tree index, the
// thumbnail next to the root USD is found, and a nested package stays
// independent of the root one.
func TestScanSimReadyPackagesRootPackageWithManifest(t *testing.T) {
	files := []*types.File{
		fileAt("com.nvidia.simready.packaging.json", 500),
		fileAt(".metadata/com.nvidia.simready.root_usds.json", 90),
		fileAt("model.usd", 8000),
		fileAt(".thumbs/256x256/model.usd.png", 2048),
		// Nested package: must not be swallowed by the root package.
		fileAt("nested/com.nvidia.simready.packaging.json", 500),
		fileAt("nested/payload.usd", 9000),
	}
	manifests := map[string]string{
		".metadata/com.nvidia.simready.root_usds.json": `{"format_version":"1.0","entries":["model.usd"]}`,
	}
	readFile := func(path string) (string, error) {
		if content, ok := manifests[path]; ok {
			return content, nil
		}
		return "", errNotFoundForTest
	}

	assets, total, err := scanSimReadyPackages(files, readFile, "simready-dataset")
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if total != 2 || len(assets) != 2 {
		t.Fatalf("assets = %d, total = %d, want 2", len(assets), total)
	}

	// Sorted by name: nested, simready-dataset.
	if assets[0].Name != "nested" || assets[0].USDPath != "nested/payload.usd" {
		t.Fatalf("unexpected nested asset: %+v", assets[0])
	}
	root := assets[1]
	if root.Name != "simready-dataset" {
		t.Fatalf("root package name = %q, want repository name", root.Name)
	}
	// The manifest entry wins over the larger USD under the nested package.
	if root.USDPath != "model.usd" {
		t.Fatalf("root package usd path = %q, want model.usd", root.USDPath)
	}
	if root.ThumbnailPath != ".thumbs/256x256/model.usd.png" {
		t.Fatalf("root package thumbnail = %q, want .thumbs/256x256/model.usd.png", root.ThumbnailPath)
	}
}

// TestScanSimReadyPackagesRootPackageFallback verifies the fallback scope of
// a repository-root package without .metadata covers the whole repository.
func TestScanSimReadyPackagesRootPackageFallback(t *testing.T) {
	files := []*types.File{
		fileAt("com.nvidia.simready.packaging.json", 500),
		fileAt("model.usd", 100),
		fileAt("sub/payload.usd", 900),
	}

	assets, total, err := scanSimReadyPackages(files, func(string) (string, error) {
		return "", errNotFoundForTest
	}, "simready-dataset")
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if total != 1 || len(assets) != 1 {
		t.Fatalf("assets = %d, total = %d, want 1", len(assets), total)
	}
	// Root-package fallback scans the whole repository: the largest USD wins.
	if assets[0].Name != "simready-dataset" {
		t.Fatalf("root package name = %q, want repository name", assets[0].Name)
	}
	if assets[0].USDPath != "sub/payload.usd" {
		t.Fatalf("root package fallback root = %q, want sub/payload.usd", assets[0].USDPath)
	}
	if assets[0].ThumbnailPath != "" {
		t.Fatalf("root package thumbnail = %q, want empty", assets[0].ThumbnailPath)
	}
}

// TestSimReadyCacheEvictsExpiredAndCapsSize verifies the cache drops expired
// entries on read and on write and never grows beyond its capacity bound.
func TestSimReadyCacheEvictsExpiredAndCapsSize(t *testing.T) {
	c := newSimReadyCache(2)
	base := time.Now()
	respA := &types.SimReadyAssetsResp{PackageCount: 1}
	respB := &types.SimReadyAssetsResp{PackageCount: 2}
	respC := &types.SimReadyAssetsResp{PackageCount: 3}

	// Miss on an absent key.
	_, ok := c.get("a", base)
	require.False(t, ok)

	// Hit within the TTL.
	c.set("a", respA, base)
	got, ok := c.get("a", base.Add(time.Minute))
	require.True(t, ok)
	require.Same(t, respA, got)

	// An expired read is a miss and drops the entry instead of leaving it
	// behind for a later overwrite.
	_, ok = c.get("a", base.Add(simreadyCacheTTL).Add(time.Second))
	require.False(t, ok)
	require.Empty(t, c.entries)

	// Writes purge expired entries and keep live ones.
	c.set("a", respA, base)
	c.set("b", respB, base.Add(2*time.Minute))
	c.set("c", respC, base.Add(6*time.Minute))
	_, ok = c.get("a", base.Add(6*time.Minute))
	require.False(t, ok)
	_, ok = c.get("b", base.Add(6*time.Minute))
	require.True(t, ok)
	_, ok = c.get("c", base.Add(6*time.Minute))
	require.True(t, ok)

	// Writing beyond the capacity evicts the soonest-to-expire entry.
	c.set("d", respA, base.Add(6*time.Minute))
	_, ok = c.get("b", base.Add(6*time.Minute))
	require.False(t, ok)
	_, ok = c.get("c", base.Add(6*time.Minute))
	require.True(t, ok)
	_, ok = c.get("d", base.Add(6*time.Minute))
	require.True(t, ok)
	require.Len(t, c.entries, 2)
}

// TestRepoComponent_SimReadyAssetsRepoNotFound verifies a missing database
// repository is normalized to the not-found error the handler maps to 404.
func TestRepoComponent_SimReadyAssetsRepoNotFound(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRepoComponent(ctx, t)
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.DatasetRepo, "ns", "missing").Return(
		nil, fmt.Errorf("wrapped database error: %w", errorx.ErrDatabaseNoRows),
	)

	_, err := rc.SimReadyAssets(ctx, &types.SimReadyAssetsReq{Namespace: "ns", Name: "missing", RepoType: types.DatasetRepo})

	require.ErrorIs(t, err, errorx.ErrNotFound)
}

// TestRepoComponent_SimReadyAssetsRepoStoreError verifies storage failures
// other than not-found keep their 5xx semantics.
func TestRepoComponent_SimReadyAssetsRepoStoreError(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRepoComponent(ctx, t)
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.DatasetRepo, "ns", "n").Return(
		nil, errors.New("database unavailable"),
	)

	_, err := rc.SimReadyAssets(ctx, &types.SimReadyAssetsReq{Namespace: "ns", Name: "n", RepoType: types.DatasetRepo})

	require.Error(t, err)
	require.NotErrorIs(t, err, errorx.ErrNotFound)
}

// TestScanSimReadyPackagesSkipsOversizeManifest verifies a root USD manifest
// larger than simreadyManifestMaxBytes is never fetched: the manifest read is
// gated by the git tree index, and the package falls back to its largest USD
// file like a package without a manifest.
func TestScanSimReadyPackagesSkipsOversizeManifest(t *testing.T) {
	files := []*types.File{
		fileAt("box_b08/com.nvidia.simready.packaging.json", 569),
		fileAt("box_b08/.metadata/com.nvidia.simready.root_usds.json", simreadyManifestMaxBytes+1),
		fileAt("box_b08/simready_usd/sm_box.usd", 26500),
		fileAt("box_b08/simready_usd/payload.usd", 9000),
	}

	readFile := func(path string) (string, error) {
		t.Errorf("readFile(%q) called, want the oversize manifest skipped", path)
		return "", errNotFoundForTest
	}

	assets, total, err := scanSimReadyPackages(files, readFile, "repo")
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, assets, 1)
	require.Equal(t, "box_b08", assets[0].Name)
	// The oversize manifest is unusable, so the package previews its
	// largest USD file.
	require.Equal(t, "box_b08/simready_usd/sm_box.usd", assets[0].USDPath)
}

// simReadyTestRepoSeq keeps component tests' cache keys unique across
// repeated runs in one process (-count > 1): the scan cache and flight
// state are package-level and would otherwise serve stale entries.
var simReadyTestRepoSeq atomic.Int64

func uniqueSimReadyRepoName(base string) string {
	return fmt.Sprintf("%s-%d", base, simReadyTestRepoSeq.Add(1))
}

// TestRepoComponent_SimReadyAssetsManifestReadCap verifies the raw manifest
// read carries the hard MaxFileSize cap, so gitaly refuses to transfer a blob
// larger than the cap even when the tree index is stale.
func TestRepoComponent_SimReadyAssetsManifestReadCap(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRepoComponent(ctx, t)
	repoName := uniqueSimReadyRepoName("manifest-cap")
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.DatasetRepo, "ns", repoName).Return(
		&database.Repository{ID: 401, DefaultBranch: "main"}, nil,
	)
	rc.mocks.gitServer.EXPECT().GetTree(mock.Anything, types.GetTreeRequest{
		Namespace: "ns",
		Name:      repoName,
		RepoType:  types.DatasetRepo,
		Ref:       "main",
		Recursive: true,
		Limit:     types.MaxFileTreeSize,
	}).Return(&types.GetRepoFileTreeResp{Files: []*types.File{
		fileAt("box_b08/com.nvidia.simready.packaging.json", 569),
		fileAt("box_b08/.metadata/com.nvidia.simready.root_usds.json", 104),
		fileAt("box_b08/simready_usd/sm_box.usd", 26500),
	}}, nil)
	rc.mocks.gitServer.EXPECT().GetRepoFileRaw(mock.Anything, gitserver.GetRepoInfoByPathReq{
		Namespace:   "ns",
		Name:        repoName,
		Ref:         "main",
		Path:        "box_b08/.metadata/com.nvidia.simready.root_usds.json",
		RepoType:    types.DatasetRepo,
		MaxFileSize: simreadyManifestMaxBytes,
	}).Return(`{"entries":["simready_usd/sm_box.usd"]}`, nil)

	resp, err := rc.SimReadyAssets(ctx, &types.SimReadyAssetsReq{
		Namespace: "ns",
		Name:      repoName,
		RepoType:  types.DatasetRepo,
	})

	require.NoError(t, err)
	require.Equal(t, 1, resp.PackageCount)
	require.Equal(t, "box_b08/simready_usd/sm_box.usd", resp.Assets[0].USDPath)
}

// TestRepoComponent_SimReadyAssetsSkipsOversizeManifest verifies the preview
// scan never fetches an oversize manifest: no GetRepoFileRaw call is made for
// it, and the package falls back to its largest USD file.
func TestRepoComponent_SimReadyAssetsSkipsOversizeManifest(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRepoComponent(ctx, t)
	repoName := uniqueSimReadyRepoName("oversize-manifest")
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.DatasetRepo, "ns", repoName).Return(
		&database.Repository{ID: 402, DefaultBranch: "main"}, nil,
	)
	rc.mocks.gitServer.EXPECT().GetTree(mock.Anything, types.GetTreeRequest{
		Namespace: "ns",
		Name:      repoName,
		RepoType:  types.DatasetRepo,
		Ref:       "main",
		Recursive: true,
		Limit:     types.MaxFileTreeSize,
	}).Return(&types.GetRepoFileTreeResp{Files: []*types.File{
		fileAt("box_b08/com.nvidia.simready.packaging.json", 569),
		fileAt("box_b08/.metadata/com.nvidia.simready.root_usds.json", simreadyManifestMaxBytes+1),
		fileAt("box_b08/simready_usd/sm_box.usd", 26500),
		fileAt("box_b08/simready_usd/payload.usd", 9000),
	}}, nil)
	// Maybe() keeps the unused expectation from failing teardown; the Run
	// callback asserts the oversize manifest is never fetched — any
	// GetRepoFileRaw call fails this test.
	rc.mocks.gitServer.EXPECT().GetRepoFileRaw(mock.Anything, mock.Anything).
		Run(func(_ context.Context, req gitserver.GetRepoInfoByPathReq) {
			t.Errorf("GetRepoFileRaw called for %q, want the oversize manifest skipped", req.Path)
		}).
		Return("", errNotFoundForTest).Maybe()

	resp, err := rc.SimReadyAssets(ctx, &types.SimReadyAssetsReq{
		Namespace: "ns",
		Name:      repoName,
		RepoType:  types.DatasetRepo,
	})

	require.NoError(t, err)
	require.Equal(t, 1, resp.PackageCount)
	require.Equal(t, "box_b08/simready_usd/sm_box.usd", resp.Assets[0].USDPath)
}

// TestRepoComponent_SimReadyAssetsMergesConcurrentColdScans verifies that
// concurrent cold-cache requests for the same repository and ref share one
// in-flight scan: the git tree is walked once and the manifest read once,
// and every requester receives the same shared result. A request after the
// shared scan serves from the cache without rescanning.
func TestRepoComponent_SimReadyAssetsMergesConcurrentColdScans(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRepoComponent(ctx, t)
	const requesters = 8
	repoName := uniqueSimReadyRepoName("cold-scan")

	// Every requester resolves the repository, and the follow-up request
	// that proves the shared result was cached does too.
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.DatasetRepo, "ns", repoName).Return(
		&database.Repository{ID: 403, DefaultBranch: "main"}, nil,
	).Times(requesters + 1)

	// The tree walk blocks until all requesters have been launched, so the
	// scan cannot complete before they overlap the cold-cache window.
	release := make(chan struct{})
	var launched sync.WaitGroup
	launched.Add(requesters)
	var completed sync.WaitGroup
	completed.Add(requesters)

	rc.mocks.gitServer.EXPECT().GetTree(mock.Anything, types.GetTreeRequest{
		Namespace: "ns",
		Name:      repoName,
		RepoType:  types.DatasetRepo,
		Ref:       "main",
		Recursive: true,
		Limit:     types.MaxFileTreeSize,
	}).Run(func(_ context.Context, _ types.GetTreeRequest) {
		launched.Wait()
		<-release
	}).Return(&types.GetRepoFileTreeResp{Files: []*types.File{
		fileAt("box_b08/com.nvidia.simready.packaging.json", 569),
		fileAt("box_b08/.metadata/com.nvidia.simready.root_usds.json", 104),
		fileAt("box_b08/simready_usd/sm_box.usd", 26500),
	}}, nil)
	rc.mocks.gitServer.EXPECT().GetRepoFileRaw(mock.Anything, gitserver.GetRepoInfoByPathReq{
		Namespace:   "ns",
		Name:        repoName,
		Ref:         "main",
		Path:        "box_b08/.metadata/com.nvidia.simready.root_usds.json",
		RepoType:    types.DatasetRepo,
		MaxFileSize: simreadyManifestMaxBytes,
	}).Return(`{"entries":["simready_usd/sm_box.usd"]}`, nil)

	results := make([]*types.SimReadyAssetsResp, requesters)
	errs := make([]error, requesters)
	for i := 0; i < requesters; i++ {
		go func(i int) {
			defer completed.Done()
			// Mark launch before the call: the in-flight scan gates on
			// every requester having started, not having returned.
			launched.Done()
			resp, err := rc.SimReadyAssets(ctx, &types.SimReadyAssetsReq{
				Namespace: "ns",
				Name:      repoName,
				RepoType:  types.DatasetRepo,
			})
			results[i], errs[i] = resp, err
		}(i)
	}

	launched.Wait()
	// Let the requesters reach the in-flight scan before releasing the
	// tree walk. Timing only chooses whether a requester joins the flight
	// or reads the cache the leader wrote; both paths scan exactly once.
	time.Sleep(100 * time.Millisecond)
	close(release)
	completed.Wait()

	for i := 0; i < requesters; i++ {
		require.NoError(t, errs[i])
		require.Same(t, results[0], results[i])
	}
	require.Equal(t, 1, results[0].PackageCount)
	require.Equal(t, "box_b08/simready_usd/sm_box.usd", results[0].Assets[0].USDPath)

	// The follow-up request is served from the cache without a rescan.
	cached, err := rc.SimReadyAssets(ctx, &types.SimReadyAssetsReq{
		Namespace: "ns",
		Name:      repoName,
		RepoType:  types.DatasetRepo,
	})
	require.NoError(t, err)
	require.Same(t, results[0], cached)

	rc.mocks.gitServer.AssertNumberOfCalls(t, "GetTree", 1)
	rc.mocks.gitServer.AssertNumberOfCalls(t, "GetRepoFileRaw", 1)
}

var errNotFoundForTest = &notFoundErrorForTest{}

type notFoundErrorForTest struct{}

func (*notFoundErrorForTest) Error() string { return "file not found" }
