package tui

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var digitTabMap = map[byte]int{
	'1': TabState,
	'2': TabAudit,
	'3': TabSwarm,
	'4': TabPM,
	'5': TabMetrics,
	'6': TabScheduler,
	'7': TabQA,
	'8': TabHealth,
}

func writeStdoutString(s string) {
	if _, err := os.Stdout.WriteString(s); err != nil {
		logging.LogSwallowedError(err)
	}
}

// SetupRawTerminal puts the terminal into raw mode, enters alternate buffer, and hides cursor.
// It returns a restore function that reverts all changes.
func SetupRawTerminal(stdinFd int) (func(), error) {
	oldState, err := term.MakeRaw(stdinFd)
	if err != nil {
		return nil, err
	}
	writeStdoutString(AnsiAltBufferEnter + AnsiClearScreen + AnsiHomeCursor + AnsiHideCursor)
	restore := func() {
		writeStdoutString(AnsiShowCursor + AnsiAltBufferExit + CRLF)
		if rErr := term.Restore(stdinFd, oldState); rErr != nil {
			logging.LogSwallowedError(rErr)
		}
	}
	return restore, nil
}

// RunTUI starts the interactive full-screen mission control session without external CLI ports.
func RunTUI(ctx context.Context, projectRoot string, initialTab string, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) error {
	return RunTUIWithPorts(ctx, projectRoot, initialTab, sp, sec, DataPorts{})
}

func refreshAllModelData(ctx context.Context, m *UIModel, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	m.RefreshMutations()
	m.RefreshAuditEvents()
	m.RefreshObjects()
	m.RefreshQA(ctx, sp, sec)
	if sp != nil && sec != nil {
		m.RefreshSwarm(ctx, sp, sec)
		m.RefreshPM(ctx, sp, sec)
		m.RefreshMetrics(ctx, sp, sec)
		m.RefreshScheduler(ctx, sp, sec)
	}
}

// RunTUIWithPorts starts the interactive full-screen mission control session with injected data ports.
func RunTUIWithPorts(ctx context.Context, projectRoot string, initialTab string, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, ports DataPorts) error {
	stdinFd := fileutil.TermFdInt(os.Stdin)
	stdoutFd := fileutil.TermFdInt(os.Stdout)

	if !term.IsTerminal(stdinFd) || !term.IsTerminal(stdoutFd) {
		m := NewUIModelWithPorts(projectRoot, initialTab, ports)
		defer m.Close()
		m.Storage = sp
		m.SecCtx = sec
		m.Width, m.Height = 100, 30
		refreshAllModelData(ctx, m, sp, sec)
		writeStdoutString(Render(m))
		return nil
	}

	restore, err := SetupRawTerminal(stdinFd)
	if err != nil {
		return err
	}
	defer restore()

	m := NewUIModelWithPorts(projectRoot, initialTab, ports)
	defer m.Close()
	m.Storage = sp
	m.SecCtx = sec
	if w, h, sErr := term.GetSize(stdoutFd); sErr == nil {
		m.Width, m.Height = w, h
	} else {
		m.Width, m.Height = 80, 24
	}

	refreshAllModelData(ctx, m, sp, sec)
	writeScreen(Render(m))
	return runTUIEventLoop(ctx, m, stdoutFd, sp, sec)
}

func runTUIEventLoop(ctx context.Context, m *UIModel, stdoutFd int, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) error {
	keyCh := make(chan []byte, 16)
	stdin := os.Stdin
	goroutinelabels.NewGoroutine("tui_stdin_reader", "reading keyboard input for live dashboard TUI").
		AsControlPlane().
		StartSimple(func() {
			buf := make([]byte, 16)
			for {
				n, rErr := stdin.Read(buf)
				if rErr != nil {
					return
				}
				if n > 0 {
					cp := make([]byte, n)
					copy(cp, buf[:n])
					keyCh <- cp
				}
			}
		})

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	refreshTicker := time.NewTicker(1 * time.Second)
	defer refreshTicker.Stop()

	renderScreen := func() {
		curW, curH, sErr := term.GetSize(stdoutFd)
		if sErr == nil && (curW != m.Width || curH != m.Height) {
			m.Width, m.Height = curW, curH
			writeStdoutString(AnsiClearScreen)
		}
		writeScreen(Render(m))
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sigCh:
			return nil
		case rawKeys := <-keyCh:
			prevTab := m.ActiveTab
			if handleInput(m, rawKeys) {
				return nil
			}
			if m.ActiveTab != prevTab {
				m.RefreshActiveTab(ctx, sp, sec)
			}
			renderScreen()
		case <-refreshTicker.C:
			m.RefreshActiveTab(ctx, sp, sec)
			renderScreen()
		}
	}
}

// writeScreen handles rendering in terminal raw mode.
// In raw mode, standard '\n' only performs line-feed without resetting column position
// (the "staircase effect" cascading diagonally down and to the right).
// writeScreen clears each line remainder, appends an explicit CRLF, and finally clears
// from cursor to the bottom of the screen (AnsiClearToBottom) to erase any old lines.
func writeScreen(s string) {
	lines := strings.Split(s, "\n")
	var buf strings.Builder
	buf.WriteString(AnsiHomeCursor)
	for i, line := range lines {
		buf.WriteString(line)
		buf.WriteString(AnsiClearToEOL)
		if i < len(lines)-1 {
			buf.WriteString(CRLF)
		}
	}
	buf.WriteString(AnsiClearToBottom)
	writeStdoutString(buf.String())
}

func handleInput(m *UIModel, key []byte) bool {
	if len(key) == 0 {
		return false
	}

	if m.DetailModal != nil {
		return handleModalInput(m, key)
	}

	if m.IsSearching {
		return handleSearchInput(m, key)
	}

	if len(key) == 1 && key[0] == KeyEsc && m.SearchQuery != "" {
		m.SearchQuery = ""
		m.SearchBuffer = ""
		m.SelectedIndex = 0
		m.ScrollOffset = 0
		return false
	}

	if key[0] == 'q' || key[0] == 'Q' || key[0] == KeyCtrlC || (len(key) == 1 && key[0] == KeyEsc) {
		return true
	}

	if len(key) == 1 {
		handleSingleKeyInput(m, key[0])
		return false
	}

	if len(key) >= 3 && key[0] == CSIPrefixEsc && key[1] == CSIPrefixBracket {
		handleEscapeSeqInput(m, key[2])
	}
	return false
}

func handleModalInput(m *UIModel, key []byte) bool {
	if m.DetailModal.Kind == objects.KindSchedulerJob && len(key) == 1 {
		if key[0] == 't' || key[0] == 'T' {
			m.TriggerScheduledJob(m.DetailModal.ID, 0)
			return false
		}
		if key[0] == 'd' || key[0] == 'D' {
			m.TriggerScheduledJob(m.DetailModal.ID, 10)
			return false
		}
	}
	if m.DetailModal.Kind == objects.KindTestCase && len(key) == 1 && (key[0] == 't' || key[0] == 'T') {
		m.TriggerQARescan()
		return false
	}
	if (m.DetailModal.Kind == "inbox_item" || m.DetailModal.Kind == "correspondence" || m.DetailModal.Kind == "tde_envelope") && len(key) == 1 {
		if key[0] == 'a' || key[0] == 'A' {
			m.AcknowledgeInboxItem(m.DetailModal.ID)
			m.DetailModal = nil
			return false
		}
		if key[0] == 'y' || key[0] == 'Y' {
			m.RespondInboxItem(m.DetailModal.ID, "Acknowledged and resolved via Mission Control Console")
			m.DetailModal = nil
			return false
		}
	}
	if (len(key) == 1 && (key[0] == KeyEsc || key[0] == KeyBackspace || key[0] == 'q' || key[0] == 'Q')) ||
		(len(key) >= 3 && key[0] == CSIPrefixEsc && key[1] == CSIPrefixBracket) {
		m.DetailModal = nil
		return false
	}
	return key[0] == KeyCtrlC
}

func handleSearchInput(m *UIModel, key []byte) bool {
	if len(key) != 1 {
		return false
	}
	switch key[0] {
	case KeyEnter, '\n':
		m.SearchQuery = strings.TrimSpace(m.SearchBuffer)
		m.IsSearching = false
		m.SelectedIndex = 0
		m.ScrollOffset = 0
	case KeyEsc:
		m.IsSearching = false
		m.SearchBuffer = ""
		m.SearchQuery = ""
		m.SelectedIndex = 0
		m.ScrollOffset = 0
	case KeyBackspace, 8:
		if len(m.SearchBuffer) > 0 {
			m.SearchBuffer = m.SearchBuffer[:len(m.SearchBuffer)-1]
			m.SearchQuery = m.SearchBuffer
			m.SelectedIndex = 0
			m.ScrollOffset = 0
		}
	case KeyCtrlC, 21:
		m.SearchBuffer = ""
		m.SearchQuery = ""
		m.SelectedIndex = 0
	default:
		if key[0] >= 32 && key[0] <= 126 {
			m.SearchBuffer += string(key[0])
			m.SearchQuery = m.SearchBuffer
			m.SelectedIndex = 0
			m.ScrollOffset = 0
		}
	}
	return false
}

func switchModelTab(m *UIModel, tab int) {
	m.ActiveTab = tab
	m.ScrollOffset = 0
	m.SelectedIndex = 0
	m.AutoScroll = true
	writeStdoutString(AnsiClearScreen)
}

func moveSelectionStep(m *UIModel, delta int) {
	if delta < 0 {
		m.AutoScroll = false
		m.ScrollOffset = 0
		if m.SelectedIndex > 0 {
			m.SelectedIndex--
		}
		return
	}
	m.ScrollOffset = 0
	maxRows := m.GetCurrentRowCount()
	if maxRows > 0 && m.SelectedIndex >= maxRows-1 {
		m.AutoScroll = true
	}
	if maxRows > 0 && m.SelectedIndex < maxRows-1 {
		m.SelectedIndex++
	}
}

func handleSingleKeyInput(m *UIModel, k byte) {
	if tab, ok := digitTabMap[k]; ok {
		switchModelTab(m, tab)
		return
	}

	switch k {
	case '/':
		m.IsSearching = true
		m.SearchBuffer = m.SearchQuery
	case 'n':
		if maxRows := m.GetCurrentRowCount(); maxRows > 0 {
			m.SelectedIndex = (m.SelectedIndex + 1) % maxRows
		}
	case 'N':
		if maxRows := m.GetCurrentRowCount(); maxRows > 0 {
			m.SelectedIndex = (m.SelectedIndex - 1 + maxRows) % maxRows
		}
	case 'g':
		handleTopToggleKey(m)
	case 'G':
		handleBottomToggleKey(m)
	case KeyTab:
		switchModelTab(m, (m.ActiveTab+1)%TotalTabs)
	case KeyEnter, '\n':
		m.OpenSelectedItemDetail()
	case KeySpace:
		m.AutoScroll = !m.AutoScroll
		if m.AutoScroll {
			m.ScrollOffset = 0
		}
	case '?':
		m.ShowHelp = !m.ShowHelp
		writeStdoutString(AnsiClearScreen)
	case 'z', 'Z':
		m.CycleEditorProfile()
		writeStdoutString(AnsiClearScreen)
	case 'r', 'R':
		refreshFullModelFromInput(m)
	case 't', 'T':
		handleTriggerKey(m)
	case 'c', 'C', 'a', 'A', 'w', 'W', 'd', 'D', 'p', 'P', 'm', 'M', 's', 'S', 'b', 'B':
		handleActionCenterOrTabKey(m, k)
	case 'k', 'K':
		moveSelectionStep(m, -1)
	case 'j', 'J':
		moveSelectionStep(m, 1)
	}
}

func handleTopToggleKey(m *UIModel) {
	maxRows := m.GetCurrentRowCount()
	if maxRows <= 0 {
		return
	}
	if m.SelectedIndex == 0 && maxRows > 1 {
		m.SelectedIndex = maxRows - 1
		m.ScrollOffset = 0
		m.AutoScroll = true
		return
	}
	m.SelectedIndex = 0
	m.ScrollOffset = 0
	m.AutoScroll = false
}

func handleBottomToggleKey(m *UIModel) {
	maxRows := m.GetCurrentRowCount()
	if maxRows <= 0 {
		return
	}
	if m.SelectedIndex == maxRows-1 && maxRows > 1 {
		m.SelectedIndex = 0
		m.ScrollOffset = 0
		m.AutoScroll = false
		return
	}
	m.SelectedIndex = maxRows - 1
	m.ScrollOffset = 0
	m.AutoScroll = true
}

func refreshFullModelFromInput(m *UIModel) {
	ctx := context.Background()
	refreshAllModelData(ctx, m, m.Storage, m.SecCtx)
	m.RefreshHealth()
	m.RefreshInbox()
}

func handleTriggerKey(m *UIModel) {
	switch m.ActiveTab {
	case TabScheduler:
		jobs := m.GetVisibleSchedulerJobs()
		if m.SelectedIndex < len(jobs) {
			m.TriggerScheduledJob(jobs[m.SelectedIndex].ID, 0)
		}
	case TabQA:
		m.TriggerQARescan()
	}
}

func handleActionCenterOrTabKey(m *UIModel, k byte) {
	switch m.ActiveTab {
	case TabHealth:
		m.TriggerActionCenter(string(k))
	case TabScheduler:
		if k == 'd' || k == 'D' {
			jobs := m.GetVisibleSchedulerJobs()
			if m.SelectedIndex < len(jobs) {
				m.TriggerScheduledJob(jobs[m.SelectedIndex].ID, 10)
			}
		}
	case TabSwarm:
		if k == 'a' || k == 'A' {
			items := m.GetVisibleInboxItems()
			if m.SelectedIndex < len(items) {
				m.AcknowledgeInboxItem(items[m.SelectedIndex].ID)
			}
		}
	}
}

func handleEscapeSeqInput(m *UIModel, code byte) {
	switch code {
	case 'H':
		if maxRows := m.GetCurrentRowCount(); maxRows > 0 {
			m.SelectedIndex = 0
			m.ScrollOffset = 0
			m.AutoScroll = false
		}
	case 'F':
		if maxRows := m.GetCurrentRowCount(); maxRows > 0 {
			m.SelectedIndex = maxRows - 1
			m.ScrollOffset = 0
			m.AutoScroll = true
		}
	case SeqCodeArrowUp:
		moveSelectionStep(m, -1)
	case SeqCodeArrowDown:
		moveSelectionStep(m, 1)
	case SeqCodePageUp:
		m.AutoScroll = false
		m.ScrollOffset = 0
		m.SelectedIndex -= 10
		if m.SelectedIndex < 0 {
			m.SelectedIndex = 0
		}
	case SeqCodePageDown:
		m.ScrollOffset = 0
		maxRows := m.GetCurrentRowCount()
		m.SelectedIndex += 10
		if maxRows > 0 && m.SelectedIndex >= maxRows-1 {
			m.AutoScroll = true
		}
		if maxRows > 0 && m.SelectedIndex >= maxRows {
			m.SelectedIndex = maxRows - 1
		}
	case SeqCodeShiftTab:
		switchModelTab(m, (m.ActiveTab-1+TotalTabs)%TotalTabs)
	}
}
