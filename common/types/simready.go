package types

// SimReadyAssetsReq asks for the indexed SimReady packages of a dataset.
type SimReadyAssetsReq struct {
	Namespace   string
	Name        string
	Ref         string
	RepoType    RepositoryType
	CurrentUser string
}

// SimReadyAsset describes one SimReady package of a dataset repository.
type SimReadyAsset struct {
	// Package folder name, the leaf directory holding the packaging manifest.
	Name string `json:"name"`
	// Repository path of the package's root USD file, the preview entry point.
	USDPath string `json:"usd_path"`
	// Repository path of the package thumbnail under .thumbs/256x256.
	ThumbnailPath string `json:"thumbnail_path"`
}

// SimReadyAssetsResp is the payload served to the dataset page 3D assets card.
type SimReadyAssetsResp struct {
	// Total number of SimReady packages found in the repository.
	PackageCount int             `json:"package_count"`
	Assets       []SimReadyAsset `json:"assets"`
}
