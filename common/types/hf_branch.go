package types

// HFCreateBranchReq identifies a branch and its starting revision in a repository.
type HFCreateBranchReq struct {
	RepoType      RepositoryType
	Namespace     string
	Name          string
	CurrentUser   string
	Branch        string
	StartingPoint string
}
