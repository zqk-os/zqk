package migration

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/appledouble"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	objectSpecEnum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/object_spec"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const bundledSpecIndexFlushTimeout = 30 * time.Second

// BundledObjectSpecMigrationStats summarizes EnsureBundledObjectSpecsMigrated (REQ-035 / CRIT-9035).
type BundledObjectSpecMigrationStats struct {
	Created int
	Updated int
	Skipped int
	Errors  int
}

type bundledSpecMigrator struct {
	store        storage.ObjectStorageProvider
	secCtx       *pkgctx.SecurityContext
	projectRoot  string
	logger       logging.Logger
	existingByID map[string]map[string]any
	orderedIDs   []string
	wantedByID   map[string]map[string]any
	stats        BundledObjectSpecMigrationStats
	firstErr     error
}

// EnsureBundledObjectSpecsMigrated loads YAML files under .zqk/specs/objects and
// creates or updates corresponding object_spec rows in the active storage backend (file or graph).
// Idempotent: skips when storage already matches bundled file content for ontology/title/file_path/schema_version/visibility.
// Failures increment stats.Errors; the first error is returned unless all failures are logged-only (none — return last error).
func EnsureBundledObjectSpecsMigrated(ctx context.Context, projectRoot string, logger logging.Logger) (BundledObjectSpecMigrationStats, error) {
	var stats BundledObjectSpecMigrationStats
	if projectRoot == "" {
		return stats, errfmt.Errorf(storage.ConstMiscProjectRootIsEmpty)
	}
	specsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir)
	if _, err := fileutil.Stat(specsDir); err != nil {
		if fileutil.IsNotExist(err) {
			return stats, nil
		}
		return stats, errfmt.Newf(storage.ConstMiscObjectSpecsDirectory).Wrap(err)
	}

	store, err := storage.GetGlobalStorageProviderCache().GetOrCreate(ctx, projectRoot)
	if err != nil {
		return stats, errfmt.Newf(storage.ConstMiscStorageFactory).Wrap(err)
	}
	if store == nil {
		return stats, errfmt.Errorf(storage.ConstMiscStorageProviderIsNil)
	}

	releaseSkipWait := storage.AcquireSkipIndexUpdateWait()
	defer releaseSkipWait()

	secCtx := pkgctx.NewSystemSecurityContext()
	migrateCtx := pkgctx.WithPromoteOnCreate(
		storage.WithDeferAuditEvents(
			storage.WithBulkCreateDeferFlushAll(
				storage.WithSyncCreateForKind(ctx, objects.KindObjectSpec),
			),
		),
	)
	existingByID := preloadExistingObjectSpecs(ctx, store, secCtx)
	m := &bundledSpecMigrator{
		store:        store,
		secCtx:       secCtx,
		projectRoot:  projectRoot,
		logger:       logger,
		existingByID: existingByID,
		wantedByID:   make(map[string]map[string]any, 128),
	}

	walkErr := filepath.WalkDir(specsDir, func(path string, d fileutil.DirEntry, walkErr error) error {
		return m.collectWalkEntry(path, d, walkErr)
	})
	for _, id := range m.orderedIDs {
		m.upsertBundledSpec(ctx, migrateCtx, m.wantedByID[id])
	}
	if m.stats.Created > 0 || m.stats.Updated > 0 {
		if flushErr := caspkg.GetListingIndexWriteQueueForProjectRoot(projectRoot).FlushKindContext(ctx, objects.KindObjectSpec, bundledSpecIndexFlushTimeout); flushErr != nil {
			return m.stats, errfmt.Newf("flush object_spec listing index after bundled spec migration").Wrap(flushErr)
		}
		if pendingErr := storage.FlushObjectIDCachePending(projectRoot); pendingErr != nil {
			logging.LogSwallowedError(pendingErr)
		}
		storage.FlushPendingAuditEvents(ctx, projectRoot, store, secCtx)
	}
	if walkErr != nil {
		return m.stats, walkErr
	}
	if m.firstErr != nil && m.stats.Created == 0 && m.stats.Updated == 0 && m.stats.Skipped == 0 {
		return m.stats, m.firstErr
	}
	if logger != nil && (m.stats.Created > 0 || m.stats.Updated > 0) {
		storage.StorageLog(logger).Info(storage.LogEventStorageBundledSpecFinishedInfo).
			Int("created", m.stats.Created).
			Int("updated", m.stats.Updated).
			Int("skipped", m.stats.Skipped).
			Int("errors", m.stats.Errors).
			Log()
	}
	return m.stats, nil
}

func shouldSkipBundledSpecEntry(path string, d fileutil.DirEntry) bool {
	if appledouble.SkipDirOrSidecar(d.IsDir(), path) {
		return true
	}
	name := d.Name()
	if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
		return true
	}
	return strings.HasPrefix(name, "_")
}

func (m *bundledSpecMigrator) recordFailure(logEvent string, isPath bool, key string, wrappedErr, cause error) {
	m.stats.Errors++
	if m.firstErr == nil {
		m.firstErr = wrappedErr
	}
	if m.logger == nil {
		return
	}
	entry := storage.StorageLog(m.logger).Warn(logEvent)
	if isPath {
		entry.Path(key).WithError(cause).Log()
		return
	}
	entry.ObjectID(key).WithError(cause).Log()
}

func (m *bundledSpecMigrator) collectWalkEntry(path string, d fileutil.DirEntry, walkErr error) error {
	if walkErr != nil {
		return walkErr
	}
	if shouldSkipBundledSpecEntry(path, d) {
		return nil
	}

	data, err := fileutil.ReadFile(path)
	if err != nil {
		m.recordFailure(storage.LogEventStorageBundledSpecReadFailed, true, path, errfmt.Errorf("read %s: %w", path, err), err)
		return nil
	}

	want, err := buildObjectSpecObjectFromBundledFile(m.projectRoot, path, data)
	if err != nil {
		m.recordFailure(storage.LogEventStorageBundledSpecBuildFailed, true, path, errfmt.Errorf("%s: %w", path, err), err)
		return nil
	}
	if want == nil {
		return nil
	}

	// Deduplicate by deterministic spec ID in lexical walk order (later entry wins,
	// matching the final state of sequential Create+Update without redundant CAS churn).
	id := objects.GetString(want, objects.FieldKeyID)
	if _, seen := m.wantedByID[id]; !seen {
		m.orderedIDs = append(m.orderedIDs, id)
	}
	m.wantedByID[id] = want
	return nil
}

func preloadExistingObjectSpecs(ctx context.Context, store storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) map[string]map[string]any {
	qr, err := store.List(ctx, secCtx, pkgctx.GetStorageContext(), storage.ListFilter{Kind: objects.KindObjectSpec})
	if err != nil || qr == nil {
		return nil
	}
	existing := make(map[string]map[string]any, len(qr.Objects))
	for _, obj := range qr.Objects {
		if id := objects.GetString(obj, objects.FieldKeyID); id != "" {
			existing[id] = obj
		}
	}
	return existing
}

func (m *bundledSpecMigrator) upsertBundledSpec(ctx, migrateCtx context.Context, want map[string]any) {
	id := objects.GetString(want, objects.FieldKeyID)
	if m.existingByID != nil {
		existing, ok := m.existingByID[id]
		if !ok {
			m.createBundledSpec(migrateCtx, id, want)
			return
		}
		if bundledObjectSpecMatches(existing, want) {
			m.stats.Skipped++
			return
		}
		m.updateBundledSpec(migrateCtx, id, existing, want)
		return
	}
	existing, rerr := m.store.Read(ctx, m.secCtx, id)
	if rerr != nil {
		if !errors.Is(rerr, storage.ErrObjectNotFound) && !isNotFoundErr(rerr) {
			m.recordFailure(storage.LogEventStorageBundledSpecReadStorageFailed, false, id, errfmt.Errorf("read %s: %w", id, rerr), rerr)
			return
		}
		m.createBundledSpec(migrateCtx, id, want)
		return
	}
	if bundledObjectSpecMatches(existing, want) {
		m.stats.Skipped++
		return
	}
	m.updateBundledSpec(migrateCtx, id, existing, want)
}

func (m *bundledSpecMigrator) createBundledSpec(migrateCtx context.Context, id string, want map[string]any) {
	// Create mutates want's status to preliminary origin unless WithPromoteOnCreate is set.
	leaveStatus := objects.GetString(want, objects.FieldKeyStatus)
	if cerr := m.store.Create(migrateCtx, m.secCtx, want); cerr != nil {
		m.recordFailure(storage.LogEventStorageBundledSpecCreateFailed, false, id, errfmt.Errorf("create %s: %w", id, cerr), cerr)
		return
	}
	createdStatus := objects.GetString(want, objects.FieldKeyStatus)
	if leaveStatus != "" && createdStatus != leaveStatus {
		// Create landed on preliminary origin; walk legal base_object hops
		// to the seeded leave status.
		if uerr := promoteBundledObjectSpecLeaveStatus(migrateCtx, m.store, m.secCtx, id, leaveStatus); uerr != nil {
			m.recordFailure(storage.LogEventStorageBundledSpecUpdateFailed, false, id, errfmt.Errorf("promote %s → %s: %w", id, leaveStatus, uerr), uerr)
			return
		}
		want[objects.FieldKeyStatus] = leaveStatus
	}
	if m.existingByID != nil {
		m.existingByID[id] = want
	}
	m.stats.Created++
}

func (m *bundledSpecMigrator) updateBundledSpec(migrateCtx context.Context, id string, existing, want map[string]any) {
	updates := map[string]any{
		objects.FieldKeyTitle:         want[objects.FieldKeyTitle],
		objects.FieldKeyOntology:      want[objects.FieldKeyOntology],
		objects.FieldKeyFilePath:      want[objects.FieldKeyFilePath],
		objects.FieldKeySchemaVersion: want[objects.FieldKeySchemaVersion],
		objects.FieldKeySourceType:    want[objects.FieldKeySourceType],
	}
	if objects.GetString(existing, objects.FieldKeyStatus) != objects.GetString(want, objects.FieldKeyStatus) {
		updates[objects.FieldKeyStatus] = want[objects.FieldKeyStatus]
	}
	if uerr := m.store.Update(migrateCtx, m.secCtx, id, updates); uerr != nil {
		m.recordFailure(storage.LogEventStorageBundledSpecUpdateFailed, false, id, errfmt.Errorf("update %s: %w", id, uerr), uerr)
		return
	}
	m.stats.Updated++
}

// promoteBundledObjectSpecLeaveStatus walks proposed → approved → in_progress → implemented
// (base_object; object_spec has no kind lifecycle). One-hop Update is required.
func promoteBundledObjectSpecLeaveStatus(ctx context.Context, store storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, id, leave string) error {
	if leave == "" {
		return nil
	}
	hops := []string{
		objects.ObjectStatusApproved,
		objects.ObjectStatusInProgress,
		objects.ObjectStatusImplemented,
	}
	current, err := store.Read(ctx, secCtx, id)
	curStatus := ""
	if err == nil {
		curStatus = objects.GetString(current, objects.FieldKeyStatus)
		if curStatus == leave {
			return nil
		}
	}
	started := curStatus == "" || curStatus == objects.ObjectStatusProposed
	for _, hop := range hops {
		if !started {
			if hop == curStatus {
				started = true
			}
			continue
		}
		if err := store.Update(ctx, secCtx, id, map[string]any{objects.FieldKeyStatus: hop}); err != nil {
			return err
		}
		if hop == leave {
			return nil
		}
	}
	return nil
}

func isNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "not found") || strings.Contains(s, "ID not found")
}

var baseObjectIDRegex = regexp.MustCompile(`^[A-Z]+-\d{3,}$`)

// ObjectSpecIDForStem computes a deterministic, spec-compliant ID (^[A-Z]+-\d{3,}$) for a bundled spec file stem.
func ObjectSpecIDForStem(stem string) string {
	h := fnv.New32a()
	if _, err := h.Write([]byte(stem)); err != nil {
		return fmt.Sprintf("OBJ-%06d", 100000)
	}
	num := (h.Sum32() % 900000) + 100000
	return fmt.Sprintf("OBJ-%06d", num)
}

// ValidateObjectSpecInstance verifies that an object_spec meets base_object and object_spec schema rules.
func ValidateObjectSpecInstance(obj map[string]any) error {
	id, _ := obj[objects.FieldKeyID].(string)
	if !baseObjectIDRegex.MatchString(id) {
		return errfmt.Errorf("object_spec ID %q does not match ^[A-Z]+-\\d{3,}$", id)
	}
	desc, _ := obj[objects.FieldKeyDescription].(string)
	if len(strings.TrimSpace(desc)) < 10 {
		return errfmt.Errorf("object_spec description %q violates min_length 10", desc)
	}
	filePath, _ := obj[objects.FieldKeyFilePath].(string)
	if filePath == "" {
		return errfmt.Errorf("object_spec file_path is required")
	}
	ontology, _ := obj[objects.FieldKeyOntology].(string)
	if ontology == "" {
		return errfmt.Errorf("object_spec ontology is required")
	}
	sourceType, _ := obj[objects.FieldKeySourceType].(string)
	if sourceType != "internal" && sourceType != "external" && sourceType != "imported" {
		return errfmt.Errorf("object_spec source_type %q violates base_object enum", sourceType)
	}
	return nil
}

func buildObjectSpecObjectFromBundledFile(projectRoot, absPath string, data []byte) (map[string]any, error) {
	var specDef map[string]any
	if err := yaml.Unmarshal(data, &specDef); err != nil {
		return nil, err
	}
	ontology, _ := specDef[objects.FieldKeyOntology].(string)
	if ontology == "" {
		return nil, nil
	}

	stem := strings.TrimSuffix(filepath.Base(absPath), filepath.Ext(absPath))
	id := ObjectSpecIDForStem(stem)

	sv := objects.DefaultSchemaVersion
	if v := objects.GetString(specDef, objects.FieldKeySchemaVersion); v != "" {
		sv = objects.ValidSchemaVersion(v)
	}

	absPath = filepath.Clean(absPath)
	relPath := absPath
	if projectRoot != "" {
		if r, err := filepath.Rel(projectRoot, absPath); err == nil && !strings.HasPrefix(r, "..") {
			relPath = r
		}
	}
	if filepath.IsAbs(relPath) {
		if idx := strings.Index(absPath, paths.ProcessInternalObjectSpecsDir); idx >= 0 {
			relPath = absPath[idx:]
		}
	}

	title := titleFromBundledSpec(specDef, ontology)
	if len(title) < 5 {
		title = fmt.Sprintf(storage.ConstMiscSSpecification, ontology)
	}

	desc := objects.GetString(specDef, objects.FieldKeyDescription)
	if desc == "" {
		desc = fmt.Sprintf("Object specification definition for %s.", ontology)
	} else if len(strings.TrimSpace(desc)) < 10 {
		desc = desc + " specification"
	}

	b := instance_builders.NewForKind(objects.KindObjectSpec, sv)
	b.SetID(id)
	b.SetStatus(string(objectSpecEnum.StatusImplemented))
	b.SetField(objects.FieldKeyTitle, title)
	b.SetField(objects.FieldKeyDescription, desc)
	b.SetField(objects.FieldKeyOntology, ontology)
	b.SetField(objects.FieldKeyFilePath, relPath)
	b.SetField(objects.FieldKeySourceType, string(objectSpecEnum.SourceTypeInternal))
	b.SetField(objects.FieldKeyNamespaceID, "zqk:kernel")
	b.SetField(objects.FieldKeyOriginProject, "zqk")
	b.SetField(objects.FieldKeyOriginSystem, "zqk")
	if v := objects.GetString(specDef, objects.FieldKeyVisibility); v != "" {
		b.SetField(objects.FieldKeyVisibility, v)
	}

	obj, err := b.Build()
	if err != nil {
		return nil, err
	}

	if err := ValidateObjectSpecInstance(obj); err != nil {
		return nil, err
	}

	return obj, nil
}

func titleFromBundledSpec(specDef map[string]any, ontology string) string {
	title := fmt.Sprintf(storage.ConstMiscSSpecification1, ontology)
	if desc := objects.GetString(specDef, objects.FieldKeyDescription); desc != "" {
		first := strings.TrimSpace(strings.Split(desc, "\n")[0])
		if first != "" {
			if runes := []rune(first); len(runes) > 80 {
				title = string(runes[:77]) + "..."
			} else {
				title = first
			}
		}
	}
	return title
}

func bundledObjectSpecMatches(existing, want map[string]any) bool {
	keys := []string{"ontology", "title", "file_path", storage.ConstMiscSchemaVersion, "status", "source_type"}
	for _, k := range keys {
		if fmt.Sprint(existing[k]) != fmt.Sprint(want[k]) {
			return false
		}
	}
	ev, eOk := existing[objects.FieldKeyVisibility].(string)
	wv, wOk := want[objects.FieldKeyVisibility].(string)
	if eOk != wOk || ev != wv {
		return false
	}
	return true
}
