//go:build !ee && !saas

package scantest

import "testing"

func New(t *testing.T) *Fixture {
	t.Helper()
	return NewWithoutPlugins(t)
}

// Snapshot is used by cross-edition release fixtures. CE has no plugin report.
func (*Fixture) Snapshot(_ *testing.T, _, _ string) {}
