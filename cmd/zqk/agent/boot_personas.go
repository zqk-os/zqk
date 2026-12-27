package agent

import (
	"context"
	"fmt"
	"sort"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	bootLaneArchitect = "architect"
	bootLaneCraftsman = "craftsman"
	bootLaneScout     = "scout"
)

// bootFanOutLane is a default fan-out lane. Its persona is resolved from the project's own
// persona objects: preferred IDs first, then the first sorted persona whose role or ID
// contains a keyword. tierHint keeps lane tiers stable when no persona resolves.
type bootFanOutLane struct {
	role      string
	title     string
	tier      router.ModelTier
	tierHint  string
	preferred []string
	keywords  []string
}

var bootFanOutLanes = []bootFanOutLane{
	{
		role:      bootLaneArchitect,
		title:     "Architecture & Design Review Lane",
		tier:      router.TierHeavy,
		tierHint:  "system_architect",
		preferred: []string{"PER-COMMUNITY-SYSTEM-ARCHITECT", "PER-COMMUNITY-ARCHITECT"},
		keywords:  []string{"architect"},
	},
	{
		role:      bootLaneCraftsman,
		title:     "Implementation Craftsman Lane",
		tier:      router.TierStandard,
		tierHint:  "software_engineer",
		preferred: []string{"PER-COMMUNITY-SOFTWARE-ENGINEER", "PER-COMMUNITY-CODE-CRAFTSMAN"},
		keywords:  []string{"software_engineer", "craftsman", "developer"},
	},
	{
		role:      bootLaneScout,
		title:     "Search & Triage Scout Lane",
		tier:      router.TierFast,
		tierHint:  "qa_auditor",
		preferred: []string{"PER-COMMUNITY-QA-AUDITOR", "PER-COMMUNITY-QA-ENGINEER"},
		keywords:  []string{"qa", "audit", "scout", "triage"},
	},
}

// bootPersonaRoster is the set of non-archived personas in the project plus the persona
// resolved for each default fan-out lane.
type bootPersonaRoster struct {
	loaded bool
	ids    map[string]struct{}
	lanes  map[string]string
}

func (r bootPersonaRoster) has(id string) bool {
	_, ok := r.ids[strings.TrimSpace(id)]
	return ok
}

func (r bootPersonaRoster) lanePersona(role string) string {
	return r.lanes[role]
}

func bootLaneByRole(role string) bootFanOutLane {
	for _, lane := range bootFanOutLanes {
		if lane.role == role {
			return lane
		}
	}
	return bootFanOutLanes[1]
}

// loadBootPersonaRoster lists the project's personas so fan-out never names a persona the
// project lacks (#3575). A listing failure yields an unloaded roster and a warning.
func loadBootPersonaRoster(ctx context.Context, sp storage.ObjectStorageProvider, warnings *[]string) bootPersonaRoster {
	roster := bootPersonaRoster{ids: map[string]struct{}{}, lanes: map[string]string{}}
	if sp == nil {
		return roster
	}
	res, err := sp.List(ctx, pkgctx.NewSystemSecurityContext(), &pkgctx.StorageContext{},
		storage.DefaultQueryFactory.NotArchived(objects.KindPersona).Build())
	if err != nil {
		*warnings = append(*warnings, fmt.Sprintf("persona roster unavailable; fan-out lanes omit --persona-ref: %v", err))
		return roster
	}
	roster.loaded = true
	roles := map[string]string{}
	if res != nil {
		for _, obj := range res.Objects {
			id := strings.TrimSpace(koi.ID(obj))
			if id == "" {
				continue
			}
			roster.ids[id] = struct{}{}
			roles[id] = strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyRole)))
		}
	}
	sortedIDs := make([]string, 0, len(roster.ids))
	for id := range roster.ids {
		sortedIDs = append(sortedIDs, id)
	}
	sort.Strings(sortedIDs)
	for _, lane := range bootFanOutLanes {
		if persona := resolveBootLanePersona(lane, roster, sortedIDs, roles); persona != "" {
			roster.lanes[lane.role] = persona
		}
	}
	if fallback := roster.lanes[bootLaneCraftsman]; fallback != "" {
		for _, lane := range bootFanOutLanes {
			if roster.lanes[lane.role] == "" {
				roster.lanes[lane.role] = fallback
			}
		}
	}
	for _, lane := range bootFanOutLanes {
		if roster.lanes[lane.role] == "" {
			*warnings = append(*warnings, fmt.Sprintf("no project persona matches the %s fan-out lane; create one with '%s'",
				lane.role, paths.CLIUsage("agent", "new")))
		}
	}
	return roster
}

func resolveBootLanePersona(lane bootFanOutLane, roster bootPersonaRoster, sortedIDs []string, roles map[string]string) string {
	for _, id := range lane.preferred {
		if roster.has(id) {
			return id
		}
	}
	for _, id := range sortedIDs {
		haystack := roles[id] + " " + strings.ToLower(id)
		for _, kw := range lane.keywords {
			if strings.Contains(haystack, kw) {
				return id
			}
		}
	}
	return ""
}

// bootPrepareContextCmd renders the worker prepare-context invocation, omitting --persona-ref
// when the project has no matching persona instead of naming one that would fail closed.
func bootPrepareContextCmd(bliID, personaRef string, tier router.ModelTier) string {
	parts := []string{"agent prepare-context"}
	if bliID != "" {
		parts = append(parts, bliID)
	}
	if personaRef != "" {
		parts = append(parts, "--persona-ref "+personaRef)
	}
	parts = append(parts, "--tier "+string(tier))
	if bliID == "" {
		parts = append(parts, `--description "<scope>"`)
	}
	return paths.CLIInvocation(strings.Join(parts, " "))
}
