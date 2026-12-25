package gitserver

import "errors"

var (
	// ErrBranchUpdateConflict reports that the target branch moved while a
	// compare-and-swap ref update was in flight.
	ErrBranchUpdateConflict = errors.New("branch was updated concurrently")
	// ErrBranchUpdateUnconfirmed reports that Git may have updated the branch.
	ErrBranchUpdateUnconfirmed = errors.New("branch update was not confirmed")
	// ErrPreReceiveRejected reports that a server-side hook rejected the
	// ref update.
	ErrPreReceiveRejected = errors.New("pre-receive hook rejected the update")
	// ErrMergeConflict reports that a merge cannot be applied without
	// resolving conflicts.
	ErrMergeConflict = errors.New("merge conflict")
	// ErrNotFastForward reports that the target branch is not an ancestor of
	// the source commit.
	ErrNotFastForward = errors.New("not a fast-forward merge")
)

// PreReceiveRejection carries the access check's message separately from
// outer error text. Custom hook output is not an access check message.
type PreReceiveRejection struct{ Message string }

func (e *PreReceiveRejection) Error() string {
	return ErrPreReceiveRejected.Error() + ": " + e.Message
}

func (e *PreReceiveRejection) Unwrap() error { return ErrPreReceiveRejected }
