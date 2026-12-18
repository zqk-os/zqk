package testdiscovery

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
)

// ImpactedRunResult captures execution outcomes after planning.
type ImpactedRunResult struct {
	Plan          *ImpactedRunPlan
	Passed        []string
	Failed        []string
	Skipped       []string
	ReceiptsSaved bool
}

// ImpactedPackageRunner runs tests for a batch of package IDs relative to project root.
type ImpactedPackageRunner func(ctx context.Context, projectRoot string, packages []string, timeout time.Duration, output io.Writer) error

// ImpactedExecuteOptions configures plan + optional execution for impacted tests.
type ImpactedExecuteOptions struct {
	ImpactedRunOptions
	Runner  ImpactedPackageRunner
	Timeout time.Duration
	Output  io.Writer
}

// PackageIDToGoTestPattern converts a repo-relative package id to a go test pattern.
func PackageIDToGoTestPattern(packageID string) string {
	pkg := filepath.ToSlash(strings.TrimSpace(packageID))
	pkg = strings.TrimPrefix(pkg, "./")
	if pkg == "" {
		return "./"
	}
	return "./" + pkg
}

// DefaultGoTestRunner runs `go test` for each package under projectRoot.
func DefaultGoTestRunner(ctx context.Context, projectRoot string, packages []string, timeout time.Duration, output io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if output == nil {
		output = io.Discard
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var failed int
	for _, packageID := range packages {
		pattern := PackageIDToGoTestPattern(packageID)
		cmd := execwrap.CommandContext(ctx, "go", "test", pattern)
		cmd.Dir = projectRoot
		cmd.Stdout = output
		cmd.Stderr = output
		if err := cmd.Run(); err != nil {
			failed++
			fmt.Fprintf(output, "❌ %s: %v\n", pattern, err)
		}
	}
	if failed > 0 {
		return errfmt.Errorf("%d impacted package(s) failed", failed)
	}
	return nil
}

// ExecuteImpactedRun plans (and optionally executes) impacted package tests, writing
// content-addressed pass receipts for successful packages unless DryRun is set.
func ExecuteImpactedRun(ctx context.Context, opts ImpactedExecuteOptions) (*ImpactedRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	plan, err := PlanImpactedRun(ctx, opts.ImpactedRunOptions)
	if err != nil {
		return nil, err
	}
	result := &ImpactedRunResult{
		Plan:    plan,
		Skipped: append([]string{}, plan.SkippedCached...),
	}

	if opts.DryRun {
		return result, nil
	}
	if len(plan.ToRun) == 0 {
		return result, nil
	}

	root, err := resolveImpactRoot(opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	runner := opts.Runner
	if runner == nil {
		runner = DefaultGoTestRunner
	}
	out := opts.Output
	if out == nil {
		out = io.Discard
	}

	var buf bytes.Buffer
	multiOut := io.MultiWriter(out, &buf)
	runErr := runner(ctx, root, plan.ToRun, opts.Timeout, multiOut)
	if runErr != nil {
		result.Failed = append(result.Failed, plan.ToRun...)
		return result, runErr
	}
	result.Passed = append(result.Passed, plan.ToRun...)

	cachePath := strings.TrimSpace(opts.CachePath)
	if cachePath == "" {
		cachePath = DefaultPassReceiptCachePath(root)
	}
	cache := LoadPassReceiptCache(cachePath)
	now := time.Now().UTC()
	recorded := 0
	for _, pkg := range plan.ToRun {
		if pkg == DefaultFailOpenPackage {
			continue
		}
		hash := plan.PackageHashes[pkg]
		if hash == "" {
			hash, err = HashPackageContents(root, pkg)
			if err != nil {
				return result, err
			}
		}
		if err := cache.RecordPass(pkg, hash, now); err != nil {
			return result, err
		}
		recorded++
	}
	if recorded > 0 {
		if err := cache.Save(); err != nil {
			return result, errfmt.Newf("failed persisting pass receipts under %s", paths.CacheDir).Wrap(err)
		}
		result.ReceiptsSaved = true
	}
	return result, nil
}
