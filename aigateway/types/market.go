package types

import (
	"time"

	commontypes "opencsg.com/csghub-server/common/types"
)

// API market sources: where a listed model is served from.
const (
	// MarketSourceCommercial is a third-party model API the platform resells.
	MarketSourceCommercial = "commercial"
	// MarketSourcePublicInference is a model the platform serves itself.
	MarketSourcePublicInference = "public_inference"
	// MarketSourceEdge is a model a CSGLite owner serves from their machine.
	MarketSourceEdge = "edge"
)

// API market sort orders.
const (
	MarketSortPopular = "popular"
	MarketSortPrice   = "price"
	MarketSortSpeed   = "speed"
	MarketSortTTFT    = "ttft"
	MarketSortUptime  = "uptime"
)

// MarketStatsWindowDays is the window the market's serving statistics cover.
const MarketStatsWindowDays = 7

// MarketModelsReq filters, orders and pages the API market.
type MarketModelsReq struct {
	Keyword string
	Source  string
	Task    string
	Sort    string
	Per     int
	Page    int
	Caller  *commontypes.GatewayWhitelistCaller
}

// MarketModel is one model API in the market: what it can do, what it
// costs and how it has been serving.
type MarketModel struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	OwnedBy string `json:"owned_by"`
	// Owner is the CSGLite user serving an edge model.
	Owner               string   `json:"owner,omitempty"`
	Task                string   `json:"task"`
	Tasks               []string `json:"tasks"`
	Description         string   `json:"description,omitempty"`
	ContextLength       int      `json:"context_length,omitempty"`
	Quantization        string   `json:"quantization,omitempty"`
	SupportFunctionCall bool     `json:"support_function_call,omitempty"`
	// RepoPath links the model to its CSGHub model repository, when it has
	// one; the market's detail page and playground live there.
	RepoPath string           `json:"repo_path,omitempty"`
	Pricing  *ModelScenePrice `json:"pricing,omitempty"`
	// ModelState is an edge model's live state on its node (loaded, loading,
	// sleeping, unavailable or offline); empty for other sources.
	ModelState string `json:"model_state,omitempty"`
	// OnlineSince starts the current continuous online period of an edge
	// model. It resets when its last ready tunnel disconnects or expires.
	OnlineSince *time.Time `json:"online_since,omitempty"`
	// Stats summarises the last MarketStatsWindowDays days; nil before the
	// model served or was online.
	Stats *commontypes.ServingStats `json:"stats,omitempty"`
}

// MarketModelList is one page of the market.
type MarketModelList struct {
	Data  []MarketModel `json:"data"`
	Total int           `json:"total"`
}
