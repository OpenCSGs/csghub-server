//go:build !ee && !saas

package securityscan

func StripSpaceBootstrapEnv(map[string]string) {}
