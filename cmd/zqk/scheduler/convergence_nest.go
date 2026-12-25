package scheduler

import (
	"context"
	"strings"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/convergerollup"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
)

type commandProcContext struct {
	Proc *cli.Processor
	Ctx  context.Context
	Sec  *pkgctx.SecurityContext
}

func initCommandProcContext(cmd *cobra.Command) (*commandProcContext, error) {
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return nil, err
	}
	return &commandProcContext{
		Proc: proc,
		Ctx:  proc.OperationContext(),
		Sec:  proc.SecurityContext(),
	}, nil
}

func cvsNestNodeLoader(cmd *cobra.Command) (convergerollup.CVSNodeLoader, *cli.Processor, error) {
	cpc, err := initCommandProcContext(cmd)
	if err != nil {
		return nil, nil, err
	}
	nodeFor := func(id string) ([]string, string, string, error) {
		obj, rerr := cpc.Proc.Storage().Read(cpc.Ctx, cpc.Sec, id)
		if rerr != nil {
			return nil, "", "", rerr
		}
		st, _ := obj[objects.FieldKeyStatus].(string)
		phase, _ := obj[objects.FieldKeyCurrentPhase].(string)
		return cvsIDsFromRelatedObjectRefs(obj[objects.FieldKeyRelatedObjectRefs]), st, phase, nil
	}
	return nodeFor, cpc.Proc, nil
}

type optionalFlagReader struct {
	err error
}

func (r *optionalFlagReader) Err() error {
	return r.err
}

func (r *optionalFlagReader) fail(err error) {
	if err != nil && r.err == nil {
		r.err = err
	}
}

func (r *optionalFlagReader) String(cmd *cobra.Command, name string) string {
	if r.err != nil || cmd == nil || cmd.Flags().Lookup(name) == nil {
		return ""
	}
	v, err := cmd.Flags().GetString(name)
	r.fail(err)
	return v
}

func (r *optionalFlagReader) Int(cmd *cobra.Command, name string) int {
	if r.err != nil || cmd == nil || cmd.Flags().Lookup(name) == nil {
		return 0
	}
	v, err := cmd.Flags().GetInt(name)
	r.fail(err)
	return v
}

func (r *optionalFlagReader) Bool(cmd *cobra.Command, name string) bool {
	if r.err != nil || cmd == nil || cmd.Flags().Lookup(name) == nil {
		return false
	}
	v, err := cmd.Flags().GetBool(name)
	r.fail(err)
	return v
}

func (r *optionalFlagReader) Float64(cmd *cobra.Command, name string) float64 {
	if r.err != nil || cmd == nil || cmd.Flags().Lookup(name) == nil {
		return 0
	}
	v, err := cmd.Flags().GetFloat64(name)
	r.fail(err)
	return v
}

// RunConvergenceNestStatus executes nest-status
func RunConvergenceNestStatus(cmd *cobra.Command, _ []string) error {
	var f optionalFlagReader
	parentID := f.String(cmd, "parent-session-id")
	maxDepth := f.Int(cmd, "max-depth")
	if err := f.Err(); err != nil {
		return err
	}
	nodeFor, _, err := cvsNestNodeLoader(cmd)
	if err != nil {
		return err
	}
	res, err := convergerollup.NestStatus(parentID, maxDepth, nodeFor)
	if err != nil {
		return err
	}
	return cli.FormatOutput(cmd, res)
}

// RunConvergenceNestLink executes nest-link
func RunConvergenceNestLink(cmd *cobra.Command, _ []string) error {
	var f optionalFlagReader
	parentID := f.String(cmd, "parent-session-id")
	childID := f.String(cmd, "child-session-id")
	maxDepth := f.Int(cmd, "max-depth")
	coordFlag := f.String(cmd, "coordinator-session-id")
	if err := f.Err(); err != nil {
		return err
	}
	coordID := parentID
	if strings.TrimSpace(coordFlag) != "" {
		coordID = coordFlag
	}
	nodeFor, proc, err := cvsNestNodeLoader(cmd)
	if err != nil {
		return err
	}
	if err := convergerollup.ValidateNestLink(coordID, parentID, childID, maxDepth, nodeFor); err != nil {
		return err
	}
	ctx := proc.OperationContext()
	sec := proc.SecurityContext()
	refs, err := linkConvergenceNestChild(ctx, sec, proc, parentID, childID, "update parent related_object_refs: %w")
	if err != nil {
		return err
	}
	return cli.FormatOutput(cmd, map[string]any{
		"parent_id":                       parentID,
		"child_id":                        childID,
		"linked":                          true,
		objects.FieldKeyRelatedObjectRefs: refs,
	})
}

// RunConvergenceNestSpawn executes nest-spawn
func RunConvergenceNestSpawn(cmd *cobra.Command, _ []string) error {
	var f optionalFlagReader
	parentID := f.String(cmd, "parent-session-id")
	title := f.String(cmd, "title")
	hypothesis := f.String(cmd, "hypothesis")
	desired := f.String(cmd, "desired-end-state")
	nextAction := f.String(cmd, "next-action")
	phase := f.String(cmd, "current-phase")
	maxDepth := f.Int(cmd, "max-depth")
	if err := f.Err(); err != nil {
		return err
	}
	coordID := parentID
	if strings.TrimSpace(title) == "" || strings.TrimSpace(hypothesis) == "" || strings.TrimSpace(desired) == "" {
		return errfmt.Errorf("nest-spawn requires --title, --hypothesis, and --desired-end-state")
	}
	nodeFor, proc, err := cvsNestNodeLoader(cmd)
	if err != nil {
		return err
	}
	placeholder := "CVS-nest-spawn-placeholder"
	if err := convergerollup.ValidateNestLink(coordID, parentID, placeholder, maxDepth, func(id string) ([]string, string, string, error) {
		if id == placeholder {
			return nil, "active", "", nil
		}
		return nodeFor(id)
	}); err != nil {
		return err
	}

	ctx := proc.OperationContext()
	sec := proc.SecurityContext()
	fields := convergerollup.ChildSessionFields(convergerollup.NestSpawnRequest{
		ParentID:        parentID,
		Title:           title,
		Hypothesis:      hypothesis,
		DesiredEndState: desired,
		NextAction:      nextAction,
		CurrentPhase:    phase,
	})
	if err := proc.Storage().Create(ctx, sec, fields); err != nil {
		return errfmt.Errorf("create child convergence_session: %w", err)
	}
	childID, _ := fields[objects.FieldKeyID].(string)
	if childID == "" {
		return errfmt.Errorf("create child returned empty id")
	}
	refs, err := linkConvergenceNestChild(ctx, sec, proc, parentID, childID, "link child on parent: %w")
	if err != nil {
		return err
	}
	return cli.FormatOutput(cmd, map[string]any{
		"parent_id":                       parentID,
		"child_id":                        childID,
		"spawned":                         true,
		objects.FieldKeyRelatedObjectRefs: refs,
		"child":                           fields,
	})
}

// linkConvergenceNestChild appends childID to the parent related-object references.
func linkConvergenceNestChild(ctx context.Context, sec *pkgctx.SecurityContext, proc *cli.Processor, parentID, childID, updateErrFormat string) ([]string, error) {
	parent, err := proc.Storage().Read(ctx, sec, parentID)
	if err != nil {
		return nil, errfmt.Errorf("read parent %s: %w", parentID, err)
	}
	refs := convergerollup.AppendRelatedObjectRef(convergerollup.RelatedObjectRefsFromMap(parent), childID)
	if err := proc.Storage().Update(ctx, sec, parentID, map[string]any{
		objects.FieldKeyRelatedObjectRefs: refs,
	}); err != nil {
		return nil, errfmt.Errorf(updateErrFormat, err)
	}
	return refs, nil
}
