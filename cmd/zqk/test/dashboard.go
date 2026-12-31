package test

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/accumulator"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// defaultDashboardStorageFactoryProvider injects storage factory construction for test dashboard adapters.
var defaultDashboardStorageFactoryProvider = storage.NewStorageFactory

func resolveDashboardStorage(ctx context.Context, projectRoot string) storage.ObjectStorageProvider {
	if projectRoot == "" {
		return nil
	}
	factory, err := defaultDashboardStorageFactoryProvider(ctx, projectRoot)
	if err != nil || factory == nil {
		logDashboardBestEffort("initialize dashboard storage factory", err)
		return nil
	}
	return factory.GetStorage()
}

func logDashboardBestEffort(op string, err error) {
	if err == nil {
		return
	}
	logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
		Debug(op).
		WithError(err).
		Log()
}

func makeStorageReader(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *storage.SecurityContext) func(string) map[string]any {
	return func(id string) map[string]any {
		if id == "" {
			return nil
		}
		obj, err := sp.Read(ctx, secCtx, id)
		if err != nil {
			return nil
		}
		return obj
	}
}

func makeCachedStorageReader(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *storage.SecurityContext) func(string) map[string]any {
	objCache := make(map[string]map[string]any)
	return func(id string) map[string]any {
		if id == "" {
			return nil
		}
		if cached, ok := objCache[id]; ok {
			return cached
		}
		obj, err := sp.Read(ctx, secCtx, id)
		if err != nil || obj == nil {
			return nil
		}
		objCache[id] = obj
		return obj
	}
}

// LineageNode represents a node in the upward/downward traceability chain.
type LineageNode struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Title  string `json:"title,omitempty"`
}

// LineageChain models the lineage from the Root Object to the Test Case.
// Invariant: A traceability chain is considered intact when it displays the full lineage from the test case to the root object.
type LineageChain struct {
	RootObject   *LineageNode   `json:"root_object,omitempty"`
	Requirements []*LineageNode `json:"requirements,omitempty"`
	BacklogItems []*LineageNode `json:"backlog_items,omitempty"`
	Milestones   []*LineageNode `json:"milestones,omitempty"`
	IsIntact     bool           `json:"is_intact"`
	BrokenReason string         `json:"broken_reason,omitempty"`
}

// UnboundCriterionModel represents a test-related criterion not currently linked to any test_case.
type UnboundCriterionModel struct {
	ID               string        `json:"id"`
	Title            string        `json:"title"`
	Status           string        `json:"status"`
	Category         string        `json:"category"`
	ValidationMethod string        `json:"validation_method,omitempty"`
	Lineage          *LineageChain `json:"lineage,omitempty"`
}

// CriterionState tracks in-memory state of a single criterion.
type CriterionState struct {
	ID               string    `json:"id"`
	Status           string    `json:"status"`
	Description      string    `json:"description,omitempty"`
	EvidenceGrade    string    `json:"evidence_grade,omitempty"`
	MinEvidenceGrade string    `json:"min_evidence_grade,omitempty"`
	LastSatisfied    time.Time `json:"last_satisfied,omitempty"`
}

// TestCaseModel represents a test case and its linked criteria for the dashboard.
type TestCaseModel struct {
	ID                 string            `json:"id"`
	Title              string            `json:"title"`
	Status             string            `json:"status"`
	Description        string            `json:"description,omitempty"`
	PathOrID           string            `json:"path_or_id,omitempty"`
	Scope              string            `json:"scope,omitempty"`
	Category           string            `json:"category,omitempty"`
	EvidenceGrade      string            `json:"evidence_grade,omitempty"`
	Lineage            *LineageChain     `json:"lineage,omitempty"`
	RequirementRefs    []string          `json:"requirement_refs,omitempty"`
	BacklogItemRefs    []string          `json:"backlog_item_refs,omitempty"`
	GoalRefs           []string          `json:"goal_refs,omitempty"`
	Criteria           []*CriterionState `json:"criteria"`
	RemainingOpenCount int               `json:"remaining_open_count"`
	TotalCriteria      int               `json:"total_criteria"`
	CompletedCriteria  int               `json:"completed_criteria"`
}

// LifecycleEventSummary records recent criteria satisfied events for the live ticker.
type LifecycleEventSummary struct {
	Timestamp   time.Time         `json:"timestamp"`
	EventType   string            `json:"event_type"`
	CriterionID string            `json:"criterion_id,omitempty"`
	ObjectID    string            `json:"object_id,omitempty"`
	Kind        string            `json:"kind,omitempty"`
	Scope       map[string]string `json:"scope,omitempty"`
	Message     string            `json:"message"`
}

// DashboardState holds the complete state of the test dashboard.
type DashboardState struct {
	mu                  sync.RWMutex
	walWG               sync.WaitGroup
	projectRoot         string
	storage             storage.ObjectStorageProvider
	TestCases           map[string]*TestCaseModel
	TestCaseOrder       []string
	CriteriaIndex       map[string][]*TestCaseModel // maps criterionID -> referencing test cases
	UnboundTestCriteria []*UnboundCriterionModel
	RecentEvents        []LifecycleEventSummary
	LastUpdated         time.Time
	engine              *accumulator.Engine[*DashboardLitePayload]
}

// NewDashboardState initializes an empty DashboardState.
func NewDashboardState() *DashboardState {
	return &DashboardState{
		TestCases:           make(map[string]*TestCaseModel),
		CriteriaIndex:       make(map[string][]*TestCaseModel),
		UnboundTestCriteria: make([]*UnboundCriterionModel, 0),
		RecentEvents:        make([]LifecycleEventSummary, 0, 20),
		LastUpdated:         time.Now(),
	}
}

// NewDashboardStateWithProjectRoot initializes a DashboardState attached to a project root and accumulator engine.
func NewDashboardStateWithProjectRoot(projectRoot string) *DashboardState {
	state := NewDashboardState()
	state.projectRoot = projectRoot
	state.EnsureEngine(projectRoot)
	if projectRoot != "" {
		if _, err := state.LoadFromLiteFile(projectRoot); err != nil {
			logDashboardBestEffort("load initial dashboard lite file", err)
		}
	}
	return state
}

// StartBackgroundWALSubscriber helper to launch SubscribeWAL with proper goroutine tracking.
func (s *DashboardState) StartBackgroundWALSubscriber(ctx context.Context, updateCh chan<- struct{}) {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	projectRoot := s.projectRoot
	s.mu.Unlock()
	if projectRoot != "" {
		s.EnsureEngine(projectRoot)
		s.mu.RLock()
		empty := len(s.TestCases) == 0
		s.mu.RUnlock()
		if empty {
			loaded, loadErr := s.LoadFromLiteFile(projectRoot)
			if loadErr != nil {
				logDashboardBestEffort("load dashboard lite file before WAL subscribe", loadErr)
			}
			if !loaded {
				if sp := resolveDashboardStorage(ctx, projectRoot); sp != nil {
					if scanErr := s.ScanFromStorage(ctx, sp); scanErr != nil {
						logDashboardBestEffort("scan dashboard from storage before WAL subscribe", scanErr)
					}
				}
			}
		}
	}
	s.mu.Lock()
	eng := s.engine
	s.mu.Unlock()
	if eng != nil {
		eng.StartBackgroundWALSubscriber(ctx, updateCh)
		return
	}

	accumulator.StartTrackedWALSubscriber(
		ctx,
		&s.walWG,
		"test-dashboard-wal-subscriber",
		"subscribing to test dashboard lifecycle events",
		func() {
			s.SubscribeWAL(ctx, projectRoot, updateCh)
		},
	)
}

// WaitBackgroundWALSubscribers blocks until all background WAL subscriber goroutines
// started on this dashboard state have exited.
func (s *DashboardState) WaitBackgroundWALSubscribers() {
	if s == nil {
		return
	}
	s.mu.RLock()
	eng := s.engine
	s.mu.RUnlock()
	if eng != nil {
		eng.WaitBackgroundWALSubscribers()
	}
	s.walWG.Wait()
}

var _ accumulator.WaitableWALSubscriber = (*DashboardState)(nil)

func init() {
	accumulator.RegisterSubscriber("test_dashboard", func(projectRoot string) accumulator.WALSubscriber {
		return NewDashboardStateWithProjectRoot(projectRoot)
	})
}

// EnsureEngine initializes or returns the attached generic accumulator engine.
func (s *DashboardState) EnsureEngine(projectRoot string) *accumulator.Engine[*DashboardLitePayload] {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.engine == nil {
		s.projectRoot = projectRoot
		spec := accumulator.AccumulatorSpec{
			Name:               "test_dashboard",
			SchemaVersion:      "1.0.0",
			ProjectRoot:        projectRoot,
			StoragePath:        LiteFilePath(projectRoot),
			StalenessTolerance: 2 * time.Minute,
		}
		eng, err := accumulator.NewEngine[*DashboardLitePayload](spec, s)
		if err != nil {
			logDashboardBestEffort("initialize dashboard accumulator engine", err)
		} else {
			s.engine = eng
		}
	}
	return s.engine
}

// Name satisfies accumulator.Accumulator interface.
func (s *DashboardState) Name() string {
	return "test_dashboard"
}

// DefaultPayload satisfies accumulator.Accumulator interface.
func (s *DashboardState) DefaultPayload() *DashboardLitePayload {
	return &DashboardLitePayload{
		SchemaVersion:       "1.0.0",
		MaterializedAt:      time.Now().UTC(),
		TestCases:           make(map[string]*TestCaseModel),
		TestCaseOrder:       make([]string, 0),
		UnboundTestCriteria: make([]*UnboundCriterionModel, 0),
		RecentEvents:        make([]LifecycleEventSummary, 0),
	}
}

// ApplyEvent satisfies accumulator.Accumulator interface.
func (s *DashboardState) ApplyEvent(ev *lifecycle.LifecycleEvent) bool {
	s.HandleLifecycleEvent(ev)
	return true
}

// BuildPayload satisfies accumulator.Accumulator interface.
func (s *DashboardState) BuildPayload() *DashboardLitePayload {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.buildPayloadLocked()
}

// ScanFromStorage satisfies accumulator.Accumulator interface.
func (s *DashboardState) ScanFromStorage(ctx context.Context, sp storage.ObjectStorageProvider) error {
	secCtx := pkgctx.NewSystemSecurityContext()
	return s.ScanFromStorageWithSecurity(ctx, sp, secCtx)
}

// ScanFromStorageWithSecurity performs a full load from storage using the provided security context.
func (s *DashboardState) ScanFromStorageWithSecurity(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *storage.SecurityContext) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sp != nil {
		s.storage = sp
	}
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}
	return s.scanFromStorageLocked(ctx, sp, secCtx, s.projectRoot, true, "", "")
}

func (s *DashboardState) getOrInitStorageLocked(ctx context.Context) storage.ObjectStorageProvider {
	if s.storage != nil {
		return s.storage
	}
	s.storage = resolveDashboardStorage(ctx, s.projectRoot)
	return s.storage
}

// WarmLiteFile builds and persists the materialized test dashboard lite file from storage.
func WarmLiteFile(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) error {
	state := NewDashboardStateWithProjectRoot(projectRoot)
	if err := state.ScanFromStorage(ctx, sp); err != nil {
		return err
	}
	return state.SaveToLiteFile(projectRoot)
}

// Engine returns the attached accumulator engine if initialized.
func (s *DashboardState) Engine() *accumulator.Engine[*DashboardLitePayload] {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.engine
}

func (s *DashboardState) applyPayloadLocked(payload *DashboardLitePayload) {
	if payload == nil {
		return
	}
	s.TestCases = payload.TestCases
	if s.TestCases == nil {
		s.TestCases = make(map[string]*TestCaseModel)
	}
	s.TestCaseOrder = payload.TestCaseOrder
	if s.TestCaseOrder == nil {
		s.TestCaseOrder = make([]string, 0)
	}
	s.ensureTestCaseOrderIntegrityLocked()
	s.UnboundTestCriteria = payload.UnboundTestCriteria
	if s.UnboundTestCriteria == nil {
		s.UnboundTestCriteria = make([]*UnboundCriterionModel, 0)
	}
	s.RecentEvents = payload.RecentEvents
	s.LastUpdated = payload.MaterializedAt

	// Rebuild in-memory lookup index
	s.CriteriaIndex = make(map[string][]*TestCaseModel)
	for _, tc := range s.TestCases {
		for _, cr := range tc.Criteria {
			s.CriteriaIndex[cr.ID] = append(s.CriteriaIndex[cr.ID], tc)
		}
	}
}

// DashboardLitePayload defines the materialized, zero-cost JSON projection for the test dashboard.
type DashboardLitePayload struct {
	SchemaVersion       string                    `json:"schema_version"`
	MaterializedAt      time.Time                 `json:"materialized_at"`
	TotalTestCases      int                       `json:"total_test_cases"`
	InFlightCount       int                       `json:"in_flight_count"`
	RegressionCount     int                       `json:"regression_count"`
	SatisfiedCriteria   int                       `json:"satisfied_criteria"`
	TotalCriteria       int                       `json:"total_criteria"`
	IntactChains        int                       `json:"intact_chains"`
	TestCases           map[string]*TestCaseModel `json:"test_cases"`
	TestCaseOrder       []string                  `json:"test_case_order"`
	UnboundTestCriteria []*UnboundCriterionModel  `json:"unbound_test_criteria,omitempty"`
	RecentEvents        []LifecycleEventSummary   `json:"recent_events,omitempty"`
}

// LiteFilePath returns the canonical on-disk path for the materialized test dashboard lite-file.
func LiteFilePath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, "test_dashboard_lite.json")
}

// LoadFromLiteFile loads the materialized dashboard projection from disk without hitting the storage layer.
func (s *DashboardState) LoadFromLiteFile(projectRoot string) (bool, error) {
	eng := s.EnsureEngine(projectRoot)
	env, err := eng.LoadFromLiteFile()
	if err != nil {
		if fileutil.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if env == nil || env.Payload == nil {
		return false, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.applyPayloadLocked(env.Payload)
	return true, nil
}

func (s *DashboardState) ensureTestCaseOrderIntegrityLocked() {
	orderSet := make(map[string]bool, len(s.TestCaseOrder))
	for _, id := range s.TestCaseOrder {
		orderSet[id] = true
	}
	for id := range s.TestCases {
		if !orderSet[id] {
			s.TestCaseOrder = append(s.TestCaseOrder, id)
			orderSet[id] = true
		}
	}
}

func (s *DashboardState) buildPayloadLocked() *DashboardLitePayload {
	s.ensureTestCaseOrderIntegrityLocked()

	payload := &DashboardLitePayload{
		SchemaVersion:       "1.0.0",
		MaterializedAt:      s.LastUpdated,
		TestCases:           s.TestCases,
		TestCaseOrder:       s.TestCaseOrder,
		UnboundTestCriteria: s.UnboundTestCriteria,
		RecentEvents:        s.RecentEvents,
	}

	intactCount := 0
	regressionCount := 0
	satCrit := 0
	totCrit := 0
	for _, tcID := range s.TestCaseOrder {
		tc := s.TestCases[tcID]
		if tc == nil {
			continue
		}
		if tc.Lineage != nil && tc.Lineage.IsIntact {
			intactCount++
		}
		if tc.Status == objects.ObjectStatusComplete && tc.RemainingOpenCount == 0 && (tc.Lineage == nil || tc.Lineage.IsIntact) {
			regressionCount++
		}
		totCrit += tc.TotalCriteria
		satCrit += tc.CompletedCriteria
	}
	payload.TotalTestCases = len(s.TestCaseOrder)
	payload.InFlightCount = payload.TotalTestCases - regressionCount
	payload.RegressionCount = regressionCount
	payload.IntactChains = intactCount
	payload.TotalCriteria = totCrit
	payload.SatisfiedCriteria = satCrit
	return payload
}

// SaveToLiteFile atomically persists the current dashboard state as a materialized lite-file via accumulator Engine.
func (s *DashboardState) SaveToLiteFile(projectRoot string) error {
	eng := s.EnsureEngine(projectRoot)
	s.mu.RLock()
	lastUpdated := s.LastUpdated
	s.mu.RUnlock()
	eng.SetLastUpdated(lastUpdated)
	return eng.SaveToLiteFile()
}

// isLiteProjectionStale reports whether storage artifacts relevant to test_case or criteria
// state have been modified after the lite-file materialization timestamp.
func isLiteProjectionStale(projectRoot string, materializedAt time.Time) bool {
	if projectRoot == "" || materializedAt.IsZero() {
		return true
	}
	tcDir := filepath.Join(projectRoot, paths.ProcessDir, objects.GetDirectoryFromKind(objects.KindTestCase))
	critDir := filepath.Join(projectRoot, paths.ProcessDir, objects.GetDirectoryFromKind(objects.KindCriteria))
	probePaths := []string{
		tcDir,
		filepath.Join(tcDir, "id_index.json"),
		filepath.Join(tcDir, "index.json"),
		critDir,
		filepath.Join(critDir, "id_index.json"),
		filepath.Join(critDir, "index.json"),
		filepath.Join(projectRoot, paths.ProjectDataDir, "cas_pending_visibility.json"),
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, "reverse-reference-index.json"),
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir, "lifecycle_events.wal"),
	}
	for _, p := range probePaths {
		if fi, err := fileutil.Stat(p); err == nil && fi.ModTime().After(materializedAt) {
			return true
		}
	}
	return false
}

type dashboardOptions struct {
	watchInterval time.Duration
	showAll       bool
	statusFilter  string
	tcFilter      string
	viewMode      string
	refresh       bool
	checkDoD      bool
	forceColor    bool
	usePager      bool
}

// NewDashboardCmd creates the `zqk test dashboard` command.
func NewDashboardCmd() *cobra.Command {
	cmd := bldr.NewTestDashboardCommandBuilder()
	if cmd.Flags().Lookup("view") == nil {
		cmd.Flags().String("view", "active", "Dashboard view mode: 'active' (lean in-flight working set), 'regression' (completed verification chains), 'all' (both)")
	}
	if cmd.Flags().Lookup("refresh") == nil {
		cmd.Flags().BoolP("refresh", "r", false, "Force full re-scan from storage and refresh the lite-file cache")
	}
	if cmd.Flags().Lookup("check-dod") == nil {
		cmd.Flags().Bool("check-dod", false, "TPM Definition of Done check: verify that 100% of active test case lineages are intact up to root")
	}
	if cmd.Flags().Lookup("color") == nil {
		cmd.Flags().Bool("color", false, "Force colored output even when stdout is not a TTY (useful when piping to 'less -R')")
	}
	if cmd.Flags().Lookup("pager") == nil {
		cmd.Flags().BoolP("pager", "p", false, "Pipe output through a pager ($PAGER or less -R) with full color support")
	}

	cmd.RunE = cli.WithProcessor(runDashboardCmd)
	return cmd
}

func parseDashboardOptions(cmd *cobra.Command) (dashboardOptions, error) {
	var flags clipkg.FlagBag
	watchStr := flags.String(cmd, "watch")
	opts := dashboardOptions{
		showAll:      flags.Bool(cmd, "all"),
		statusFilter: flags.String(cmd, "status"),
		tcFilter:     flags.String(cmd, "test-case"),
		viewMode:     flags.String(cmd, "view"),
		refresh:      flags.Bool(cmd, "refresh"),
		checkDoD:     flags.Bool(cmd, "check-dod"),
		forceColor:   flags.Bool(cmd, "color"),
		usePager:     flags.Bool(cmd, "pager"),
	}
	if err := flags.Err(); err != nil {
		return dashboardOptions{}, err
	}
	if opts.showAll {
		opts.viewMode = "all"
	}
	if opts.viewMode == "" {
		opts.viewMode = "active"
	}
	if watchStr != "0" && watchStr != "" {
		interval, err := time.ParseDuration(watchStr)
		if err != nil {
			interval = 2 * time.Second
		}
		opts.watchInterval = interval
	}
	return opts, nil
}

func runDashboardCmd(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
	opts, err := parseDashboardOptions(cmd)
	if err != nil {
		return err
	}

	if opts.forceColor || opts.usePager || ((os.Getenv("CLICOLOR_FORCE") == "1" || os.Getenv("FORCE_COLOR") == "1") && os.Getenv("NO_COLOR") == "") {
		color.NoColor = false
	}

	ctx := concurrency.ContextOrBackground(cmd.Context())
	state := NewDashboardState()
	if err := loadDashboardForCommand(ctx, state, proc, opts); err != nil {
		return err
	}

	if opts.checkDoD {
		return state.ValidateTPMDefinitionOfDone(cmd.OutOrStdout(), cmd.ErrOrStderr())
	}

	if format := cli.GetFormat(cmd); format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL || format == cli.FormatJSONRPC {
		return state.renderStructured(cmd, opts.viewMode)
	}

	if opts.watchInterval <= 0 {
		if opts.usePager {
			return runWithPager(ctx, func(w ioWriter) error {
				return state.Render(w, false, opts.viewMode)
			})
		}
		return state.Render(cmd.OutOrStdout(), false, opts.viewMode)
	}

	return runDashboardWatchMode(ctx, cmd, proc, state, opts)
}

func loadDashboardForCommand(ctx context.Context, state *DashboardState, proc *cli.Processor, opts dashboardOptions) error {
	projectRoot := proc.ProjectRoot()

	// Fast-path: load materialized lite-file unless refresh, check-dod, or specific filters requested
	useLite := !opts.refresh && !opts.checkDoD && !opts.showAll && opts.statusFilter == "" && opts.tcFilter == ""
	loaded := false
	if useLite {
		eng := state.EnsureEngine(projectRoot)
		env, err := eng.GetOrRecoverPayload(ctx, proc.Storage())
		if err == nil && env != nil && env.Payload != nil {
			// In ephemeral CLI execution (non-watch), if the projection is stale, recovering,
			// empty, or older than recent test_case/criteria/WAL storage writes, fall back
			// to synchronous storage load so newly created originated test_cases are never omitted.
			if opts.watchInterval <= 0 && (env.Stale || env.Recovering || len(env.Payload.TestCases) == 0 || isLiteProjectionStale(projectRoot, env.MaterializedAt)) {
				loaded = false
			} else {
				state.mu.Lock()
				state.applyPayloadLocked(env.Payload)
				state.LastUpdated = env.MaterializedAt
				state.mu.Unlock()
				loaded = true
			}
		}
	}

	if !loaded {
		if err := state.LoadFromStorage(ctx, proc, opts.showAll, opts.statusFilter, opts.tcFilter); err != nil {
			return err
		}
		if !opts.showAll && opts.statusFilter == "" && opts.tcFilter == "" {
			if err := state.SaveToLiteFile(projectRoot); err != nil {
				logDashboardBestEffort("materialize dashboard lite file", err)
			}
		}
	}
	return nil
}

func writeWatchANSI(out ioWriter, seq string) {
	if _, err := fmt.Fprint(out, seq); err != nil {
		logDashboardBestEffort("write watch terminal control sequence", err)
	}
}

func renderDashboardWatchFrame(out ioWriter, state *DashboardState, viewMode string) {
	writeWatchANSI(out, "\033[H")
	if err := state.Render(out, true, viewMode); err != nil {
		logDashboardBestEffort("render dashboard watch frame", err)
	}
	writeWatchANSI(out, "\033[J")
}

func runDashboardWatchMode(ctx context.Context, cmd *cobra.Command, proc *cli.Processor, state *DashboardState, opts dashboardOptions) error {
	projectRoot := proc.ProjectRoot()
	out := cmd.OutOrStdout()

	updateCh := make(chan struct{}, 10)
	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	goroutinelabels.NewGoroutine("test-dashboard-wal-subscriber", "subscribing to criteria satisfied events").
		StartSimple(func() {
			state.SubscribeWAL(subCtx, projectRoot, updateCh)
		})

	writeWatchANSI(out, "\033[2J")

	ticker := time.NewTicker(opts.watchInterval)
	defer ticker.Stop()

	renderDashboardWatchFrame(out, state, opts.viewMode)

	for {
		select {
		case <-sigCh:
			return nil
		case <-ctx.Done():
			return nil
		case <-updateCh:
			renderDashboardWatchFrame(out, state, opts.viewMode)
			if err := state.SaveToLiteFile(projectRoot); err != nil {
				logDashboardBestEffort("save dashboard lite file on WAL event", err)
			}
		case <-ticker.C:
			if err := state.LoadFromStorage(ctx, proc, opts.showAll, opts.statusFilter, opts.tcFilter); err != nil {
				logDashboardBestEffort("reload dashboard during watch tick", err)
			}
			renderDashboardWatchFrame(out, state, opts.viewMode)
			if err := state.SaveToLiteFile(projectRoot); err != nil {
				logDashboardBestEffort("save dashboard lite file on watch tick", err)
			}
		}
	}
}

// LoadFromStorage reads test cases, criteria, and their full lineage from the Knowledge Kernel.
func (s *DashboardState) LoadFromStorage(
	ctx context.Context,
	proc *cli.Processor,
	showAll bool,
	statusFilter string,
	tcFilter string,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.scanFromStorageLocked(ctx, proc.Storage(), proc.SecurityContext(), proc.ProjectRoot(), showAll, statusFilter, tcFilter)
}

func (s *DashboardState) scanFromStorageLocked(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *storage.SecurityContext,
	projectRoot string,
	showAll bool,
	statusFilter string,
	tcFilter string,
) error {
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}
	readWithCache := makeCachedStorageReader(ctx, sp, secCtx)

	orderedIDs, err := s.scanTestCasesLocked(ctx, sp, secCtx, readWithCache, showAll, statusFilter, tcFilter)
	if err != nil {
		return err
	}

	s.scanUnboundCriteriaLocked(ctx, sp, secCtx, readWithCache, showAll)
	s.sortTestCaseOrderLocked(orderedIDs)
	s.TestCaseOrder = orderedIDs

	if projectRoot == "" {
		projectRoot = s.projectRoot
	}
	if projectRoot != "" {
		s.seedRecentEventsFromWAL(projectRoot)
	}
	s.LastUpdated = time.Now()
	return nil
}

func buildTestCaseListFilter(showAll bool, statusFilter, tcFilter string) map[string]any {
	tcFilterMap := make(map[string]any)
	if tcFilter != "" {
		tcFilterMap[objects.FieldKeyID] = tcFilter
	}
	switch {
	case statusFilter != "":
		tcFilterMap[objects.FieldKeyStatus] = statusFilter
	case !showAll:
		tcFilterMap[objects.FieldKeyStatus] = map[string]any{"$ne": objects.ObjectStatusArchived}
	}
	return tcFilterMap
}

func (s *DashboardState) scanTestCasesLocked(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *storage.SecurityContext,
	readWithCache func(string) map[string]any,
	showAll bool,
	statusFilter string,
	tcFilter string,
) ([]string, error) {
	tcFields := []string{
		objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyTitle,
		objects.FieldKeyDescription,
		objects.FieldKeyPathOrID, "scope", "category",
		objects.FieldKeyCriteriaRefs, objects.FieldKeyRequirementRefs,
		objects.FieldKeyBacklogItemRefs, objects.FieldKeyGoalRefs,
		objects.FieldKeyRemainingOpenCount,
	}

	listRes, err := sp.List(ctx, secCtx, nil, storage.ListFilter{
		Kind:    objects.KindTestCase,
		Filters: buildTestCaseListFilter(showAll, statusFilter, tcFilter),
		Fields:  tcFields,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list test cases: %w", err)
	}

	s.TestCases = make(map[string]*TestCaseModel)
	s.CriteriaIndex = make(map[string][]*TestCaseModel)
	s.UnboundTestCriteria = make([]*UnboundCriterionModel, 0)
	var orderedIDs []string

	for _, tcObj := range listRes.Objects {
		id := objects.GetString(tcObj, objects.FieldKeyID)
		status := objects.GetString(tcObj, objects.FieldKeyStatus)

		if tcFilter != "" && !strings.EqualFold(id, tcFilter) {
			continue
		}
		if statusFilter != "" && !strings.EqualFold(status, statusFilter) {
			continue
		}
		if !showAll && isExemptTestCaseStatus(status) {
			continue
		}

		model := buildTestCaseModel(id, tcObj, readWithCache, "", true)
		s.TestCases[id] = model
		orderedIDs = append(orderedIDs, id)
		for _, cr := range model.Criteria {
			s.CriteriaIndex[cr.ID] = append(s.CriteriaIndex[cr.ID], model)
		}
	}

	return orderedIDs, nil
}

func buildTestCaseModel(
	tcID string,
	tcObj map[string]any,
	readWithCache func(string) map[string]any,
	defaultStatus string,
	fallbackRemainingOpen bool,
) *TestCaseModel {
	status := objects.GetString(tcObj, objects.FieldKeyStatus)
	if status == "" && defaultStatus != "" {
		status = defaultStatus
	}

	critRefs := lifecycle.StringRefsFromAny(tcObj[objects.FieldKeyCriteriaRefs])
	reqRefs := lifecycle.StringRefsFromAny(tcObj[objects.FieldKeyRequirementRefs])
	bliRefs := lifecycle.StringRefsFromAny(tcObj[objects.FieldKeyBacklogItemRefs])
	goalRefs := lifecycle.StringRefsFromAny(tcObj[objects.FieldKeyGoalRefs])

	lineage := resolveLineageChain(readWithCache, reqRefs, bliRefs, goalRefs)

	criteriaList := make([]*CriterionState, 0, len(critRefs))
	completedCount := 0
	for _, crID := range critRefs {
		cState := &CriterionState{
			ID:     crID,
			Status: objects.ObjectStatusOriginated,
		}
		if crObj := readWithCache(crID); crObj != nil {
			if st := objects.GetString(crObj, objects.FieldKeyStatus); st != "" {
				cState.Status = st
			}
			if desc := objects.GetString(crObj, objects.FieldKeyDescription); desc != "" {
				cState.Description = desc
			}
			if grade := objects.GetString(crObj, objects.FieldKeyEvidenceGrade); grade != "" {
				cState.EvidenceGrade = grade
			}
			if minGrade := objects.GetString(crObj, objects.FieldKeyMinEvidenceGrade); minGrade != "" {
				cState.MinEvidenceGrade = minGrade
			}
		}
		if isCriterionComplete(cState.Status) {
			completedCount++
		}
		criteriaList = append(criteriaList, cState)
	}

	remOpen := len(criteriaList) - completedCount
	if remOpen < 0 {
		remOpen = 0
	}
	if fallbackRemainingOpen && len(criteriaList) == 0 {
		if remVal, ok := tcObj[objects.FieldKeyRemainingOpenCount].(int); ok && remVal >= 0 {
			remOpen = remVal
		}
	}

	return &TestCaseModel{
		ID:                 tcID,
		Title:              objects.GetString(tcObj, objects.FieldKeyTitle),
		Status:             status,
		Description:        objects.GetString(tcObj, objects.FieldKeyDescription),
		PathOrID:           objects.GetString(tcObj, objects.FieldKeyPathOrID),
		Scope:              objects.GetString(tcObj, "scope"),
		Category:           objects.GetString(tcObj, "category"),
		EvidenceGrade:      objects.GetString(tcObj, objects.FieldKeyEvidenceGrade),
		Lineage:            lineage,
		RequirementRefs:    reqRefs,
		BacklogItemRefs:    bliRefs,
		GoalRefs:           goalRefs,
		Criteria:           criteriaList,
		RemainingOpenCount: remOpen,
		TotalCriteria:      len(criteriaList),
		CompletedCriteria:  completedCount,
	}
}

func (s *DashboardState) scanUnboundCriteriaLocked(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *storage.SecurityContext,
	readWithCache func(string) map[string]any,
	showAll bool,
) {
	critFilterMap := make(map[string]any)
	if !showAll {
		critFilterMap[objects.FieldKeyStatus] = map[string]any{"$ne": objects.ObjectStatusArchived}
	}
	critFields := []string{
		objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus,
		"category", "validation_method", objects.FieldKeyGoalRefs,
	}

	critListRes, err := sp.List(ctx, secCtx, nil, storage.ListFilter{
		Kind:    objects.KindCriteria,
		Filters: critFilterMap,
		Fields:  critFields,
	})
	if err != nil {
		logDashboardBestEffort("list unbound test criteria", err)
		return
	}

	for _, crObj := range critListRes.Objects {
		crID := objects.GetString(crObj, objects.FieldKeyID)
		if len(s.CriteriaIndex[crID]) > 0 {
			continue
		}
		cat := objects.GetString(crObj, "category")
		vMethod := objects.GetString(crObj, "validation_method")
		status := objects.GetString(crObj, objects.FieldKeyStatus)
		title := objects.GetString(crObj, objects.FieldKeyTitle)

		if !strings.EqualFold(cat, "test") && !strings.EqualFold(vMethod, "automated_test") {
			continue
		}
		if !showAll && isExemptTestCaseStatus(status) {
			continue
		}

		cGoalRefs := lifecycle.StringRefsFromAny(crObj[objects.FieldKeyGoalRefs])
		cLineage := resolveLineageChain(readWithCache, nil, nil, cGoalRefs)

		s.UnboundTestCriteria = append(s.UnboundTestCriteria, &UnboundCriterionModel{
			ID:               crID,
			Title:            title,
			Status:           status,
			Category:         cat,
			ValidationMethod: vMethod,
			Lineage:          cLineage,
		})
	}
}

func testCaseStatusPriority(st string) int {
	switch st {
	case objects.ObjectStatusActive:
		return 1
	case "metrics_captured", "draft", "originated":
		return 2
	case objects.ObjectStatusComplete:
		return 3
	case objects.ObjectStatusArchived:
		return 4
	default:
		return 5
	}
}

func (s *DashboardState) sortTestCaseOrderLocked(orderedIDs []string) {
	sort.Slice(orderedIDs, func(i, j int) bool {
		tcA := s.TestCases[orderedIDs[i]]
		tcB := s.TestCases[orderedIDs[j]]
		prioA := testCaseStatusPriority(tcA.Status)
		prioB := testCaseStatusPriority(tcB.Status)
		if prioA != prioB {
			return prioA < prioB
		}
		return tcA.ID < tcB.ID
	})
}

func (s *DashboardState) seedRecentEventsFromWAL(projectRoot string) {
	wal, err := lifecycle.GetOrCreateLifecycleWAL(projectRoot)
	if err != nil {
		return
	}
	if replayErr := wal.ReplayFrom(0, func(ev *lifecycle.LifecycleEvent) error {
		if ev == nil {
			return nil
		}
		if ev.EventType == lifecycle.EventTypeCriterionSatisfied ||
			(ev.EventType == lifecycle.EventTypeStatusTransition && (strings.EqualFold(ev.Kind, objects.KindCriteria) || strings.EqualFold(ev.Kind, objects.KindTestCase))) {
			s.handleLifecycleEventLocked(ev)
		}
		return nil
	}); replayErr != nil {
		logDashboardBestEffort("replay lifecycle WAL for dashboard", replayErr)
	}
}

// SubscribeWAL monitors the lifecycle WAL for criteria satisfaction and status transitions via accumulator Engine.
func (s *DashboardState) SubscribeWAL(ctx context.Context, projectRoot string, updateCh chan<- struct{}) {
	eng := s.EnsureEngine(projectRoot)
	if eng != nil {
		eng.SubscribeWAL(ctx, updateCh)
		return
	}

	lifecycle.PollLifecycleWAL(ctx, projectRoot, 200*time.Millisecond, s.HandleLifecycleEvent, func() {
		if updateCh != nil {
			select {
			case updateCh <- struct{}{}:
			default:
			}
		}
	})
}

// HandleLifecycleEvent updates internal state based on WAL events.
func (s *DashboardState) HandleLifecycleEvent(ev *lifecycle.LifecycleEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handleLifecycleEventLocked(ev)
}

func (s *DashboardState) handleLifecycleEventLocked(ev *lifecycle.LifecycleEvent) {

	ts := ev.Ts
	if ts.IsZero() {
		ts = time.Now()
	}

	switch ev.EventType {
	case lifecycle.EventTypeCriterionSatisfied:
		critID := ev.CriterionID
		scopeDesc := ""
		if len(ev.Scope) > 0 {
			var parts []string
			for k, v := range ev.Scope {
				parts = append(parts, fmt.Sprintf("%s=%s", k, v))
			}
			scopeDesc = strings.Join(parts, ", ")
		}

		// Update linked criteria
		s.updateCriteriaStatusAndRecalculateLocked(critID, objects.ObjectStatusComplete, ts)

		msg := fmt.Sprintf("CRITERION SATISFIED: %s", critID)
		if scopeDesc != "" {
			msg += fmt.Sprintf(" (%s)", scopeDesc)
		}
		s.appendRecentEvent(LifecycleEventSummary{
			Timestamp:   ts,
			EventType:   string(ev.EventType),
			CriterionID: critID,
			Scope:       ev.Scope,
			Message:     msg,
		})

	case lifecycle.EventTypeStatusTransition:
		if strings.EqualFold(ev.Kind, objects.KindCriteria) || strings.EqualFold(ev.Kind, "criterion") {
			critID := ev.ID
			s.updateCriteriaStatusAndRecalculateLocked(critID, ev.ToStatus, ts)
			s.appendRecentEvent(LifecycleEventSummary{
				Timestamp:   ts,
				EventType:   string(ev.EventType),
				Kind:        ev.Kind,
				CriterionID: critID,
				Message:     fmt.Sprintf("CRITERION %s: %s -> %s", critID, ev.FromStatus, ev.ToStatus),
			})
		} else if strings.EqualFold(ev.Kind, objects.KindTestCase) {
			if tc := s.getOrHydrateTestCaseLocked(ev.ID); tc != nil {
				tc.Status = ev.ToStatus
			}
			s.appendRecentEvent(LifecycleEventSummary{
				Timestamp: ts,
				EventType: string(ev.EventType),
				Kind:      ev.Kind,
				ObjectID:  ev.ID,
				Message:   fmt.Sprintf("TEST CASE %s: %s -> %s", ev.ID, ev.FromStatus, ev.ToStatus),
			})
		}
	case lifecycle.EventTypeReferenceLinked:
		s.handleReferenceLinkedLocked(ev, ts)
	}

	s.LastUpdated = time.Now()
}

func (s *DashboardState) updateCriteriaStatusAndRecalculateLocked(critID, status string, ts time.Time) {
	tcs, ok := s.CriteriaIndex[critID]
	if !ok {
		return
	}
	for _, tc := range tcs {
		for _, cr := range tc.Criteria {
			if cr.ID == critID {
				cr.Status = status
				if isCriterionComplete(status) {
					cr.LastSatisfied = ts
				}
			}
		}
		s.recalculateTestCaseGraduationLocked(tc, critID, ts)
	}
}

func (s *DashboardState) recalculateTestCaseGraduationLocked(tc *TestCaseModel, critID string, ts time.Time) {
	completed := 0
	for _, cr := range tc.Criteria {
		if isCriterionComplete(cr.Status) {
			completed++
		}
	}
	prevStatus := tc.Status
	tc.CompletedCriteria = completed
	tc.RemainingOpenCount = tc.TotalCriteria - completed
	if tc.RemainingOpenCount <= 0 && tc.TotalCriteria > 0 {
		tc.Status = objects.ObjectStatusComplete
		if prevStatus != objects.ObjectStatusComplete {
			s.appendRecentEvent(LifecycleEventSummary{
				Timestamp:   ts,
				EventType:   string(lifecycle.EventTypeStatusTransition),
				Kind:        objects.KindTestCase,
				ObjectID:    tc.ID,
				CriterionID: critID,
				Message:     fmt.Sprintf("TRACEABILITY CHAIN GRADUATED: %s (100%% criteria green) ➔ Moved to Regression Suite", tc.ID),
			})
		}
	}
}

func appendUniqueRef(slice *[]string, ref string) bool {
	for _, r := range *slice {
		if r == ref {
			return false
		}
	}
	*slice = append(*slice, ref)
	return true
}

func (s *DashboardState) getOrHydrateTestCaseLocked(tcID string) *TestCaseModel {
	if tcID == "" {
		return nil
	}
	tc, ok := s.TestCases[tcID]
	if !ok {
		tc = s.hydrateTestCaseFromStorageLocked(tcID)
		if tc == nil {
			return nil
		}
		s.TestCases[tcID] = tc
	} else if tc.Title == "" || tc.Lineage == nil {
		s.enrichTestCaseFromStorageLocked(tc)
	}
	s.ensureTestCaseInOrderLocked(tcID)
	return tc
}

func (s *DashboardState) handleReferenceLinkedLocked(ev *lifecycle.LifecycleEvent, ts time.Time) {
	if ev.Kind != objects.KindTestCase {
		return
	}
	tc := s.getOrHydrateTestCaseLocked(ev.ID)
	if tc == nil {
		return
	}

	switch ev.TargetKind {
	case objects.KindCriteria:
		critID := ev.TargetID
		found := false
		for _, cr := range tc.Criteria {
			if cr.ID == critID {
				found = true
				break
			}
		}
		if !found {
			tc.Criteria = append(tc.Criteria, &CriterionState{
				ID:     critID,
				Status: objects.ObjectStatusOriginated,
			})
			tc.TotalCriteria = len(tc.Criteria)
			tc.RemainingOpenCount = tc.TotalCriteria - tc.CompletedCriteria
		}
		s.CriteriaIndex[critID] = append(s.CriteriaIndex[critID], tc)
		s.appendRecentEvent(LifecycleEventSummary{
			Timestamp:   ts,
			EventType:   string(ev.EventType),
			Kind:        ev.Kind,
			ObjectID:    tc.ID,
			CriterionID: critID,
			Message:     fmt.Sprintf("LINKAGE SHOCKWAVE: Test Case %s ➔ Criterion %s", tc.ID, critID),
		})

	case objects.KindBacklogItem:
		if appendUniqueRef(&tc.BacklogItemRefs, ev.TargetID) {
			s.refreshLineageLocked(tc)
		}

	case objects.KindRequirement:
		if appendUniqueRef(&tc.RequirementRefs, ev.TargetID) {
			s.refreshLineageLocked(tc)
		}
	}
}

func (s *DashboardState) ensureTestCaseInOrderLocked(tcID string) {
	for _, id := range s.TestCaseOrder {
		if id == tcID {
			return
		}
	}
	s.TestCaseOrder = append(s.TestCaseOrder, tcID)
}

func (s *DashboardState) hydrateTestCaseFromStorageLocked(tcID string) *TestCaseModel {
	if s.projectRoot == "" || tcID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	sp := s.getOrInitStorageLocked(ctx)
	if sp == nil {
		return nil
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	tcObj, err := sp.Read(ctx, secCtx, tcID)
	if err != nil || tcObj == nil {
		return nil
	}
	return buildTestCaseModel(tcID, tcObj, makeStorageReader(ctx, sp, secCtx), objects.ObjectStatusActive, false)
}

func (s *DashboardState) enrichTestCaseFromStorageLocked(tc *TestCaseModel) {
	if tc == nil || s.projectRoot == "" {
		return
	}
	hydrated := s.hydrateTestCaseFromStorageLocked(tc.ID)
	if hydrated == nil {
		if tc.Lineage == nil {
			tc.Lineage = &LineageChain{}
		}
		return
	}
	if tc.Title == "" {
		tc.Title = hydrated.Title
	}
	if tc.Description == "" {
		tc.Description = hydrated.Description
	}
	if tc.PathOrID == "" {
		tc.PathOrID = hydrated.PathOrID
	}
	if tc.Scope == "" {
		tc.Scope = hydrated.Scope
	}
	if tc.Category == "" {
		tc.Category = hydrated.Category
	}
	if len(tc.RequirementRefs) == 0 {
		tc.RequirementRefs = hydrated.RequirementRefs
	}
	if len(tc.BacklogItemRefs) == 0 {
		tc.BacklogItemRefs = hydrated.BacklogItemRefs
	}
	if len(tc.GoalRefs) == 0 {
		tc.GoalRefs = hydrated.GoalRefs
	}
	if tc.Lineage == nil {
		if hydrated.Lineage != nil {
			tc.Lineage = hydrated.Lineage
		} else {
			tc.Lineage = &LineageChain{}
		}
	}
	if len(tc.Criteria) == 0 && len(hydrated.Criteria) > 0 {
		tc.Criteria = hydrated.Criteria
		tc.TotalCriteria = hydrated.TotalCriteria
		tc.CompletedCriteria = hydrated.CompletedCriteria
		tc.RemainingOpenCount = hydrated.RemainingOpenCount
	}
}

func (s *DashboardState) refreshLineageLocked(tc *TestCaseModel) {
	if tc == nil || s.projectRoot == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	sp := s.getOrInitStorageLocked(ctx)
	if sp == nil {
		return
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	tc.Lineage = resolveLineageChain(makeStorageReader(ctx, sp, secCtx), tc.RequirementRefs, tc.BacklogItemRefs, tc.GoalRefs)
}

func (s *DashboardState) appendRecentEvent(ev LifecycleEventSummary) {
	s.RecentEvents = append(s.RecentEvents, ev)
	if len(s.RecentEvents) > 10 {
		s.RecentEvents = s.RecentEvents[len(s.RecentEvents)-10:]
	}
}
