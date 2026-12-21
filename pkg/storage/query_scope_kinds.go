package storage

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
)

// ephemeralSystemKinds are system-generated, high-churn records. Full system
// check leaves them out of validation, and an unlabeled MATCH leaves them out
// of its default result so both surfaces describe the same object set.
// Sessions belong here: they are runtime session state, stream-backed, and
// already omitted from the persisted validation-state cache.
var ephemeralSystemKinds = map[string]bool{
	objects.KindAuditEvent:             true,
	objects.KindChangeJournalEntry:     true,
	objects.KindAuditAggregationMetric: true,
	objects.KindBaseMetric:             true,
	objects.KindCommandMetric:          true,
	objects.KindFileLockMetric:         true,
	objects.KindCodeQualityMetric:      true,
	objects.KindKindMappingMetric:      true,
	objects.KindSchedulerHealthMetric:  true,
	objects.KindZqkSession:             true,
	objects.KindMcpSession:             true,
}

// systemCheckIncludedHighVolumeKinds are high-volume kinds that drive or track
// work. The object ID cache omits high-volume kinds, so system check discovery
// must load these from storage to include every object that list and query see.
var systemCheckIncludedHighVolumeKinds = []string{
	objects.KindSchedulerJob,
	objects.KindAgentInstruction,
	objects.KindVerificationMatrix,
}

// IsEphemeralSystemKind reports whether kind is an ephemeral, system-generated
// kind excluded from default system-check validation and unlabeled MATCH.
func IsEphemeralSystemKind(kind string) bool {
	return ephemeralSystemKinds[strings.ToLower(strings.TrimSpace(kind))]
}

// EphemeralSystemKinds returns the kinds excluded from the default query scope.
func EphemeralSystemKinds() []string {
	out := make([]string, 0, len(ephemeralSystemKinds))
	for kind := range ephemeralSystemKinds {
		out = append(out, kind)
	}
	return out
}

// SystemCheckIncludedHighVolumeKinds returns high-volume kinds that system
// check must discover from storage because the object ID cache omits them.
func SystemCheckIncludedHighVolumeKinds() []string {
	out := make([]string, len(systemCheckIncludedHighVolumeKinds))
	copy(out, systemCheckIncludedHighVolumeKinds)
	return out
}

// IsSystemCheckIncludedHighVolumeKind reports whether kind is a high-volume
// kind that full system check includes.
func IsSystemCheckIncludedHighVolumeKind(kind string) bool {
	kind = strings.ToLower(strings.TrimSpace(kind))
	for _, included := range systemCheckIncludedHighVolumeKinds {
		if included == kind {
			return true
		}
	}
	return false
}
