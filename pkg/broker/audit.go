package broker

import (
	"bufio"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// BrokerAuditStreamKind is the stream kind name for the broker's tamper-evident audit log.
	BrokerAuditStreamKind = "broker_audit"

	brokerAuditFileName     = "audit.jsonl"
	auditScanInitialBufLen  = 64 * 1024
	auditScanMaxBufLen      = 4 * 1024 * 1024
	journalEventBrokerAudit = "broker_audit"
)

// AuditEntry records a single broker authorization and execution outcome in a
// tamper-evident hash-chained JSONL log.
type AuditEntry struct {
	Timestamp         time.Time      `json:"timestamp"`
	RequestID         string         `json:"request_id"`
	Principal         string         `json:"principal"`
	PersonaRef        string         `json:"persona_ref,omitempty"`
	Role              string         `json:"role,omitempty"`
	Capability        string         `json:"capability"`
	Operation         string         `json:"operation,omitempty"`
	GrantID           string         `json:"grant_id,omitempty"`
	Decision          string         `json:"decision"`
	Reason            string         `json:"reason,omitempty"`
	ExitCode          int            `json:"exit_code"`
	DurationMS        int64          `json:"duration_ms"`
	ArgumentsRedacted map[string]any `json:"arguments_redacted,omitempty"`
	PrevHash          string         `json:"prev_hash"`
	EntryHash         string         `json:"entry_hash"`
}

// AuditQueryFilter narrows the entries returned by AuditLog.Query.
type AuditQueryFilter struct {
	RequestID  string
	Principal  string
	PersonaRef string
	Role       string
	Capability string
	Operation  string
	GrantID    string
	Decision   string
	Since      *time.Time
	Until      *time.Time
	Limit      int
}

// AuditLog is a concurrency-safe, tamper-evident JSONL audit trail backed by fileutil
// and mirrored into the hash-chained guard journal.
type AuditLog struct {
	mu          sync.Mutex
	projectRoot string
	logPath     string
}

// BrokerAuditLogPath returns <projectRoot>/.zqk/streams/broker_audit/audit.jsonl.
func BrokerAuditLogPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir, BrokerAuditStreamKind, brokerAuditFileName)
}

// NewAuditLog initializes a tamper-evident broker audit log rooted at projectRoot.
func NewAuditLog(projectRoot string) (*AuditLog, error) {
	root := strings.TrimSpace(projectRoot)
	if root == emptyValue {
		return nil, errfmt.Errorf("broker audit log: project root is required")
	}
	return &AuditLog{
		projectRoot: root,
		logPath:     BrokerAuditLogPath(root),
	}, nil
}

// Path returns the filesystem path of the JSONL audit log.
func (l *AuditLog) Path() string {
	if l == nil {
		return emptyValue
	}
	return l.logPath
}

// Record appends entry to the hash-chained JSONL audit log and mirrors a summary
// entry into the guard journal.
func (l *AuditLog) Record(entry AuditEntry) (AuditEntry, error) {
	if l == nil {
		return AuditEntry{}, errfmt.Errorf("broker audit log is nil")
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	} else {
		entry.Timestamp = entry.Timestamp.UTC()
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if err := fileutil.MkdirAll(filepath.Dir(l.logPath), paths.DirPerm755); err != nil {
		return AuditEntry{}, errfmt.Newf("broker audit log: create dir").Wrap(err)
	}

	prevHash, err := l.readHeadHashLocked()
	if err != nil {
		return AuditEntry{}, err
	}
	entry.PrevHash = prevHash

	entryHash, err := computeAuditEntryHash(entry)
	if err != nil {
		return AuditEntry{}, errfmt.Newf("broker audit log: compute entry hash").Wrap(err)
	}
	entry.EntryHash = entryHash

	raw, err := json.Marshal(entry)
	if err != nil {
		return AuditEntry{}, errfmt.Newf("broker audit log: marshal entry").Wrap(err)
	}
	raw = append(raw, '\n')

	f, err := fileutil.OpenFile(l.logPath, fileutil.O_CREATE|fileutil.O_APPEND|fileutil.O_WRONLY, paths.FilePerm600)
	if err != nil {
		return AuditEntry{}, errfmt.Newf("broker audit log: open for append %s", l.logPath).Wrap(err)
	}
	_, writeErr := f.Write(raw)
	closeErr := f.Close()
	if writeErr != nil {
		return AuditEntry{}, errfmt.Newf("broker audit log: append %s", l.logPath).Wrap(writeErr)
	}
	if closeErr != nil {
		return AuditEntry{}, errfmt.Newf("broker audit log: close %s", l.logPath).Wrap(closeErr)
	}

	if _, jErr := guard.AppendJournalEntry(l.projectRoot, journalEventBrokerAudit, entry.Principal, map[string]any{
		"request_id":  entry.RequestID,
		"principal":   entry.Principal,
		"persona_ref": entry.PersonaRef,
		"role":        entry.Role,
		"capability":  entry.Capability,
		"operation":   entry.Operation,
		"grant_id":    entry.GrantID,
		"decision":    entry.Decision,
		"reason":      entry.Reason,
		"exit_code":   entry.ExitCode,
		"duration_ms": entry.DurationMS,
		"audit_hash":  entry.EntryHash,
	}); jErr != nil {
		return AuditEntry{}, errfmt.Newf("broker audit log: append guard journal").Wrap(jErr)
	}

	return entry, nil
}

// Query returns all persisted audit entries matching filter in chronological order.
func (l *AuditLog) Query(filter AuditQueryFilter) ([]AuditEntry, error) {
	if l == nil {
		return nil, errfmt.Errorf("broker audit log is nil")
	}

	return concurrency.WithLocked2(&l.mu, func() ([]AuditEntry, error) {

		all, err := l.readAllLocked()
		if err != nil {
			return nil, err
		}

		reqID := strings.TrimSpace(filter.RequestID)
		principal := strings.TrimSpace(filter.Principal)
		personaRef := strings.TrimSpace(filter.PersonaRef)
		role := strings.TrimSpace(filter.Role)
		capability := strings.TrimSpace(filter.Capability)
		operation := strings.TrimSpace(filter.Operation)
		grantID := strings.TrimSpace(filter.GrantID)
		decision := strings.TrimSpace(filter.Decision)

		matched := make([]AuditEntry, 0, len(all))
		for _, e := range all {
			if reqID != emptyValue && e.RequestID != reqID {
				continue
			}
			if principal != emptyValue && e.Principal != principal {
				continue
			}
			if personaRef != emptyValue && e.PersonaRef != personaRef {
				continue
			}
			if role != emptyValue && !strings.EqualFold(e.Role, role) {
				continue
			}
			if capability != emptyValue && e.Capability != capability {
				continue
			}
			if operation != emptyValue && e.Operation != operation {
				continue
			}
			if grantID != emptyValue && e.GrantID != grantID {
				continue
			}
			if decision != emptyValue && e.Decision != decision {
				continue
			}
			if filter.Since != nil && e.Timestamp.Before(filter.Since.UTC()) {
				continue
			}
			if filter.Until != nil && e.Timestamp.After(filter.Until.UTC()) {
				continue
			}
			matched = append(matched, e)
			if filter.Limit > 0 && len(matched) >= filter.Limit {
				break
			}
		}
		return matched, nil
	})
}

// VerifyChain validates the entire hash chain from genesis to the latest entry,
// failing closed if any entry was modified, reordered, or truncated.
func (l *AuditLog) VerifyChain() error {
	if l == nil {
		return errfmt.Errorf("broker audit log is nil")
	}

	return concurrency.WithLocked(&l.mu, func() error {

		all, err := l.readAllLocked()
		if err != nil {
			return err
		}

		expectedPrev := storage.StreamChainGenesisHash
		for idx, entry := range all {
			if entry.PrevHash != expectedPrev {
				return errfmt.Errorf("broker audit log chain broken at index %d (request_id=%s): prev_hash=%q want %q", idx, entry.RequestID, entry.PrevHash, expectedPrev)
			}
			computed, hashErr := computeAuditEntryHash(entry)
			if hashErr != nil {
				return errfmt.Newf("broker audit log: recompute hash at index %d", idx).Wrap(hashErr)
			}
			if entry.EntryHash != computed {
				return errfmt.Errorf("broker audit log tampered at index %d (request_id=%s): entry_hash=%q want %q", idx, entry.RequestID, entry.EntryHash, computed)
			}
			expectedPrev = entry.EntryHash
		}
		return nil
	})
}

func (l *AuditLog) readHeadHashLocked() (string, error) {
	all, err := l.readAllLocked()
	if err != nil {
		return emptyValue, err
	}
	if len(all) == 0 {
		return storage.StreamChainGenesisHash, nil
	}
	last := strings.TrimSpace(all[len(all)-1].EntryHash)
	if last == emptyValue {
		return emptyValue, errfmt.Errorf("broker audit log: last entry missing entry_hash in %s", l.logPath)
	}
	return last, nil
}

func (l *AuditLog) readAllLocked() ([]AuditEntry, error) {
	f, err := fileutil.Open(l.logPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, errfmt.Newf("broker audit log: open %s", l.logPath).Wrap(err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, auditScanInitialBufLen), auditScanMaxBufLen)

	var entries []AuditEntry
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == emptyValue {
			continue
		}
		var entry AuditEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return nil, errfmt.Newf("broker audit log: corrupt entry in %s", l.logPath).Wrap(err)
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, errfmt.Newf("broker audit log: scan %s", l.logPath).Wrap(err)
	}
	return entries, nil
}

func computeAuditEntryHash(entry AuditEntry) (string, error) {
	raw, err := json.Marshal(entry)
	if err != nil {
		return emptyValue, err
	}
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err != nil {
		return emptyValue, err
	}
	return storage.ComputeStreamEntryHash(rec)
}
