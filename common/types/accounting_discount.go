package types

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DiscountStatus is the lifecycle of an account discount, mirroring the
// voucher lifecycle: a discount is pending before its validity window opens,
// active inside the window, expired after the window ends, and revoked by an
// administrator. At most one discount per namespace uuid may be active at any
// time (partial unique index on target_uuid in account_discounts); in
// addition, the validity windows of all pending and active discounts of one
// namespace must not overlap, so at any instant at most one discount is
// effective. The non-overlap rule is enforced by the discount store on create
// and update.
type DiscountStatus string

const (
	DiscountStatusPending DiscountStatus = "pending"
	DiscountStatusActive  DiscountStatus = "active"
	DiscountStatusExpired DiscountStatus = "expired"
	DiscountStatusRevoked DiscountStatus = "revoked"
)

// DiscountEffectiveStatuses returns the statuses of a discount that may still
// become or already are effective: the single-effective-discount guarantee and
// the window non-overlap rule are scoped to pending and active rows.
//
// It returns a fresh slice on every call rather than exposing a package-level
// one, so a caller cannot append to or rewrite the shared value and change what
// every later query considers effective.
func DiscountEffectiveStatuses() []DiscountStatus {
	return []DiscountStatus{
		DiscountStatusPending,
		DiscountStatusActive,
	}
}

var (
	// ErrDiscountWindowInvalid reports a validity window whose start_at is
	// after its end_at or is not a positive Unix second value.
	ErrDiscountWindowInvalid = errors.New("invalid discount validity window")
	// ErrDiscountWindowOverlap reports a create or update whose validity
	// window overlaps the window of another pending or active discount of the
	// same namespace. Windows are inclusive on both ends: sharing any single
	// second counts as an overlap.
	ErrDiscountWindowOverlap = errors.New("discount validity window overlaps another pending or active discount")
	// ErrDiscountStatusInvalid reports a create request carrying a status other
	// than pending or active. A new discount cannot start as history: creating
	// an expired or revoked row would produce a discount that is silently
	// never applied.
	ErrDiscountStatusInvalid = errors.New("invalid discount status for creation")
	// ErrDiscountAmountInvalid reports a discount rate outside (0, 1] or a
	// negative cap amount.
	ErrDiscountAmountInvalid = errors.New("invalid discount rate or cap amount")
	// ErrDiscountEffectScopeInvalid reports an effect scope the billing path
	// cannot interpret: an unknown scenes mode, an any-mode rule that pins
	// values, an include-mode rule without values, or a pinned value that is
	// not a decimal SceneType.
	ErrDiscountEffectScopeInvalid = errors.New("invalid discount effect scope")
	// ErrDiscountNameExists reports a name already used by another discount;
	// names are unique across the whole table, history included.
	ErrDiscountNameExists = errors.New("discount name already exists")
	// ErrDiscountActiveExists reports a namespace that already holds an active
	// discount. A namespace may have at most one active discount.
	ErrDiscountActiveExists = errors.New("the namespace already has an active discount")
	// ErrDiscountNoConflict reports a discount code collision. It is a
	// transient condition of code generation, retried by the caller.
	ErrDiscountNoConflict = errors.New("discount code conflict")
	// ErrDiscountNotRevocable reports a revoke request for a discount that is
	// not pending or active. Expired and revoked rows hold no validity window
	// and are already history, so there is nothing left to revoke.
	ErrDiscountNotRevocable = errors.New("only a pending or active discount can be revoked")
)

// DiscountEffectScope describes the fee entries the unified discount applies
// to. Both dimensions follow the rule item vocabulary shared with voucher
// rules: mode any covers every fee entry, mode include restricts the discount
// to the listed values. Scenes restricts to SceneType decimal strings (e.g.
// "10" for model inference, "15" for serverless tokens); Models restricts to
// normalized model ids — the bare model identity VoucherModelID resolves from
// the gateway billing resource string (thirdparty://deepseek-v3,
// csghub://serverless/ns/model), the same vocabulary token voucher rules
// match, so one model id works in both admin surfaces. The Models dimension
// only applies to the gateway token scenes (15 and 16): deploy-based fee
// entries (space, finetune, evaluation) carry no model identity, so an
// include-mode Models rule never covers them — a discount that should also
// cover those keeps mode any and uses ModelRates for the per-model rates. The
// discount applies to a fee entry only when both dimensions match (see
// Covers). Further scope dimensions can be added as fields without breaking
// stored jsonb rows.
type DiscountEffectScope struct {
	Scenes RuleItem `json:"scenes"`
	Models RuleItem `json:"models"`
	// ModelRates overrides the discount-level rate per covered model; models
	// without an entry are charged at the discount-level rate. Empty means
	// every covered model uses the discount-level rate, which is what rows
	// stored before this dimension existed read back as.
	//
	// The tag deliberately has no omitempty: the API service decodes an update
	// request and the accounting client re-encodes the same type, so an empty
	// slice must survive that round trip as [] — the explicit "clear the pinned
	// rates" signal — while an absent field must stay null/nil ("keep"). With
	// omitempty both collapse to "absent" and a clear request silently keeps
	// the stored rates.
	ModelRates []ModelRate `json:"model_rates"`
}

// ModelRate pins the discount rate of one covered model. Rate uses the same
// convention as the discount-level rate — the multiplier applied to the
// regular fee — and is valid in (0,1): 0 would make the model free and 1
// charges the list price, so neither is a discount. Model is the normalized
// model id, the same vocabulary as the Models rule values.
type ModelRate struct {
	Model string  `json:"model"`
	Rate  float64 `json:"rate"`
}

// Validate reports whether the scope is well-formed and interpretable by the
// billing path. The transport binding tag on the field only checks that the
// struct is non-zero, which accepts an unknown mode, an include rule without
// values, and values that are not scenes, so the semantic check lives here for
// both the transport and the store to call.
//
// A pinned scene must parse as an integer because the rule item stores values
// as strings while SceneType is an integer; the billing path would otherwise
// only discover the mismatch when it tries to match a statement. A pinned
// model is a free string (the metering model id), so only non-emptiness and
// uniqueness are checked. A pinned model rate must target a model the scope
// covers: with an include Models rule, a rate for an unlisted model would be
// dead configuration that silently never applies.
func (s DiscountEffectScope) Validate() error {
	if err := s.Scenes.validateDiscountScenes(); err != nil {
		return err
	}
	if err := s.Models.validateDiscountModels(); err != nil {
		return err
	}
	return s.validateDiscountModelRates()
}

// ValidatePartial validates only the dimensions the scope actually provides,
// for update paths where an absent dimension means "keep the stored value" —
// the store merges the patch onto the persisted row and validates the merged
// result, so a partial scope must not be rejected for its absent dimensions.
// A rule that provides values without a mode is rejected instead of skipped:
// the store keeps the stored dimension when the mode is absent, so accepting
// it would return success while silently ignoring the caller's intent. The
// per-entry model rate checks run here; the cross-dimension subset rule needs
// the merged Models rule and therefore stays with the store.
func (s DiscountEffectScope) ValidatePartial() error {
	if err := s.Scenes.validatePartialRuleShape("scenes"); err != nil {
		return err
	}
	if err := s.Models.validatePartialRuleShape("models"); err != nil {
		return err
	}
	if s.Scenes.Mode != "" {
		if err := s.Scenes.validateDiscountScenes(); err != nil {
			return err
		}
	}
	if s.Models.Mode != "" {
		if err := s.Models.validateDiscountModels(); err != nil {
			return err
		}
	}
	if s.ModelRates != nil {
		return validateModelRateEntries(s.ModelRates)
	}
	return nil
}

// validatePartialRuleShape rejects an update rule that pins values without a
// mode: the merge treats an absent mode as "keep the stored dimension", so
// such a rule could never be applied and must not report success.
func (item RuleItem) validatePartialRuleShape(dimension string) error {
	if item.Mode == "" && len(item.Values) > 0 {
		return fmt.Errorf("%w: %s values require mode %q or %q",
			ErrDiscountEffectScopeInvalid, dimension, RuleItemTypeAny, RuleItemTypeInclude)
	}
	return nil
}

// Merge returns the scope with the patch's provided dimensions applied. A
// dimension the patch omits keeps its stored value — the zero mode for Scenes
// and Models, a nil ModelRates slice — so a client that does not know the
// newer dimensions cannot wipe them by omitting them. Clearing a dimension is
// explicit: Models with mode any, an empty ModelRates slice. A nil patch keeps
// the scope unchanged. The caller validates the merged result.
func (s DiscountEffectScope) Merge(patch *DiscountEffectScope) DiscountEffectScope {
	merged := s
	if patch == nil {
		return merged
	}
	if patch.Scenes.Mode != "" {
		merged.Scenes = patch.Scenes
	}
	if patch.Models.Mode != "" {
		merged.Models = patch.Models
	}
	if patch.ModelRates != nil {
		merged.ModelRates = patch.ModelRates
	}
	return merged
}

func (s DiscountEffectScope) validateDiscountModelRates() error {
	if err := validateModelRateEntries(s.ModelRates); err != nil {
		return err
	}

	if s.Models.Mode == RuleItemTypeInclude {
		allowed := make(map[string]struct{}, len(s.Models.Values))
		for _, raw := range s.Models.Values {
			allowed[strings.TrimSpace(raw)] = struct{}{}
		}
		for _, mr := range s.ModelRates {
			if _, covered := allowed[strings.TrimSpace(mr.Model)]; !covered {
				return fmt.Errorf("%w: model rate for %q is not covered by the models rule",
					ErrDiscountEffectScopeInvalid, mr.Model)
			}
		}
	}
	return nil
}

func validateModelRateEntries(rates []ModelRate) error {
	seen := make(map[string]struct{}, len(rates))
	for _, mr := range rates {
		model := strings.TrimSpace(mr.Model)
		if len(model) < 1 {
			return fmt.Errorf("%w: blank model rate entry", ErrDiscountEffectScopeInvalid)
		}
		if mr.Rate <= 0 || mr.Rate >= 1 {
			return fmt.Errorf("%w: model rate %v for %q must be in (0, 1)",
				ErrDiscountEffectScopeInvalid, mr.Rate, model)
		}
		if _, duplicated := seen[model]; duplicated {
			return fmt.Errorf("%w: duplicated model rate for %q", ErrDiscountEffectScopeInvalid, model)
		}
		seen[model] = struct{}{}
	}
	return nil
}

func (item RuleItem) validateDiscountScenes() error {
	switch item.Mode {
	case RuleItemTypeAny:
		if len(item.Values) > 0 {
			return fmt.Errorf("%w: scenes mode %q must not pin values",
				ErrDiscountEffectScopeInvalid, item.Mode)
		}
		return nil
	case RuleItemTypeInclude:
		if len(item.Values) < 1 {
			return fmt.Errorf("%w: scenes mode %q requires at least one scene",
				ErrDiscountEffectScopeInvalid, item.Mode)
		}
	default:
		return fmt.Errorf("%w: scenes mode %q must be %q or %q",
			ErrDiscountEffectScopeInvalid, item.Mode, RuleItemTypeAny, RuleItemTypeInclude)
	}

	seen := make(map[int]struct{}, len(item.Values))
	for _, raw := range item.Values {
		value := strings.TrimSpace(raw)
		if len(value) < 1 {
			return fmt.Errorf("%w: blank scene value", ErrDiscountEffectScopeInvalid)
		}
		scene, err := strconv.Atoi(value)
		if err != nil || scene < 0 {
			return fmt.Errorf("%w: scene %q must be a non-negative integer SceneType",
				ErrDiscountEffectScopeInvalid, raw)
		}
		if _, duplicated := seen[scene]; duplicated {
			return fmt.Errorf("%w: duplicated scene %q", ErrDiscountEffectScopeInvalid, raw)
		}
		seen[scene] = struct{}{}
	}
	return nil
}

// validateDiscountModels checks the Models dimension. An empty mode is the
// omitted dimension — callers created before Models existed send none — and is
// accepted as unrestricted, unlike the required Scenes mode.
func (item RuleItem) validateDiscountModels() error {
	switch item.Mode {
	case "", RuleItemTypeAny:
		if len(item.Values) > 0 {
			return fmt.Errorf("%w: models mode %q must not pin values",
				ErrDiscountEffectScopeInvalid, item.Mode)
		}
		return nil
	case RuleItemTypeInclude:
		if len(item.Values) < 1 {
			return fmt.Errorf("%w: models mode %q requires at least one model",
				ErrDiscountEffectScopeInvalid, item.Mode)
		}
	default:
		return fmt.Errorf("%w: models mode %q must be %q or %q, or omitted",
			ErrDiscountEffectScopeInvalid, item.Mode, RuleItemTypeAny, RuleItemTypeInclude)
	}

	seen := make(map[string]struct{}, len(item.Values))
	for _, raw := range item.Values {
		value := strings.TrimSpace(raw)
		if len(value) < 1 {
			return fmt.Errorf("%w: blank model value", ErrDiscountEffectScopeInvalid)
		}
		if _, duplicated := seen[value]; duplicated {
			return fmt.Errorf("%w: duplicated model %q", ErrDiscountEffectScopeInvalid, raw)
		}
		seen[value] = struct{}{}
	}
	return nil
}

// Covers reports whether the scope matches a fee entry identified by its
// scene and metering model id; both dimensions must match for the discount to
// apply. A dimension whose rule is not include-mode is unrestricted on that
// dimension: this is what makes a zero-value scope — and any row stored
// before a dimension existed — cover everything, and what keeps an unknown
// mode from silently narrowing an existing discount. A fee entry without a
// model id never matches an include-mode Models rule: an unattributable fee
// must not be discounted by a model-scoped discount.
func (s DiscountEffectScope) Covers(scene SceneType, model string) bool {
	return s.Scenes.coversDiscountScene(scene) && s.Models.coversDiscountModel(model)
}

func (item RuleItem) coversDiscountScene(scene SceneType) bool {
	if item.Mode != RuleItemTypeInclude {
		return true
	}
	for _, raw := range item.Values {
		if value, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && SceneType(value) == scene {
			return true
		}
	}
	return false
}

func (item RuleItem) coversDiscountModel(model string) bool {
	if item.Mode != RuleItemTypeInclude {
		return true
	}
	model = strings.TrimSpace(model)
	if len(model) < 1 {
		return false
	}
	for _, raw := range item.Values {
		if strings.TrimSpace(raw) == model {
			return true
		}
	}
	return false
}

// RateForModel resolves the effective discount rate for one covered model:
// the pinned per-model rate when ModelRates has an entry for it, the fallback
// (the discount-level rate) otherwise. Callers must check Covers first; this
// only decides the rate, never whether the discount applies. A blank model id
// matches no pinned entry, so it always resolves to the fallback.
func (s DiscountEffectScope) RateForModel(model string, fallback float64) float64 {
	model = strings.TrimSpace(model)
	for _, mr := range s.ModelRates {
		if strings.TrimSpace(mr.Model) == model {
			return mr.Rate
		}
	}
	return fallback
}

// CreateDiscountReq creates the unified discount of one user or organization
// namespace. Name is the administrator-defined discount name, unique across
// all discounts; the discount code No is generated by the store and never
// accepted from the request. Discount is the rate multiplier applied to every
// in-scope fee entry, e.g. 0.7 charges 70% of the regular price (30% off),
// matching the AccountPrice.Discount convention; the upper bound is exclusive,
// because a rate of 1 charges the list price and is not a discount. CapAmount
// limits the total discounted savings in cents (the unit of
// account_statements.value) and must be positive: every discount carries a
// cap, and once the accumulated savings reach it the discount stops applying. StartAt and EndAt
// bound the inclusive validity window as RFC 3339 timestamps: the handler
// normalizes them into the server time zone and the component stores them as
// Unix seconds, matching the token plan period window convention. The window
// must not overlap the window of another pending or active discount of the
// same namespace. By default the unified discount is mutually exclusive with
// the subscription price discount: when an effective unified discount covers a
// fee entry, the subscription discount does not apply to that entry. Set
// StackWithSubscription to keep both: the namespace rate is applied to the
// regular price first, then the subscription rate to the resulting amount, and
// the cap accumulates only the namespace-level savings.
type CreateDiscountReq struct {
	TargetUUID            string              `json:"target_uuid" binding:"required"`
	Name                  string              `json:"name" binding:"required"`
	Discount              float64             `json:"discount" binding:"required,gt=0,lt=1"`
	StackWithSubscription bool                `json:"stack_with_subscription"`
	CapAmount             float64             `json:"cap_amount" binding:"required,gt=0"`
	StartAt               time.Time           `json:"start_at" binding:"required"`
	EndAt                 time.Time           `json:"end_at" binding:"required"`
	EffectScope           DiscountEffectScope `json:"effect_scope" binding:"required"`
	Notes                 string              `json:"notes"`
	IssueUUID             string              `json:"-"`
	IssueName             string              `json:"-"`
}

// UpdateDiscountReq updates mutable fields of an existing discount. Nil
// fields keep their stored values; StartAt and EndAt are RFC 3339 timestamps
// (the handler normalizes them into the server time zone, the component stores
// Unix seconds). The two window ends must be supplied together, and the
// resulting window must not overlap another pending or active discount of the
// same namespace. The discount code No is immutable and not updatable.
//
// The rate and cap bounds mirror CreateDiscountReq: the rate must be in (0, 1)
// and the cap positive. The handler validates them; a caller that reaches the
// component without the transport must apply the same bounds itself.
type UpdateDiscountReq struct {
	Name                  *string              `json:"name" binding:"omitempty,min=1"`
	Discount              *float64             `json:"discount" binding:"omitempty,gt=0,lt=1"`
	StackWithSubscription *bool                `json:"stack_with_subscription"`
	CapAmount             *float64             `json:"cap_amount" binding:"omitempty,gt=0"`
	StartAt               *time.Time           `json:"start_at"`
	EndAt                 *time.Time           `json:"end_at"`
	EffectScope           *DiscountEffectScope `json:"effect_scope"`
	Notes                 *string              `json:"notes"`
	CurrentUser           string               `json:"-"` // operator passed to the internal accounting service
}

// DiscountFilter filters the administrator discount list. Search matches the
// discount code No, the discount Name and the target name, case-insensitively.
type DiscountFilter struct {
	TargetType  string         `json:"target_type" form:"target_type"`
	Status      DiscountStatus `json:"status" form:"status"`
	Search      string         `json:"search" form:"search"`
	Per         int            `json:"per" form:"per"`
	Page        int            `json:"page" form:"page"`
	CurrentUser string         `json:"-" form:"-"` // operator passed to the internal accounting service
}

// DiscountNamespaceFilter filters the discounts owned by one namespace.
type DiscountNamespaceFilter struct {
	CurrentUser string         `json:"-"`
	TargetUUID  string         `json:"-"`
	Status      DiscountStatus `json:"status" form:"status"`
	Per         int            `json:"per" form:"per"`
	Page        int            `json:"page" form:"page"`
}

// DiscountResp is the client-facing representation of one account discount.
// The component layer projects the stored row onto it so the persistence model
// never becomes the API contract: a column rename stays a store change, and the
// derived Exhausted flag is computed once here instead of by every caller.
type DiscountResp struct {
	ID                    int64               `json:"id"`
	No                    string              `json:"no"`
	Name                  string              `json:"name"`
	TargetType            string              `json:"target_type"`
	TargetUUID            string              `json:"target_uuid"`
	TargetName            string              `json:"target_name"`
	Discount              float64             `json:"discount"`
	StackWithSubscription bool                `json:"stack_with_subscription"`
	CapAmount             float64             `json:"cap_amount"`
	UsedAmount            float64             `json:"used_amount"`
	Exhausted             bool                `json:"exhausted"`
	StartAt               int64               `json:"start_at"`
	EndAt                 int64               `json:"end_at"`
	Status                DiscountStatus      `json:"status"`
	EffectScope           DiscountEffectScope `json:"effect_scope"`
	Notes                 string              `json:"notes"`
	IssueUUID             string              `json:"issue_uuid"`
	IssueName             string              `json:"issue_name"`
	CreatedAt             time.Time           `json:"created_at"`
	UpdatedAt             time.Time           `json:"updated_at"`
}
