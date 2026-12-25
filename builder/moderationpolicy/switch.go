package moderationpolicy

import (
	"context"
	"sync/atomic"

	"opencsg.com/csghub-server/common/config"
)

// Callers in processes that don't load the admin-managed policy retain their
// deployment switch. API processes load this before constructing RPC clients.
var clientSettings atomic.Pointer[config.SensitiveCheckConfig]

var StartClient = func(context.Context, *config.Config) error { return nil }

func CanEnable(cfg *config.Config) bool {
	return cfg.SensitiveCheck.Enable || clientSettings.Load() != nil
}
func Enabled(cfg *config.Config) bool {
	if s := clientSettings.Load(); s != nil {
		return s.Enable
	}
	return cfg == nil || cfg.SensitiveCheck.Enable
}

// Settings returns the live policy snapshot for processes that load it. API
// handlers use it so image/media switches, reference limits and poll timings
// follow an administrator's save without a restart.
func Settings(cfg *config.Config) config.SensitiveCheckConfig {
	if s := clientSettings.Load(); s != nil {
		return *s
	}
	if cfg == nil {
		return config.SensitiveCheckConfig{}
	}
	return cfg.SensitiveCheck
}
