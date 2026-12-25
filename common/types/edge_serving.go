package types

import "time"

// Edge serving lets a CSGLite node serve its local models through the AI
// gateway. The node keeps an outbound tunnel open to the gateway, so it needs
// no public address; every model must be approved before it is served.

// EdgeNodeStatus is the tunnel state of an edge node.
type EdgeNodeStatus string

const (
	EdgeNodeOnline  EdgeNodeStatus = "online"
	EdgeNodeOffline EdgeNodeStatus = "offline"
)

// Edge runtime states of an application's model on its node. Sleeping is
// in service: the model is not in memory and its first request loads it.
// Busy is a loaded model carrying more than half of its concurrency limit.
const (
	EdgeRuntimeBusy        = "busy"
	EdgeRuntimeLoaded      = "loaded"
	EdgeRuntimeLoading     = "loading"
	EdgeRuntimeSleeping    = "sleeping"
	EdgeRuntimeUnavailable = "unavailable"
	EdgeRuntimeOffline     = "offline"
)

// EdgeApplicationStatus is the review state of an edge serving application.
type EdgeApplicationStatus string

const (
	EdgeApplicationPending   EdgeApplicationStatus = "pending"
	EdgeApplicationApproved  EdgeApplicationStatus = "approved"
	EdgeApplicationRejected  EdgeApplicationStatus = "rejected"
	EdgeApplicationSuspended EdgeApplicationStatus = "suspended"
	EdgeApplicationRevoked   EdgeApplicationStatus = "revoked"
	EdgeApplicationWithdrawn EdgeApplicationStatus = "withdrawn"
)

// EdgeReviewAction is an administrator decision on an application.
type EdgeReviewAction string

const (
	EdgeReviewApprove EdgeReviewAction = "approve"
	EdgeReviewReject  EdgeReviewAction = "reject"
	EdgeReviewSuspend EdgeReviewAction = "suspend"
	EdgeReviewResume  EdgeReviewAction = "resume"
	EdgeReviewRevoke  EdgeReviewAction = "revoke"
)

// EdgeServingProvider is the provider of every model config and upstream
// served by edge nodes. Content capture (LLM logs, trace content) is off
// for it: a remote caller's prompt is never retained by the platform.
const EdgeServingProvider = "csglite"

// EdgePriceUnit is the token count one application price applies to: prices
// are in cents per million tokens.
const EdgePriceUnit = 1_000_000

// RegisterEdgeNodeReq registers (or re-registers) a CSGLite node for the
// current user. Re-registering rotates the node token.
type RegisterEdgeNodeReq struct {
	NodeUUID    string         `json:"node_uuid" binding:"required"`
	Name        string         `json:"name"`
	Hostname    string         `json:"hostname"`
	OS          string         `json:"os"`
	Arch        string         `json:"arch"`
	LiteVersion string         `json:"lite_version"`
	Hardware    map[string]any `json:"hardware,omitempty"`
	CurrentUser string         `json:"-"`
	UserUUID    string         `json:"-"`
}

// RegisterEdgeNodeResp returns the node token once; only its hash is kept.
type RegisterEdgeNodeResp struct {
	Node  EdgeNode `json:"node"`
	Token string   `json:"token"`
}

// EdgeNode is the API view of an edge node.
type EdgeNode struct {
	ID             int64          `json:"id"`
	NodeUUID       string         `json:"node_uuid"`
	OwnerUUID      string         `json:"owner_uuid,omitempty"`
	OwnerUsername  string         `json:"owner_username"`
	Name           string         `json:"name"`
	Hostname       string         `json:"hostname"`
	OS             string         `json:"os"`
	Arch           string         `json:"arch"`
	LiteVersion    string         `json:"lite_version"`
	Hardware       map[string]any `json:"hardware,omitempty"`
	Status         EdgeNodeStatus `json:"status"`
	Disabled       bool           `json:"disabled"`
	DisabledReason string         `json:"disabled_reason,omitempty"`
	LastSeenAt     *time.Time     `json:"last_seen_at,omitempty"`
	LastOnlineAt   *time.Time     `json:"last_online_at,omitempty"`
	LastOfflineAt  *time.Time     `json:"last_offline_at,omitempty"`
	// Live is the tunnel state reported by the relay holding the node,
	// present only while the node is connected.
	Live      *EdgeNodeLive `json:"live,omitempty"`
	CreatedAt time.Time     `json:"created_at"`
}

// EdgeNodeLive is the latest heartbeat of a connected node.
type EdgeNodeLive struct {
	RelayAddr      string              `json:"relay_addr"`
	RTTMillis      int64               `json:"rtt_ms"`
	ActiveRequests int                 `json:"active_requests"`
	ReadyModels    []string            `json:"ready_models"`
	ModelProtocols map[string][]string `json:"model_protocols,omitempty"`
	// ModelStates maps each ready model to loaded, loading or sleeping (in
	// service, but loaded only by its first request).
	ModelStates map[string]string `json:"model_states,omitempty"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// SubmitEdgeApplicationReq asks to serve one local model of a node.
type SubmitEdgeApplicationReq struct {
	NodeUUID string `json:"node_uuid" binding:"required"`
	// ModelName is the public name under the owner's namespace: the gateway
	// model ID becomes "<owner>/<model_name>".
	ModelName string `json:"model_name" binding:"required"`
	// LocalModelID is the model ID the node's own API serves.
	LocalModelID  string `json:"local_model_id" binding:"required"`
	FileSHA256    string `json:"file_sha256"`
	Quantization  string `json:"quantization"`
	ContextLength int    `json:"context_length"`
	Description   string `json:"description"`
	// InferenceProtocols contains Lite paths relative to /v1. Omit for legacy chat nodes.
	InferenceProtocols []string `json:"inference_protocols,omitempty"`
	// MediaPrice is in cents per generated image, audio result, or realtime transcription session.
	MediaPrice int64 `json:"media_price,omitempty"`
	// Prices are in cents per million tokens (EdgePriceUnit).
	PromptPrice     int64  `json:"prompt_price"`
	CompletionPrice int64  `json:"completion_price"`
	MaxConcurrency  int    `json:"max_concurrency"`
	CurrentUser     string `json:"-"`
	UserUUID        string `json:"-"`
}

// EdgeApplication is the API view of an edge serving application.
type EdgeApplication struct {
	ID                 int64                 `json:"id"`
	NodeID             int64                 `json:"node_id"`
	NodeUUID           string                `json:"node_uuid"`
	NodeName           string                `json:"node_name"`
	OwnerUsername      string                `json:"owner_username"`
	ModelName          string                `json:"model_name"`
	PublicModelID      string                `json:"public_model_id"`
	LocalModelID       string                `json:"local_model_id"`
	FileSHA256         string                `json:"file_sha256"`
	Quantization       string                `json:"quantization"`
	ContextLength      int                   `json:"context_length"`
	Description        string                `json:"description"`
	InferenceProtocols []string              `json:"inference_protocols,omitempty"`
	MediaPrice         int64                 `json:"media_price"`
	PromptPrice        int64                 `json:"prompt_price"`
	CompletionPrice    int64                 `json:"completion_price"`
	Currency           string                `json:"currency"`
	MaxConcurrency     int                   `json:"max_concurrency"`
	Status             EdgeApplicationStatus `json:"status"`
	CommissionRate     float64               `json:"commission_rate"`
	ReviewerUsername   string                `json:"reviewer_username,omitempty"`
	ReviewMsg          string                `json:"review_msg,omitempty"`
	ReviewedAt         *time.Time            `json:"reviewed_at,omitempty"`
	Precheck           *EdgePrecheck         `json:"precheck,omitempty"`
	NodeStatus         EdgeNodeStatus        `json:"node_status"`
	// ModelState is the node's live state of this model (loaded, loading or
	// sleeping); empty while the node is offline.
	ModelState string `json:"model_state,omitempty"`
	// Stats summarises how the application served over the last
	// EdgeStatsWindowDays days; nil before it served or was online.
	Stats     *EdgeServingStats `json:"stats,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// EdgeUsageInput identifies a metering event and the units served by its Edge upstream.
type EdgeUsageInput struct {
	EventUUID        string
	CallerUUID       string
	UpstreamID       int64
	PromptTokens     int64
	CompletionTokens int64
	// MediaUnits is present for a count-based media event, including zero units.
	MediaUnits *int64
}

// EdgeStatsWindowDays is the window edge serving statistics summarise.
const EdgeStatsWindowDays = 7

// EdgeServingStats summarises how an edge application served.
type EdgeServingStats = ServingStats

// ServingStats summarises how a model served over a window, for owners to
// tune their nodes and for callers to choose between models.
type ServingStats struct {
	WindowDays int   `json:"window_days"`
	Requests   int64 `json:"requests"`
	Failed     int64 `json:"failed"`
	// SuccessRate is the share of requests that succeeded (0-1); 0 when no
	// request was served.
	SuccessRate float64 `json:"success_rate"`
	// AvgTTFTMs is the mean time to first token of streaming requests.
	AvgTTFTMs int64 `json:"avg_ttft_ms"`
	// P50TTFTMs / P90TTFTMs are bucket upper bounds (500, 1000, 2000, 5000;
	// -1 above 5000 ms) holding the median / 90th percentile request.
	P50TTFTMs int64 `json:"p50_ttft_ms"`
	P90TTFTMs int64 `json:"p90_ttft_ms"`
	// AvgLatencyMs is the mean total latency of successful requests.
	AvgLatencyMs int64 `json:"avg_latency_ms"`
	// TokensPerSecond is the decode speed: completion tokens over the time
	// spent generating them, across streaming requests.
	TokensPerSecond float64 `json:"tokens_per_second"`
	OnlineSeconds   int64   `json:"online_seconds"`
	// UptimeRatio is online time over the window (0-1).
	UptimeRatio float64   `json:"uptime_ratio"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// EdgePrecheck is the automatic check run when an application is filed, for
// the reviewer to read.
type EdgePrecheck struct {
	NodeOnline     bool      `json:"node_online"`
	ModelReady     bool      `json:"model_ready"`
	NameAvailable  bool      `json:"name_available"`
	PriceValid     bool      `json:"price_valid"`
	SessionsLast7d int       `json:"sessions_last_7d"`
	CheckedAt      time.Time `json:"checked_at"`
}

// ReviewEdgeApplicationReq is an administrator decision.
type ReviewEdgeApplicationReq struct {
	ID        int64            `json:"-"`
	Action    EdgeReviewAction `json:"action" binding:"required"`
	ReviewMsg string           `json:"review_msg"`
	// CommissionRate overrides the platform default share of the
	// application's revenue on approval; nil keeps the default.
	CommissionRate *float64 `json:"commission_rate,omitempty"`
	CurrentUser    string   `json:"-"`
	UserUUID       string   `json:"-"`
}

// ListEdgeApplicationsReq filters application listings.
type ListEdgeApplicationsReq struct {
	Status    EdgeApplicationStatus `json:"status"`
	OwnerUUID string                `json:"-"`
	Per       int                   `json:"per"`
	Page      int                   `json:"page"`
}

// ListEdgeNodesReq filters node listings.
type ListEdgeNodesReq struct {
	Status    EdgeNodeStatus `json:"status"`
	OwnerUUID string         `json:"-"`
	Per       int            `json:"per"`
	Page      int            `json:"page"`
}

// EdgeEarningsReq selects one calendar month (UTC+8 business month) of
// earnings, formatted "2006-01".
type EdgeEarningsReq struct {
	Month     string `json:"month"`
	OwnerUUID string `json:"-"`
}

// EdgeEarningRow aggregates one application's usage in a month. Amounts are
// in cents.
type EdgeEarningRow struct {
	OwnerUUID        string  `json:"owner_uuid,omitempty"`
	OwnerUsername    string  `json:"owner_username"`
	ApplicationID    int64   `json:"application_id"`
	PublicModelID    string  `json:"public_model_id"`
	NodeUUID         string  `json:"node_uuid"`
	Requests         int64   `json:"requests"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	Amount           float64 `json:"amount"`
	OwnerEarning     float64 `json:"owner_earning"`
	PlatformEarning  float64 `json:"platform_earning"`
	Currency         string  `json:"currency"`
}

// EdgeEarnings is the month summary plus per-application rows.
type EdgeEarnings struct {
	Month            string           `json:"month"`
	Requests         int64            `json:"requests"`
	PromptTokens     int64            `json:"prompt_tokens"`
	CompletionTokens int64            `json:"completion_tokens"`
	Amount           float64          `json:"amount"`
	OwnerEarning     float64          `json:"owner_earning"`
	PlatformEarning  float64          `json:"platform_earning"`
	Currency         string           `json:"currency"`
	Rows             []EdgeEarningRow `json:"rows"`
}

// EdgeStatementStatus is where an owner's monthly statement stands.
type EdgeStatementStatus string

const (
	// EdgeStatementOpen is the current business month, still earning.
	EdgeStatementOpen EdgeStatementStatus = "open"
	// EdgeStatementUnsettled is a closed month the platform has not paid.
	EdgeStatementUnsettled EdgeStatementStatus = "unsettled"
	// EdgeStatementSettled is a closed month an administrator marked paid
	// (the transfer itself happens outside the platform).
	EdgeStatementSettled EdgeStatementStatus = "settled"
)

// EdgeSettlementStatus is the state of one settlement record. A revoked
// record is kept as history; the month is unsettled again.
type EdgeSettlementStatus string

const (
	EdgeSettlementActive  EdgeSettlementStatus = "settled"
	EdgeSettlementRevoked EdgeSettlementStatus = "revoked"
)

// EdgeStatement is one owner's bill for one business month (UTC+8). All
// amounts are whole cents rounded from the per-request records: Amount is
// what callers paid, OwnerAmount the owner's share and PlatformAmount the
// rest, so OwnerAmount + PlatformAmount == Amount.
type EdgeStatement struct {
	Month            string              `json:"month"`
	OwnerUUID        string              `json:"owner_uuid,omitempty"`
	OwnerUsername    string              `json:"owner_username"`
	Requests         int64               `json:"requests"`
	PromptTokens     int64               `json:"prompt_tokens"`
	CompletionTokens int64               `json:"completion_tokens"`
	Amount           int64               `json:"amount"`
	OwnerAmount      int64               `json:"owner_amount"`
	PlatformAmount   int64               `json:"platform_amount"`
	Currency         string              `json:"currency"`
	Status           EdgeStatementStatus `json:"status"`
	// Settlement is the active settlement of a settled month.
	Settlement *EdgeSettlement `json:"settlement,omitempty"`
	// PayeeNote is where the owner asked to be paid (administrators only).
	PayeeNote string `json:"payee_note,omitempty"`
}

// EdgeSettlement records that a month was paid to its owner, or that such
// a mark was revoked.
type EdgeSettlement struct {
	ID            int64  `json:"id"`
	Month         string `json:"month"`
	OwnerUsername string `json:"owner_username"`
	// OwnerAmount is the amount paid, frozen when the month was marked.
	OwnerAmount       int64                `json:"owner_amount"`
	Currency          string               `json:"currency"`
	Status            EdgeSettlementStatus `json:"status"`
	Reference         string               `json:"reference"`
	Note              string               `json:"note,omitempty"`
	SettledByUsername string               `json:"settled_by_username,omitempty"`
	SettledAt         time.Time            `json:"settled_at"`
	RevokedByUsername string               `json:"revoked_by_username,omitempty"`
	RevokedAt         *time.Time           `json:"revoked_at,omitempty"`
	RevokeReason      string               `json:"revoke_reason,omitempty"`
}

// EdgeBalance is an owner's earnings in whole cents, built from the monthly
// statements: Total == Settled + Unsettled + CurrentMonth.
type EdgeBalance struct {
	Total int64 `json:"total"`
	// Settled is what closed months marked paid add up to.
	Settled int64 `json:"settled"`
	// Unsettled is what closed months awaiting payment add up to.
	Unsettled int64 `json:"unsettled"`
	// CurrentMonth is the open month's earnings so far.
	CurrentMonth int64  `json:"current_month"`
	Month        string `json:"month"`
	Currency     string `json:"currency"`
}

// SettleEdgeStatementReq marks one owner's closed month paid.
type SettleEdgeStatementReq struct {
	OwnerUUID string `json:"owner_uuid" binding:"required"`
	Month     string `json:"month" binding:"required"`
	// Reference identifies the transfer (bank or payment platform number).
	Reference   string `json:"reference"`
	Note        string `json:"note"`
	CurrentUser string `json:"-"`
	UserUUID    string `json:"-"`
}

// RevokeEdgeSettlementReq takes back a settlement mark made in error.
type RevokeEdgeSettlementReq struct {
	ID          int64  `json:"-"`
	Reason      string `json:"reason"`
	CurrentUser string `json:"-"`
	UserUUID    string `json:"-"`
}

// ListEdgeStatementsReq selects administrator statements of one month.
type ListEdgeStatementsReq struct {
	Month  string              `json:"month"`
	Status EdgeStatementStatus `json:"status"`
	Per    int                 `json:"per"`
	Page   int                 `json:"page"`
}

// EdgePayee is where an owner wants to be paid.
type EdgePayee struct {
	PayeeNote string     `json:"payee_note"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// EdgeServingConfig is the platform settings administrators review against.
type EdgeServingConfig struct {
	CommissionRate float64 `json:"commission_rate"`
	Currency       string  `json:"currency"`
}
