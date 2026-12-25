package scheduler

import (
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
)

// flagDuration reads a duration flag that may be registered as duration or string
// (codegen historically emitted string for DNA type "duration").
// codegen now emits AddDurationFlag.
func flagDuration(cmd *cobra.Command, name string, fallback time.Duration) time.Duration {
	if cmd == nil {
		return fallback
	}
	f := cmd.Flags().Lookup(name)
	if f == nil {
		return fallback
	}
	switch f.Value.Type() {
	case "duration":
		d, err := cmd.Flags().GetDuration(name)
		if err != nil {
			return fallback
		}
		return d
	default:
		s, err := cmd.Flags().GetString(name)
		if err != nil || s == "" {
			return fallback
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			return fallback
		}
		return d
	}
}

// optionalFlagBag reads optional cobra flags with first-error retention for registered flags.
// When cmd is nil or a flag is not registered on cmd (e.g. cross-command reuse like restart
// invoking background start, or unit tests constructing minimal cobra commands), getters return
// their zero/default value without failing.
type optionalFlagBag struct {
	bag clipkg.FlagBag
}

func (b *optionalFlagBag) Err() error {
	return b.bag.Err()
}

func hasRegisteredFlag(cmd *cobra.Command, name string) bool {
	return cmd != nil && cmd.Flags().Lookup(name) != nil
}

func (b *optionalFlagBag) Int(cmd *cobra.Command, name string) int {
	if !hasRegisteredFlag(cmd, name) {
		return 0
	}
	return b.bag.Int(cmd, name)
}

func (b *optionalFlagBag) IntOrDefault(cmd *cobra.Command, name string, def int) int {
	if !hasRegisteredFlag(cmd, name) {
		return def
	}
	return b.bag.IntOrDefault(cmd, name, def)
}

func (b *optionalFlagBag) String(cmd *cobra.Command, name string) string {
	if !hasRegisteredFlag(cmd, name) {
		return emptyValue
	}
	return b.bag.String(cmd, name)
}

func (b *optionalFlagBag) StringTrimmed(cmd *cobra.Command, name string) string {
	if !hasRegisteredFlag(cmd, name) {
		return emptyValue
	}
	return b.bag.StringTrimmed(cmd, name)
}

func (b *optionalFlagBag) Bool(cmd *cobra.Command, name string) bool {
	if !hasRegisteredFlag(cmd, name) {
		return false
	}
	return b.bag.Bool(cmd, name)
}

func (b *optionalFlagBag) Duration(cmd *cobra.Command, name string) time.Duration {
	if !hasRegisteredFlag(cmd, name) {
		return 0
	}
	return b.bag.Duration(cmd, name)
}

func (b *optionalFlagBag) StringSlice(cmd *cobra.Command, name string) []string {
	if !hasRegisteredFlag(cmd, name) {
		return nil
	}
	return b.bag.StringSlice(cmd, name)
}
