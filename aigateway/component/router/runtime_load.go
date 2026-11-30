package router

import commontypes "opencsg.com/csghub-server/common/types"

// RuntimeLoadProvider supplies a positive, dimensionless cost multiplier from a
// runtime load snapshot. Equal factors preserve configured weight distribution;
// larger factors reduce an upstream's effective routing weight. Implementations
// must support concurrent calls. Runtime metric collection is intentionally left
// to a future implementation; the default routing factor is 1.
type RuntimeLoadProvider interface {
	LoadFactor(modelKey string, upstream commontypes.UpstreamConfig) float64
}
