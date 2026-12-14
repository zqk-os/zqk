package object

import (
	"context"
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strategicalign"
)

type strategicMutation struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	FromStatus string `json:"from_status"`
	ToStatus   string `json:"to_status"`
	Reason     string `json:"reason,omitempty"`
}

func applyStrategicStatus(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	id, kind, fromStatus, toStatus, reason string,
) (strategicMutation, error) {
	if strings.EqualFold(fromStatus, toStatus) {
		return strategicMutation{
			ID:         id,
			Kind:       kind,
			FromStatus: fromStatus,
			ToStatus:   toStatus,
			Reason:     "already_at_target",
		}, nil
	}
	updateCtx := pkgctx.WithCacheUpdate(ctx, id, kind, "")
	updateCtx = storage.WithCLIOperation(storage.WithSkipWriteBehind(updateCtx))
	if err := proc.Storage().Update(updateCtx, secCtx, id, map[string]any{
		objects.FieldKeyStatus: toStatus,
	}); err != nil {
		return strategicMutation{}, errfmt.Errorf("%s: failed to set status %s→%s: %w", id, fromStatus, toStatus, err)
	}
	return strategicMutation{
		ID:         id,
		Kind:       kind,
		FromStatus: fromStatus,
		ToStatus:   toStatus,
		Reason:     reason,
	}, nil
}

func listStrategicByKind(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider, kind string) ([]map[string]any, error) {
	res, err := store.List(ctx, secCtx, nil, storage.ListFilter{
		Kind:    kind,
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyKind, objects.FieldKeyStatus, objects.FieldKeyMissionRefs, objects.FieldKeyGoalRefs, objects.FieldKeyVisionRef},
		Limit:   5000,
		SortBy:  objects.FieldKeyID,
		SortAsc: true,
	})
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, nil
	}
	return res.Objects, nil
}

func stringRefList(obj map[string]any, key string) []string {
	raw, ok := obj[key]
	if !ok || raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case []string:
		out := make([]string, 0, len(v))
		for _, s := range v {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s := strings.TrimSpace(fmt.Sprint(item))
			if s != "" && s != "<nil>" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func linkedStrategicChildren(vision map[string]any, missions, goals []map[string]any) []map[string]any {
	visionID, _ := vision[objects.FieldKeyID].(string)
	missionWant := map[string]bool{}
	for _, id := range stringRefList(vision, objects.FieldKeyMissionRefs) {
		missionWant[id] = true
	}
	goalWant := map[string]bool{}
	for _, id := range stringRefList(vision, objects.FieldKeyGoalRefs) {
		goalWant[id] = true
	}
	var out []map[string]any
	for _, m := range missions {
		id, _ := m[objects.FieldKeyID].(string)
		if missionWant[id] {
			out = append(out, m)
		}
	}
	for _, g := range goals {
		id, _ := g[objects.FieldKeyID].(string)
		if goalWant[id] {
			out = append(out, g)
			continue
		}
		if vref, _ := g[objects.FieldKeyVisionRef].(string); strings.TrimSpace(vref) == visionID {
			out = append(out, g)
		}
	}
	return out
}

func findActiveVisions(visions []map[string]any) []map[string]any {
	var active []map[string]any
	for _, v := range visions {
		if koi.IsStatus(v, objects.ObjectStatusActive) {
			active = append(active, v)
		}
	}
	return active
}

// otherActiveVisions returns active visions whose id is not targetID.
func otherActiveVisions(visions []map[string]any, targetID string) []map[string]any {
	var others []map[string]any
	for _, v := range findActiveVisions(visions) {
		vid, _ := v[objects.FieldKeyID].(string)
		if vid != targetID {
			others = append(others, v)
		}
	}
	return others
}

func refuseVisionActivationWithoutSwitch(targetID string, others []map[string]any) error {
	if len(others) == 0 {
		return nil
	}
	ids := make([]string, 0, len(others))
	for _, v := range others {
		if vid, _ := v[objects.FieldKeyID].(string); vid != "" {
			ids = append(ids, vid)
		}
	}
	return errfmt.Errorf(
		"another vision is already active (%s); pass --switch to deactivate it and its missions/goals before activating %s",
		strings.Join(ids, ", "),
		targetID,
	)
}

func cascadeStrategicStatus(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	children []map[string]any,
	activate bool,
	reason string,
) ([]strategicMutation, error) {
	var mutations []strategicMutation
	for _, child := range children {
		id, _ := child[objects.FieldKeyID].(string)
		kind := koi.Kind(child)
		from := koi.Status(child)
		var to string
		if activate {
			// Inherit activation only for reversible inactive statuses.
			switch strings.ToLower(from) {
			case objects.ObjectStatusDraft, objects.ObjectStatusProposed, objects.ObjectStatusOriginated, objects.ObjectStatusConceptual:
				to = strategicalign.ActivateStatus()
			default:
				continue
			}
		} else {
			if !strings.EqualFold(from, objects.ObjectStatusActive) {
				continue
			}
			to = strategicalign.DeactivateStatus(kind)
		}
		mut, err := applyStrategicStatus(ctx, secCtx, proc, id, kind, from, to, reason)
		if err != nil {
			return mutations, err
		}
		mutations = append(mutations, mut)
	}
	return mutations, nil
}

func loadStrategicObject(proc *cli.Processor, idArg string) (string, map[string]any, error) {
	ctx := proc.OperationContext()
	secCtx := proc.SecurityContext()
	id, err := proc.ResolveSemanticArgument(ctx, "", idArg)
	if err != nil {
		return "", nil, errfmt.Errorf("failed to resolve ID %s: %w", idArg, err)
	}
	obj, err := proc.Storage().Read(ctx, secCtx, id)
	if err != nil {
		return "", nil, errfmt.Errorf("failed to read %s: %w", id, err)
	}
	kind := koi.Kind(obj)
	if !strategicalign.IsStrategicKind(kind) {
		return "", nil, errfmt.Errorf("%s (%s): activate/deactivate only apply to vision, mission, or goal", id, kind)
	}
	return id, obj, nil
}
