package database

import "time"

// ServingCounters are the additive per-day counters of how requests to a
// served model went; edge applications and gateway models both keep them.
type ServingCounters struct {
	Requests         int64 `bun:",notnull" json:"requests"`
	Failed           int64 `bun:",notnull" json:"failed"`
	PromptTokens     int64 `bun:",notnull" json:"prompt_tokens"`
	CompletionTokens int64 `bun:",notnull" json:"completion_tokens"`
	TTFTCount        int64 `bun:"ttft_count,notnull" json:"ttft_count"`
	TTFTMsSum        int64 `bun:"ttft_ms_sum,notnull" json:"ttft_ms_sum"`
	TTFTLe500        int64 `bun:"ttft_le_500,notnull" json:"ttft_le_500"`
	TTFTLe1000       int64 `bun:"ttft_le_1000,notnull" json:"ttft_le_1000"`
	TTFTLe2000       int64 `bun:"ttft_le_2000,notnull" json:"ttft_le_2000"`
	TTFTLe5000       int64 `bun:"ttft_le_5000,notnull" json:"ttft_le_5000"`
	TTFTGt5000       int64 `bun:"ttft_gt_5000,notnull" json:"ttft_gt_5000"`
	LatencyMsSum     int64 `bun:",notnull" json:"latency_ms_sum"`
	GenMsSum         int64 `bun:",notnull" json:"gen_ms_sum"`
	GenTokens        int64 `bun:",notnull" json:"gen_tokens"`
}

// Add adds other's counters to c.
func (c *ServingCounters) Add(other ServingCounters) {
	c.Requests += other.Requests
	c.Failed += other.Failed
	c.PromptTokens += other.PromptTokens
	c.CompletionTokens += other.CompletionTokens
	c.TTFTCount += other.TTFTCount
	c.TTFTMsSum += other.TTFTMsSum
	c.TTFTLe500 += other.TTFTLe500
	c.TTFTLe1000 += other.TTFTLe1000
	c.TTFTLe2000 += other.TTFTLe2000
	c.TTFTLe5000 += other.TTFTLe5000
	c.TTFTGt5000 += other.TTFTGt5000
	c.LatencyMsSum += other.LatencyMsSum
	c.GenMsSum += other.GenMsSum
	c.GenTokens += other.GenTokens
}

// ServingStatTotals is the sum of daily serving counters over a window, for
// one edge application or one gateway model.
type ServingStatTotals struct {
	ApplicationID int64 `bun:"application_id"`
	LLMConfigID   int64 `bun:"llm_config_id"`
	Days          int64 `bun:"days"`
	// FirstDay is the earliest day in the window with counters; uptime is
	// measured from it, so a model that started mid-window is not counted
	// offline before it existed.
	FirstDay time.Time `bun:"first_day"`
	ServingCounters
	OnlineSeconds int64 `bun:"online_seconds"`
	// Nodes is how many edge nodes served the application (1 for models).
	Nodes     int64     `bun:"nodes"`
	UpdatedAt time.Time `bun:"updated_at"`
}

// servingCounterColumns are the counter columns added up on conflict.
var servingCounterColumns = []string{
	"requests", "failed", "prompt_tokens", "completion_tokens",
	"ttft_count", "ttft_ms_sum", "ttft_le_500", "ttft_le_1000", "ttft_le_2000", "ttft_le_5000", "ttft_gt_5000",
	"latency_ms_sum", "gen_ms_sum", "gen_tokens",
}

// servingCounterSums selects the summed counters of rows aliased "s".
const servingCounterSums = `COUNT(DISTINCT s.day) AS days, MIN(s.day) AS first_day,
	SUM(s.requests) AS requests, SUM(s.failed) AS failed,
	SUM(s.prompt_tokens) AS prompt_tokens, SUM(s.completion_tokens) AS completion_tokens,
	SUM(s.ttft_count) AS ttft_count, SUM(s.ttft_ms_sum) AS ttft_ms_sum,
	SUM(s.ttft_le_500) AS ttft_le_500, SUM(s.ttft_le_1000) AS ttft_le_1000, SUM(s.ttft_le_2000) AS ttft_le_2000,
	SUM(s.ttft_le_5000) AS ttft_le_5000, SUM(s.ttft_gt_5000) AS ttft_gt_5000,
	SUM(s.latency_ms_sum) AS latency_ms_sum, SUM(s.gen_ms_sum) AS gen_ms_sum, SUM(s.gen_tokens) AS gen_tokens,
	MAX(s.updated_at) AS updated_at`
