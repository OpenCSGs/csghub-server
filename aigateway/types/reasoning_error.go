package types

// ReasoningRewriteError signals a failure applying the gateway's profile after
// request validation, rather than a client parameter rejection.
type ReasoningRewriteError struct {
	Err error
}

func (e *ReasoningRewriteError) Error() string { return e.Err.Error() }
func (e *ReasoningRewriteError) Unwrap() error { return e.Err }
