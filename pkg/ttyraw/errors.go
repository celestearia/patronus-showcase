package ttyraw

import "errors"

// ErrAborted reports that the operator pressed Ctrl-C at a prompt. Distinct from an I/O failure so a caller
// can exit quietly rather than reporting an error for a deliberate cancellation.
var ErrAborted = errors.New("aborted")
