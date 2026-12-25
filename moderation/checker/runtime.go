package checker

import (
	"context"
	"sync/atomic"

	"opencsg.com/csghub-server/builder/sensitive"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	st "opencsg.com/csghub-server/common/types/sensitive"
)

type policyState struct {
	scanModel types.ModelSafetyScan
	revision  int64
	checker   st.SensitiveChecker
	images    bool
	scenario  types.SensitiveScenario
}

var livePolicy atomic.Pointer[policyState]

// StartPolicy initializes the edition-specific checker at service startup.
var StartPolicy = func(_ context.Context, cfg *config.Config) error {
	if cfg.SensitiveCheck.Enable {
		Init(cfg)
	}
	return nil
}
var SupportsLivePolicy bool

// BootstrapPolicy materializes the first database-owned policy in editions
// that support database-managed moderation. CE keeps the deployment config.
var BootstrapPolicy = func(context.Context, *config.Config) (bool, error) { return false, nil }

// CurrentModelSafety returns the optional scanner from the same atomic
// snapshot as the checker chain. Editions without a provider return nil.
func CurrentModelSafety() types.ModelSafetyScan {
	if state := livePolicy.Load(); state != nil {
		return state.scanModel
	}
	return nil
}

func Initial(cfg *config.Config) st.SensitiveChecker {
	if state := livePolicy.Load(); state != nil {
		return state.checker
	}
	return sensitive.NewChainCheckerFromConfig(cfg)
}
func CurrentWithRevision(fallback st.SensitiveChecker) (st.SensitiveChecker, *int64) {
	if state := livePolicy.Load(); state != nil {
		return state.checker, &state.revision
	}
	return fallback, nil
}
func Current(fallback st.SensitiveChecker) st.SensitiveChecker {
	if state := livePolicy.Load(); state != nil {
		return state.checker
	}
	return fallback
}
