package agentfeed

import (
	"bufio"
	"encoding/json"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	feedScanInitialBufBytes = 64 * 1024
	feedScanMaxBufBytes     = 4 * 1024 * 1024
)

func effectiveFeedInstructionClass(in AppendEventInput) string {
	if cls := strings.TrimSpace(in.InstructionClass); cls != "" {
		return cls
	}
	return strings.TrimSpace(in.EventType)
}

// ValidateFeedDelegation verifies that delegationID is valid against projectRoot's
// registered trust anchors, not expired or revoked, and authorizes agentID/personaRef
// for instructionClass.
func ValidateFeedDelegation(projectRoot, delegationID, agentID, personaRef, instructionClass string) (*guard.DelegationVerificationResult, error) {
	store, err := guard.NewDelegationGrantStore(projectRoot)
	if err != nil {
		return nil, err
	}
	persona := strings.TrimSpace(personaRef)
	if persona == "" && strings.TrimSpace(agentID) != "" {
		persona = SeatPersonaRef(projectRoot, agentID)
	}
	return store.VerifyDelegationGrant(guard.VerifyDelegationRequest{
		GrantID:          strings.TrimSpace(delegationID),
		Seat:             strings.TrimSpace(agentID),
		Persona:          persona,
		InstructionClass: strings.TrimSpace(instructionClass),
		Now:              time.Now().UTC(),
	})
}

// VerifyFeedEventDelegation verifies that a feed event carrying a delegation_id
// is validly signed by an operator trust anchor and actually came from the delegate.
func VerifyFeedEventDelegation(projectRoot string, event map[string]any) (*guard.DelegationVerificationResult, error) {
	if len(event) == 0 {
		return nil, errfmt.Errorf("feed event is empty")
	}
	delegationID, _ := event[JSONFieldDelegationID].(string)
	delegationID = strings.TrimSpace(delegationID)
	if delegationID == "" {
		return nil, errfmt.Errorf("feed event has no delegation_id")
	}
	agentID, _ := event[JSONFieldAgentID].(string)
	agentID = strings.TrimSpace(agentID)
	if agentID == "" || agentID == "unknown" {
		return nil, errfmt.Errorf("feed event is missing sender agent_id")
	}
	personaRef, _ := event[objects.FieldKeyPersonaRef].(string)
	instructionClass, _ := event[JSONFieldInstructionClass].(string)
	if strings.TrimSpace(instructionClass) == "" {
		instructionClass, _ = event[objects.FieldKeyEventType].(string)
	}
	return ValidateFeedDelegation(projectRoot, delegationID, agentID, personaRef, instructionClass)
}

// FindFeedEventByID locates a feed event by its event_id in the project's active feed JSONL.
func FindFeedEventByID(projectRoot, eventID string) (map[string]any, error) {
	targetID := strings.TrimSpace(eventID)
	if targetID == "" {
		return nil, errfmt.Errorf("event_id is required")
	}
	cfg, err := datacell.ReadAgentChatChannelConfig(projectRoot)
	if err != nil {
		return nil, errfmt.Newf("read agent chat channel config").Wrap(err)
	}
	eventPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(projectRoot, cfg)
	f, err := fileutil.Open(eventPath)
	if err != nil {
		return nil, errfmt.Newf("open feed events %s", eventPath).Wrap(err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, feedScanInitialBufBytes), feedScanMaxBufBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev map[string]any
		if jsonErr := json.Unmarshal([]byte(line), &ev); jsonErr != nil {
			continue
		}
		if id, _ := ev[JSONFieldEventID].(string); strings.TrimSpace(id) == targetID {
			return ev, nil
		}
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return nil, errfmt.Newf("scan feed events").Wrap(scanErr)
	}
	return nil, errfmt.Errorf("feed event %s not found", targetID)
}

// VerifyFeedEventIDDelegation looks up eventID in the feed and verifies its delegation_id
// and delegate sender identity against registered trust anchors.
func VerifyFeedEventIDDelegation(projectRoot, eventID string) (*guard.DelegationVerificationResult, error) {
	ev, err := FindFeedEventByID(projectRoot, eventID)
	if err != nil {
		return nil, err
	}
	return VerifyFeedEventDelegation(projectRoot, ev)
}
