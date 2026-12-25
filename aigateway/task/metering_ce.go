//go:build !saas

package task

func applyVideoOutput(extra string, _ map[string]any) (string, error) { return extra, nil }
