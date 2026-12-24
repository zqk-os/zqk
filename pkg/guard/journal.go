package guard

import (
	"bufio"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	// GuardJournalStreamKind is the stream kind name for the hash-chained guard journal.
	GuardJournalStreamKind   = "guard_journal"
	guardJournalFileName     = "journal.json"
	journalScanInitialBufLen = 64 * 1024
	journalScanMaxBufLen     = 4 * 1024 * 1024
)

var guardJournalMu sync.Mutex

// GuardJournalPath returns the path to the append-only hash-chained guard journal segment.
func GuardJournalPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir, GuardJournalStreamKind, guardJournalFileName)
}

// CurrentJournalHead returns the latest entry_hash in the guard journal, or
// storage.StreamChainGenesisHash if no entries have been written yet.
func CurrentJournalHead(projectRoot string) (string, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return emptyValue, errfmt.Errorf("guard journal: project root is required")
	}
	return concurrency.WithLocked2(&guardJournalMu, func() (string, error) {
		return readJournalHeadLocked(GuardJournalPath(projectRoot))
	})
}

func readJournalHeadLocked(journalPath string) (string, error) {
	f, err := fileutil.Open(journalPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return storage.StreamChainGenesisHash, nil
		}
		return emptyValue, errfmt.Newf("guard journal: open %s", journalPath).Wrap(err)
	}
	defer closeJournalFile(f)

	scanner := newJournalScanner(f)
	lastHash := storage.StreamChainGenesisHash
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == emptyValue {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return emptyValue, errfmt.Newf("guard journal: corrupt entry in %s", journalPath).Wrap(err)
		}
		h, _ := rec[storage.StreamFieldEntryHash].(string)
		if strings.TrimSpace(h) == emptyValue {
			return emptyValue, errfmt.Errorf("guard journal: entry missing entry_hash in %s", journalPath)
		}
		lastHash = strings.TrimSpace(h)
	}
	if err := scanner.Err(); err != nil {
		return emptyValue, errfmt.Newf("guard journal: scan %s", journalPath).Wrap(err)
	}
	return lastHash, nil
}

// AppendJournalEntry appends a hash-chained entry to the guard journal and returns the new entry_hash.
func AppendJournalEntry(projectRoot, eventType, signer string, payload map[string]any) (string, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return emptyValue, errfmt.Errorf("guard journal: project root is required")
	}
	return concurrency.WithLocked2(&guardJournalMu, func() (string, error) {

		journalPath := GuardJournalPath(projectRoot)
		if err := fileutil.MkdirAll(filepath.Dir(journalPath), paths.DirPerm755); err != nil {
			return emptyValue, errfmt.Newf("guard journal: create dir").Wrap(err)
		}

		prevHash, err := readJournalHeadLocked(journalPath)
		if err != nil {
			return emptyValue, err
		}

		if strings.TrimSpace(signer) == emptyValue {
			signer = pkgctx.SystemAccountID
		}
		entry := make(map[string]any)
		for k, v := range payload {
			entry[k] = v
		}
		entry["event_type"] = eventType
		entry["timestamp"] = zqktime.NowRFC3339UTC()
		entry[storage.StreamFieldSigner] = signer
		entry[storage.StreamFieldPrevHash] = prevHash

		entryHash, err := storage.ComputeStreamEntryHash(entry)
		if err != nil {
			return emptyValue, errfmt.Newf("guard journal: compute entry hash").Wrap(err)
		}
		entry[storage.StreamFieldEntryHash] = entryHash

		raw, err := json.Marshal(entry)
		if err != nil {
			return emptyValue, errfmt.Newf("guard journal: marshal entry").Wrap(err)
		}
		raw = append(raw, '\n')

		f, err := fileutil.OpenFile(journalPath, fileutil.O_CREATE|fileutil.O_APPEND|fileutil.O_WRONLY, paths.FilePerm600)
		if err != nil {
			return emptyValue, errfmt.Newf("guard journal: open for append %s", journalPath).Wrap(err)
		}
		defer closeJournalFile(f)
		if _, err := f.Write(raw); err != nil {
			return emptyValue, errfmt.Newf("guard journal: append %s", journalPath).Wrap(err)
		}
		return entryHash, nil
	})
}

// ReadJournalEntries returns all parsed entries from the guard journal.
func ReadJournalEntries(projectRoot string) ([]map[string]any, error) {
	return concurrency.WithLocked2(&guardJournalMu, func() ([]map[string]any, error) {

		journalPath := GuardJournalPath(projectRoot)
		f, err := fileutil.Open(journalPath)
		if err != nil {
			if fileutil.IsNotExist(err) {
				return nil, nil
			}
			return nil, errfmt.Newf("guard journal: open %s", journalPath).Wrap(err)
		}
		defer closeJournalFile(f)

		scanner := newJournalScanner(f)
		var entries []map[string]any
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == emptyValue {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				return nil, errfmt.Newf("guard journal: corrupt entry").Wrap(err)
			}
			entries = append(entries, rec)
		}
		if err := scanner.Err(); err != nil {
			return nil, errfmt.Newf("guard journal: scan").Wrap(err)
		}
		return entries, nil
	})
}

func closeJournalFile(f io.Closer) {
	if err := f.Close(); err != nil {
		logging.LogSwallowedError(err)
	}
}

func newJournalScanner(f io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, journalScanInitialBufLen), journalScanMaxBufLen)
	return scanner
}
