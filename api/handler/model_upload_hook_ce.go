//go:build !saas

package handler

func modelSafetyHookMessage(error) string { return "" }
func modelSafetyHookError(error) error    { return nil }
