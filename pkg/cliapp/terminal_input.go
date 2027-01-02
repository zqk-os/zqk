package cli

import (
	"io"
	"os"

	"golang.org/x/term"
)

// TerminalInputOptions configures stdin and hidden password prompt dependencies
// for CLI commands, enabling deterministic unit testing without a real TTY.
type TerminalInputOptions struct {
	Stdin        io.Reader
	IsStdinTTY   func() bool
	ReadPassword func() (string, error)
}

// DefaultTerminalInputOptions returns TerminalInputOptions wired to os.Stdin and golang.org/x/term.
func DefaultTerminalInputOptions() TerminalInputOptions {
	return TerminalInputOptions{
		Stdin: os.Stdin,
		IsStdinTTY: func() bool {
			return term.IsTerminal(int(os.Stdin.Fd())) //nolint:gosec // G115: file descriptor fits in int on supported platforms
		},
		ReadPassword: func() (string, error) {
			raw, err := term.ReadPassword(int(os.Stdin.Fd())) //nolint:gosec // G115: file descriptor fits in int on supported platforms
			if err != nil {
				return "", err
			}
			return string(raw), nil
		},
	}
}

// NormalizeTerminalInput fills any nil stdin/TTY/password fields with defaults
// from DefaultTerminalInputOptions. Nil pointer arguments are safely ignored.
func NormalizeTerminalInput(stdin *io.Reader, isTTY *func() bool, readPW *func() (string, error)) {
	def := DefaultTerminalInputOptions()
	if stdin != nil && *stdin == nil {
		*stdin = def.Stdin
	}
	if isTTY != nil && *isTTY == nil {
		*isTTY = def.IsStdinTTY
	}
	if readPW != nil && *readPW == nil {
		*readPW = def.ReadPassword
	}
}
