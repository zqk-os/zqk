package git

import (
	"context"
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func validateGitToken(label, val string) error {
	if err := strutil.ErrorOnBlank(val, "git %s is required", label); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(val)
	if strings.HasPrefix(trimmed, "-") {
		return errfmt.Errorf("git %s must not start with '-': %q", label, val)
	}
	for _, r := range val {
		if r < 0x20 || r == 0x7f {
			return errfmt.Errorf("git %s contains invalid control character", label)
		}
	}
	return nil
}

// CloneOptions configures git clone operations.
type CloneOptions struct {
	Depth        int
	Branch       string
	SingleBranch bool
	Quiet        bool
}

// Clone clones a git repository from cloneURL into destDir using execwrap.
func Clone(ctx context.Context, cloneURL, destDir string, opts ...CloneOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateGitToken("clone URL", cloneURL); err != nil {
		return err
	}
	if err := validateGitToken("destination directory", destDir); err != nil {
		return err
	}

	args := []string{"clone"}

	var opt CloneOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	if opt.Depth > 0 {
		args = append(args, "--depth", fmt.Sprintf("%d", opt.Depth))
	}
	if opt.SingleBranch {
		args = append(args, "--single-branch")
	}
	if opt.Branch != "" {
		if err := validateGitToken("branch", opt.Branch); err != nil {
			return err
		}
		args = append(args, "--branch", opt.Branch)
	}
	if opt.Quiet {
		args = append(args, "--quiet")
	}

	args = append(args, "--", cloneURL, destDir)

	cmd := execwrap.CommandContext(ctx, gitCommandName, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return errfmt.Errorf("git clone failed (%s): %s", err, string(out))
	}
	return nil
}

// CloneShallow clones a git repository with depth 1.
func CloneShallow(ctx context.Context, cloneURL, destDir string) error {
	return Clone(ctx, cloneURL, destDir, CloneOptions{Depth: 1})
}

// CloneToFacade clones a repository and returns a Facade pointing to the cloned repository.
func CloneToFacade(ctx context.Context, cloneURL, destDir string, opts ...CloneOptions) (*Facade, error) {
	if err := Clone(ctx, cloneURL, destDir, opts...); err != nil {
		return nil, err
	}
	return NewFacade(destDir), nil
}
