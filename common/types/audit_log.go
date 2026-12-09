package types

import (
	"encoding/json"
	"time"

	"opencsg.com/csghub-server/common/types/enum"
)

type QueryAuditLogReq struct {
	StartDate   *time.Time `json:"start_date"`
	EndDate     *time.Time `json:"end_date"`
	UserName    string     `json:"user_name"`
	Token       string     `json:"token"`
	Action      string     `json:"action"`
	TableName   string     `json:"table_name"`
	AuthType    string     `json:"auth_type"`
	CurrentUser string     `json:"current_user"`
	Per         int        `json:"per"`
	Page        int        `json:"page"`
}

// AuditLog is the public audit event contract, independent of persistence models.
// Credentials and unrelated operator account details are intentionally absent.
type AuditLog struct {
	ID         int64            `json:"id"`
	TableName  string           `json:"table_name"`
	Action     enum.AuditAction `json:"action"`
	Operator   AuditLogOperator `json:"operator"`
	OperatorID string           `json:"operator_id"`
	Before     json.RawMessage  `json:"before"`
	After      json.RawMessage  `json:"after"`
	UserName   string           `json:"user_name"`
	IPAddress  string           `json:"ip_address"`
	AuthType   string           `json:"auth_type"`
	ResourceID string           `json:"resource_id"`
	CreatedAt  time.Time        `json:"created_at"`
	UpdatedAt  time.Time        `json:"updated_at"`
}

// AuditLogOperator contains only public identity fields used to identify an actor.
type AuditLogOperator struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	UUID     string `json:"uuid"`
	Avatar   string `json:"avatar"`
}
