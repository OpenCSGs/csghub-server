package gitserver

import "errors"

var (
	// ErrBranchUpdateConflict reports that the target branch moved while a
	// compare-and-swap ref update was in flight.
	ErrBranchUpdateConflict = errors.New("branch was updated concurrently")
	// ErrPreReceiveRejected reports that a server-side hook rejected the
	// ref update.
	ErrPreReceiveRejected = errors.New("pre-receive hook rejected the update")
)
