//go:build !ee && !saas

package securityevents

// NewWriter returns the CE writer. Security event collection is an EE/SaaS
// capability: the schema and the query endpoint exist in every edition, but CE
// writes nothing, so the endpoint answers with an empty list and an evaluation
// report degrades detection metrics to null.
func NewWriter(Config) Writer {
	return NoopWriter{}
}
