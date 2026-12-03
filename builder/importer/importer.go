package importer

import "context"

type Importer interface {
	GetRepositoryPage(ctx context.Context, baseURL, accessToken, search string, page, per int) ([]Repository, error)
	ValidateInstance(ctx context.Context, baseURL, accessToken string) error
	GetProject(ctx context.Context, baseURL, accessToken, path string) (Repository, error)
	GetRepositoryList(ctx context.Context, baseURL, accessToken, search string, page, per int) ([]Repository, error)
	GetUser(ctx context.Context, baseURL, accessToken string) (*User, error)
}

type Repository struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	ImportUrl string `json:"import_url"`
	Private   bool   `json:"private"`
}

type User struct {
	Username string `json:"username"`
}
