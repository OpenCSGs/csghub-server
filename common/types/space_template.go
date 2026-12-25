package types

import "time"

type SpaceTemplateReq struct {
	Type        string `json:"type" binding:"required"`
	Name        string `json:"name" binding:"required"`
	ShowName    string `json:"show_name" binding:"required"`
	Enable      bool   `json:"enable"`
	Path        string `json:"path" binding:"required"`
	DevMode     bool   `json:"dev_mode"`
	Port        int    `json:"port"`
	Secrets     string `json:"secrets"`
	Variables   string `json:"variables"`
	Description string `json:"description"`
}

type UpdateSpaceTemplateReq struct {
	ID          int64   `json:"-"`
	Type        *string `json:"type"`
	Name        *string `json:"name"`
	ShowName    *string `json:"show_name"`
	Enable      *bool   `json:"enable"`
	Path        *string `json:"path"`
	DevMode     *bool   `json:"dev_mode"`
	Port        *int    `json:"port"`
	Secrets     *string `json:"secrets"`
	Variables   *string `json:"variables"`
	Description *string `json:"description"`
}

// SpaceTemplateResp is the public response DTO for listing enabled space templates by type.
// It intentionally omits Secrets so template-level secrets are never serialized on public routes.
type SpaceTemplateResp struct {
	ID          int64     `json:"id"`
	Type        string    `json:"type"`
	Name        string    `json:"name"`
	ShowName    string    `json:"show_name"`
	Enable      bool      `json:"enable"`
	Path        string    `json:"path"`
	DevMode     bool      `json:"dev_mode"`
	Port        int       `json:"port"`
	Variables   string    `json:"variables"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}
