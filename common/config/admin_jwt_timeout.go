package config

import "time"

const (
	// DefaultSuperAdminIdleTimeout is the default inactivity timeout for super-admin JWT sessions in EE and SaaS.
	DefaultSuperAdminIdleTimeout = 30 * time.Minute
	// DefaultSuperAdminValidTimeout is the default absolute lifetime for super-admin JWT sessions in EE and SaaS.
	DefaultSuperAdminValidTimeout = 4 * time.Hour
	// DefaultAdminIdleTimeout is the default inactivity timeout for ordinary administrator JWT sessions in EE and SaaS.
	DefaultAdminIdleTimeout = time.Hour
	// DefaultAdminValidTimeout is the default absolute lifetime for ordinary administrator JWT sessions in EE and SaaS.
	DefaultAdminValidTimeout = 8 * time.Hour
)

// AdminJWTTimeoutPolicy holds the effective absolute and idle timeouts for EE/SaaS administrator JWT sessions.
type AdminJWTTimeoutPolicy struct {
	SuperAdminIdle  time.Duration
	SuperAdminValid time.Duration
	AdminIdle       time.Duration
	AdminValid      time.Duration
}

// JWTValidDuration converts a configured hour count to a bounded time.Duration.
// Non-positive or overflowing values return zero.
func JWTValidDuration(validHour int) time.Duration {
	if validHour <= 0 || validHour > int((1<<63-1)/time.Hour) {
		return 0
	}
	return time.Duration(validHour) * time.Hour
}

// EffectiveAdminJWTTimeoutPolicy resolves administrator JWT timeouts with defaults and upper-bound invariants.
func (c *Config) EffectiveAdminJWTTimeoutPolicy() AdminJWTTimeoutPolicy {
	if c == nil {
		return (AdminJWTTimeoutPolicy{}).Normalize(0)
	}
	policy := AdminJWTTimeoutPolicy{
		SuperAdminIdle:  minutesToDuration(c.User.SuperAdminIdleTimeoutMinutes),
		SuperAdminValid: minutesToDuration(c.User.SuperAdminValidTimeoutMinutes),
		AdminIdle:       minutesToDuration(c.User.AdminIdleTimeoutMinutes),
		AdminValid:      minutesToDuration(c.User.AdminValidTimeoutMinutes),
	}
	return policy.Normalize(JWTValidDuration(c.JWT.ValidHour))
}

func minutesToDuration(minutes int) time.Duration {
	if minutes <= 0 || minutes > int((1<<63-1)/time.Minute) {
		return 0
	}
	return time.Duration(minutes) * time.Minute
}

// Normalize replaces non-positive durations with defaults, caps absolute lifetimes by jwtValid
// when jwtValid > 0, and ensures each idle timeout does not exceed its corresponding valid timeout.
func (p AdminJWTTimeoutPolicy) Normalize(jwtValid time.Duration) AdminJWTTimeoutPolicy {
	p.SuperAdminValid = clampTimeout(p.SuperAdminValid, DefaultSuperAdminValidTimeout, jwtValid)
	p.SuperAdminIdle = clampTimeout(p.SuperAdminIdle, DefaultSuperAdminIdleTimeout, p.SuperAdminValid)
	p.AdminValid = clampTimeout(p.AdminValid, DefaultAdminValidTimeout, jwtValid)
	p.AdminIdle = clampTimeout(p.AdminIdle, DefaultAdminIdleTimeout, p.AdminValid)
	return p
}

// TimeoutsFor returns the normalized (validTimeout, idleTimeout) pair for the given administrator tier.
func (p AdminJWTTimeoutPolicy) TimeoutsFor(isSuperAdmin bool) (valid, idle time.Duration) {
	if isSuperAdmin {
		return p.SuperAdminValid, p.SuperAdminIdle
	}
	return p.AdminValid, p.AdminIdle
}

func clampTimeout(configured, fallback, upperBound time.Duration) time.Duration {
	if configured <= 0 {
		configured = fallback
	}
	if upperBound > 0 && configured > upperBound {
		return upperBound
	}
	return configured
}
