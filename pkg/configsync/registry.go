package configsync

import (
	"context"
	"fmt"
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"

	"github.com/spf13/cobra"
)

// Registry holds a collection of configuration sync validators and runs them
// uniformly for both zqk-vet and init gut-check callers.
type Registry struct {
	mu         sync.RWMutex
	validators []Validator
}

// NewRegistry creates an empty validator registry.
func NewRegistry() *Registry {
	return &Registry{}
}

// Register adds a validator to the registry in deterministic registration order.
// Nil validators are ignored.
func (r *Registry) Register(v Validator) {
	if r == nil || v == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.validators = append(r.validators, v)
}

// Validators returns a snapshot of all registered validators in registration order.
func (r *Registry) Validators() []Validator {
	if r == nil {
		return nil
	}
	return concurrency.WithRLocked(&r.mu, func() []Validator {
		out := make([]Validator, len(r.validators))
		copy(out, r.validators)
		return out
	})
}

// RunAll executes every registered validator against projectRoot and returns
// all aggregated findings. Adding a new validator requires only registering it
// on the Registry with no changes to this runner.
func (r *Registry) RunAll(ctx context.Context, projectRoot string) ([]Finding, error) {
	if r == nil {
		return nil, fmt.Errorf("configsync registry is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	validators := r.Validators()
	var all []Finding
	for _, v := range validators {
		if err := ctx.Err(); err != nil {
			return all, err
		}
		findings, err := v.Validate(ctx, projectRoot)
		if err != nil {
			return all, fmt.Errorf("validator %s failed: %w", v.Name(), err)
		}
		for i := range findings {
			if findings[i].Validator == "" {
				findings[i].Validator = v.Name()
			}
			if findings[i].Severity == "" {
				findings[i].Severity = SeverityError
			}
		}
		all = append(all, findings...)
	}
	return all, nil
}

// HasErrors reports whether any finding has SeverityError.
func HasErrors(findings []Finding) bool {
	for _, f := range findings {
		if f.Severity == SeverityError {
			return true
		}
	}
	return false
}

// Options configures the standard set of domain adapters registered in a Registry.
type Options struct {
	// RootCommand is the live Cobra root command tree used by command-aware adapters.
	RootCommand *cobra.Command
	// ProjectScoped enables checks for files that must be shipped into initialized projects.
	ProjectScoped bool
	// RequiredTimeoutCommands overrides the default list of model/network/long-scan
	// commands that must have a timeout rule or built-in default.
	RequiredTimeoutCommands []string
}

// NewDefaultRegistry builds the full sync-validator registry run by zqk-vet.
func NewDefaultRegistry(opts Options) *Registry {
	reg := NewRegistry()
	reg.Register(NewCommandTimeoutsValidator(opts.RootCommand, opts.RequiredTimeoutCommands, opts.ProjectScoped))
	reg.Register(NewSchedulerJobTypesValidator(opts.ProjectScoped))
	reg.Register(NewMatrixDimensionsValidator(opts.ProjectScoped))
	reg.Register(NewProviderPresetsValidator())
	reg.Register(NewCommandHelpValidator(opts.RootCommand))
	reg.Register(NewCommandSpecsValidator(opts.RootCommand, opts.ProjectScoped))
	reg.Register(NewMCPExposureValidator(opts.RootCommand, opts.ProjectScoped))
	return reg
}

// NewInitGutCheckRegistry builds the project-scoped sync-validator registry run
// after `zqk init` (and upgrades) to verify shipped configuration completeness.
func NewInitGutCheckRegistry(opts Options) *Registry {
	opts.ProjectScoped = true
	return NewDefaultRegistry(opts)
}
