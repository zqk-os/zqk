package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/tde"
)

func (m *UIModel) inboxSeatID() string {
	if coord := agentfeed.CoordinatorSeatID(m.ProjectRoot); coord != "" {
		return coord
	}
	if len(agentfeed.DefaultPeerSeatIDs) > 0 {
		return agentfeed.DefaultPeerSeatIDs[0]
	}
	return "peer-agent-1"
}

// RefreshInbox queries the agentfeed and TDE staging WAL for unacknowledged inbox items and staged interrupt envelopes.
func (m *UIModel) RefreshInbox() {
	if m.ProjectRoot == "" {
		return
	}
	var items []InboxItemRow
	// 1. Check correspondence for coordinator / active seat
	snap, err := agentfeed.LoadCorrespondence(m.ProjectRoot, agentfeed.Seat{
		AgentID: m.inboxSeatID(),
	}, 20)
	if err == nil {
		for _, u := range snap.InboxUnacked {
			items = append(items, InboxItemRow{
				ID:        u.EventID,
				Type:      "correspondence",
				Sender:    u.FromAgentID,
				Target:    u.ToAgentID,
				Summary:   u.Summary,
				Timestamp: u.Timestamp,
				Status:    "unacked",
			})
		}
	}
	// 2. Check staged TDE envelopes
	activeEnvs, err := tde.LoadActive(m.ProjectRoot)
	if err == nil {
		for _, env := range activeEnvs {
			items = append(items, InboxItemRow{
				ID:        env.ID,
				Type:      "tde_envelope",
				Sender:    "wal",
				Target:    env.TargetID,
				Summary:   fmt.Sprintf("%s %s (%s)", env.Operation, env.Kind, env.TargetID),
				Timestamp: env.CreatedAt.UTC().Format(time.RFC3339),
				Status:    string(env.Status),
			})
		}
	}
	m.InboxItems = items
}

// GetVisibleInboxItems returns inbox items matching the active search query filter.
func (m *UIModel) GetVisibleInboxItems() []InboxItemRow {
	if m.SearchQuery == "" {
		return m.InboxItems
	}
	var res []InboxItemRow
	for _, it := range m.InboxItems {
		if m.matchesQuery(it.ID, it.Sender, it.Target, it.Summary, it.Type, it.Status) {
			res = append(res, it)
		}
	}
	return res
}

// AcknowledgeInboxItem acknowledges an unacknowledged correspondence item or commits a staged TDE envelope.
func (m *UIModel) AcknowledgeInboxItem(itemID string) bool {
	if m.ProjectRoot == "" || strings.TrimSpace(itemID) == "" {
		return false
	}
	trimmedID := strings.TrimSpace(itemID)

	// Check if this is a staged TDE envelope
	activeEnvs, err := tde.LoadActive(m.ProjectRoot)
	if err == nil {
		for _, env := range activeEnvs {
			if env.ID == trimmedID {
				wal, wErr := tde.NewStagingWAL(m.ProjectRoot)
				if wErr != nil {
					m.SetDynamicMessage(fmt.Sprintf("Error opening staging WAL: %v", wErr))
					return false
				}
				defer wal.Close()
				if cErr := wal.MarkCommitted(env.ID); cErr != nil {
					m.SetDynamicMessage(fmt.Sprintf("Error committing envelope: %v", cErr))
					return false
				}
				if sErr := wal.Sync(); sErr != nil {
					m.SetDynamicMessage(fmt.Sprintf("Error syncing WAL: %v", sErr))
					return false
				}
				m.SetDynamicMessage(fmt.Sprintf("Committed staged envelope %s", env.ID))
				m.RefreshInbox()
				return true
			}
		}
	}

	// Otherwise treat as agentfeed correspondence
	agentID := m.inboxSeatID()
	personaRef := agentfeed.SeatPersonaRef(m.ProjectRoot, agentID)
	if personaRef == "" {
		personaRef = "PER-DEFAULT-OPERATOR"
	}

	_, pErr := agentfeed.AppendPeerAck(m.ProjectRoot, agentID, personaRef, trimmedID, "Acknowledged via Mission Control Console")
	if pErr != nil {
		m.SetDynamicMessage(fmt.Sprintf("Failed to ack inbox item: %v", pErr))
		return false
	}

	if _, cErr := agentfeed.CompletePeerAckAwaits(m.ProjectRoot, trimmedID, agentID); cErr != nil {
		m.SetDynamicMessage(fmt.Sprintf("Ack recorded; note: %v", cErr))
	} else {
		m.SetDynamicMessage(fmt.Sprintf("Acknowledged inbox correspondence %s", trimmedID))
	}
	m.RefreshInbox()
	return true
}

// RespondInboxItem dispatches a response message to the sender of an inbox correspondence item.
func (m *UIModel) RespondInboxItem(itemID, message string) bool {
	if m.ProjectRoot == "" || strings.TrimSpace(itemID) == "" || strings.TrimSpace(message) == "" {
		return false
	}
	trimmedID := strings.TrimSpace(itemID)
	trimmedMsg := strings.TrimSpace(message)

	agentID := "operator"
	if coord := agentfeed.CoordinatorSeatID(m.ProjectRoot); coord != "" {
		agentID = coord
	}

	// Find sender from loaded inbox items
	targetAgent := "coordinator"
	for _, it := range m.InboxItems {
		if it.ID == trimmedID {
			if it.Sender != "" && it.Sender != agentID && it.Sender != "wal" {
				targetAgent = it.Sender
			}
			break
		}
	}

	_, aErr := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: m.ProjectRoot,
		Message:     trimmedMsg,
		AgentID:     agentID,
		ToAgentID:   targetAgent,
		Sender:      agentfeed.FeedSenderHumanSteer,
		EventType:   agentfeed.FeedEventTypeMeshStatus,
		SelfACK:     true,
	})
	if aErr != nil {
		m.SetDynamicMessage(fmt.Sprintf("Failed to dispatch inbox response: %v", aErr))
		return false
	}

	if _, cErr := agentfeed.CompletePeerAckAwaits(m.ProjectRoot, trimmedID, agentID); cErr != nil {
		m.SetDynamicMessage(fmt.Sprintf("Response dispatched to %s; note: %v", targetAgent, cErr))
	} else {
		m.SetDynamicMessage(fmt.Sprintf("Responded to %s (%s)", targetAgent, trimmedID))
	}
	m.RefreshInbox()
	return true
}

// openSwarmInboxDetail constructs an ItemDetailModel for the selected inbox item on TabSwarm.
func (m *UIModel) openSwarmInboxDetail(idx int) {
	items := m.GetVisibleInboxItems()
	if idx < 0 || idx >= len(items) {
		return
	}
	item := items[idx]
	details := []string{
		fmt.Sprintf("Item ID       : %s", item.ID),
		fmt.Sprintf("Item Type     : %s", item.Type),
		fmt.Sprintf("Sender        : %s", item.Sender),
		fmt.Sprintf("Target        : %s", item.Target),
		fmt.Sprintf("Status        : %s", item.Status),
		fmt.Sprintf("Timestamp     : %s", item.Timestamp),
	}
	if item.Summary != "" {
		details = append(details, fmt.Sprintf("Summary       : %s", item.Summary))
	}
	m.DetailModal = &ItemDetailModel{
		Kind:      item.Type,
		ID:        item.ID,
		Status:    item.Status,
		Title:     fmt.Sprintf("%s -> %s", item.Sender, item.Target),
		Timestamp: item.Timestamp,
		Actor:     item.Sender,
		Summary:   item.Summary,
		Details:   details,
	}
}
