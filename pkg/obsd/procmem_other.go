//go:build !darwin && !linux

// Resident set size: unsupported here, and said so rather than guessed.
package obsd

import (
	"context"
	"errors"
)

func readProcessMemory(context.Context) ([]ProcessMemory, error) {
	return nil, errors.New("process memory sampling is not implemented on this platform")
}
