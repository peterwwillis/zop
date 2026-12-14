package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
)

// Process exit codes. A script has to be able to tell "you called me wrong"
// from "I ran and failed", so the two are not collapsed into 1
// (ding-6611b6ff).
const (
	exitOK      = 0
	exitRuntime = 1
	exitUsage   = 2
)

// usageError marks an error caused by how the command was invoked (unknown
// flag, wrong number of arguments, contradictory flags) as opposed to a
// failure that happened while doing the work. It wraps the original error, so
// the message and errors.Is/As chains are unchanged.
type usageError struct {
	err error
}

func (e *usageError) Error() string { return e.err.Error() }

func (e *usageError) Unwrap() error { return e.err }

// usageErrorf builds a usage error from a format string.
func usageErrorf(format string, args ...any) error {
	return &usageError{err: fmt.Errorf(format, args...)}
}

// asUsageError tags err as a usage error unless it already is one (or nil).
func asUsageError(err error) error {
	if err == nil {
		return nil
	}
	var already *usageError
	if errors.As(err, &already) {
		return err
	}
	return &usageError{err: err}
}

// isUsageError reports whether err, or anything it wraps, is a usage error.
func isUsageError(err error) bool {
	var ue *usageError
	return errors.As(err, &ue)
}

// exitCode maps a command error to the process exit status.
func exitCode(err error) int {
	switch {
	case err == nil:
		return exitOK
	case isUsageError(err):
		return exitUsage
	default:
		return exitRuntime
	}
}

// usageArgs wraps a cobra positional-argument validator so a bad call is
// reported as a usage error (exit 2) instead of a runtime failure.
func usageArgs(fn cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		return asUsageError(fn(cmd, args))
	}
}
