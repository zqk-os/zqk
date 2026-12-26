package docman

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

const (
	emptyValue              = ""
	markdownFileExtension   = ".md"
	pathListSeparator       = ","
	docmanIndexFlushTimeout = 30 * time.Second
)

// Registry manages doc_entry object creation and registration
type Registry struct {
	storageProvider storage.ObjectStorageProvider
	projectRoot     string
	lastCreateError error
}

// NewRegistry creates a new doc_entry registry
func NewRegistry(storageProvider storage.ObjectStorageProvider, projectRoot string) *Registry {
	return &Registry{
		storageProvider: storageProvider,
		projectRoot:     projectRoot,
	}
}

// GetExistingEntries returns a map of existing doc_entry paths to their IDs
func (r *Registry) GetExistingEntries(ctx context.Context, profile string) (existing map[string]string, maxID int, err error) {
	existing = make(map[string]string)
	maxID = 0

	// Create security context
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	// List all existing doc_entry objects
	filter := storage.ListFilter{
		Kind: objects.KindDocEntry,
	}
	results, err := r.storageProvider.List(ctx, secCtx, storageCtx, filter)
	if err != nil {
		return existing, maxID, errfmt.Newf("failed to list existing doc_entries").Wrap(err)
	}

	for _, result := range results.Objects {
		if path, ok := result[objects.FieldKeyPath].(string); ok {
			if id, ok := result[objects.FieldKeyID].(string); ok {
				key := paths.NormalizeDocEntryPathForKey(path)
				existing[key] = id
				// Extract max ID
				if strings.HasPrefix(id, "DOC-") {
					var idNum int
					if n, scanErr := fmt.Sscanf(id, "DOC-%d", &idNum); scanErr == nil && n == 1 && idNum > maxID {
						maxID = idNum
					}
				}
			}
		}
	}

	return existing, maxID, nil
}

// CreateDocEntry creates a doc_entry object for a markdown file
func (r *Registry) CreateDocEntry(ctx context.Context, profile string, file *MarkdownFile, metadata *DocumentMetadata, docID string) error {
	logger := logging.GetLoggerFromProfile(profile)

	// Build doc_entry object (path uses path-cache alias for programmatic resolution; see PATH_CACHE_MIGRATION_SCAN.md)
	entry := map[string]any{
		objects.FieldKeyID:                docID,
		objects.FieldKeyKind:              objects.KindDocEntry,
		objects.FieldKeySchemaVersion:     objects.DefaultSchemaVersion,
		objects.FieldKeyTitle:             metadata.Title,
		objects.FieldKeyStatus:            metadata.Status,
		objects.FieldKeyPath:              paths.PathRefFromRelPath(file.RelPath),
		objects.FieldKeySummary:           metadata.Summary,
		objects.FieldKeyGroup:             metadata.Group,
		objects.FieldKeyContentSearchable: true,
		// Initialize optional reference fields with empty lists (per spec defaults)
		objects.FieldKeyGoalRefs:        []string{},
		objects.FieldKeyWorkstreamRefs:  []string{},
		objects.FieldKeyMilestoneRefs:   []string{},
		objects.FieldKeyRequirementRefs: []string{},
	}

	// Cryptographic sealing: compute SHA-256 and content size
	targetPath := file.Path
	if targetPath == "" {
		targetPath = filepath.Join(r.projectRoot, file.RelPath)
	}
	if hash, size, err := storage.ComputeFileIntegrity(targetPath); err == nil {
		entry["content_hash"] = hash
		entry["content_size"] = size
	}

	if metadata.Category != emptyValue {
		entry[objects.FieldKeyCategory] = metadata.Category
	}

	// Create security context
	secCtx := pkgctx.NewSystemSecurityContext()

	// Create the object using storage provider (draft-first: create parks at lifecycle origin).
	err := r.storageProvider.Create(ctx, secCtx, entry)
	if err != nil {
		// Check if it's a duplicate error
		if strings.Contains(err.Error(), "already exists") {
			logging.Fluent(logger).Debug("Doc entry already exists, skipping").
				ObjectID(docID).
				Path(file.RelPath).
				Log()
			return nil // Not an error, just skip
		}
		return errfmt.Errorf("failed to create doc_entry %s: %w", docID, err)
	}

	// Promote off draft plane so List/registry discovery see the entry (origin is preliminary).
	// Prefer review (shovel_ready) over terminal active when metadata asked for active.
	// TRACK: draft-plane create / promote membrane.
	leaveStatus := objects.GetString(entry, objects.FieldKeyStatus)
	if leaveStatus == "" || leaveStatus == objects.ObjectStatusDraft || leaveStatus == "conceptual" {
		leaveStatus = "review"
		if err := r.storageProvider.Update(ctx, secCtx, docID, map[string]any{objects.FieldKeyStatus: leaveStatus}); err != nil {
			return errfmt.Errorf("failed to promote doc_entry %s off draft plane: %w", docID, err)
		}
		entry[objects.FieldKeyStatus] = leaveStatus
	}

	logging.Fluent(logger).Info("Created doc_entry").
		ObjectID(docID).
		Path(file.RelPath).
		String("title", metadata.Title).
		Log()

	// Incremental update: add this path to the path alias cache so prefix:file.RelPath resolves immediately
	paths.AddPathAlias(r.projectRoot, file.RelPath, file.RelPath)
	process.TouchMeaningfulActivity()

	return nil
}

// RegisterAll discovers and registers all documentation files
func (r *Registry) RegisterAll(ctx context.Context, profile string, dryRun bool) (registered, skipped int, err error) {
	return r.RegisterSubtrees(ctx, profile, nil, dryRun)
}

// RegisterSubtrees discovers and registers documentation files in the specified subtrees.
// If subtrees is empty or nil, it discovers all markdown files under docs/.
func (r *Registry) RegisterSubtrees(ctx context.Context, profile string, subtrees []string, dryRun bool) (registered, skipped int, err error) {
	logger := logging.GetLoggerFromProfile(profile)

	// Discover markdown files
	var discoverer *Discoverer
	if len(subtrees) > 0 {
		discoverer = NewDiscovererWithSubtrees(r.projectRoot, subtrees)
	} else {
		discoverer = NewDiscoverer(r.projectRoot)
	}

	files, err := discoverer.Discover()
	if err != nil {
		return 0, 0, errfmt.Newf("failed to discover markdown files").Wrap(err)
	}

	logging.Fluent(logger).Info("Discovered markdown files").
		Int("count", len(files)).
		Log()

	return r.registerFiles(ctx, profile, files, dryRun)
}

// RegisterPaths validates and registers specific markdown file path(s) without scanning the docs tree.
// Entries in rawPaths may be repeatable and/or comma-separated, relative to projectRoot or absolute paths inside projectRoot.
// Fails closed if any path escapes projectRoot, does not exist on disk, is a directory, or is not a .md file.
func (r *Registry) RegisterPaths(ctx context.Context, profile string, rawPaths []string, dryRun bool) (created int, skipped int, err error) {
	files, err := r.resolveMarkdownPaths(rawPaths)
	if err != nil {
		return 0, 0, err
	}

	logger := logging.GetLoggerFromProfile(profile)
	logging.Fluent(logger).Info("Resolved targeted markdown files").
		Int("count", len(files)).
		Log()

	return r.registerFiles(ctx, profile, files, dryRun)
}

// resolveMarkdownPaths splits, trims, normalizes, and validates raw path arguments into MarkdownFile targets.
func (r *Registry) resolveMarkdownPaths(rawPaths []string) ([]*MarkdownFile, error) {
	if strings.TrimSpace(r.projectRoot) == emptyValue {
		return nil, errfmt.Errorf("project root cannot be empty")
	}
	absRoot, err := filepath.Abs(r.projectRoot)
	if err != nil {
		return nil, errfmt.Newf("failed to resolve project root %q", r.projectRoot).Wrap(err)
	}
	absRoot = filepath.Clean(absRoot)

	candidates := make([]string, 0, len(rawPaths))
	for _, entry := range rawPaths {
		for _, part := range strings.Split(entry, pathListSeparator) {
			trimmed := strings.TrimSpace(part)
			if trimmed == emptyValue {
				continue
			}
			candidates = append(candidates, trimmed)
		}
	}
	if len(candidates) == 0 {
		return nil, errfmt.Errorf("no documentation paths specified")
	}

	files := make([]*MarkdownFile, 0, len(candidates))
	for _, raw := range candidates {
		file, err := resolveSingleMarkdownPath(absRoot, raw)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}

	return files, nil
}

// resolveSingleMarkdownPath normalizes and validates a single markdown file path within absRoot.
func resolveSingleMarkdownPath(absRoot, raw string) (*MarkdownFile, error) {
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, errfmt.Newf("failed to resolve project root %q", absRoot).Wrap(err)
	}
	realRoot = filepath.Clean(realRoot)

	var absPath string
	var normRel string

	if filepath.IsAbs(raw) {
		absPath = filepath.Clean(raw)
		if !fileutil.IsPathWithinDir(absPath, absRoot) && !fileutil.IsPathWithinDir(absPath, realRoot) {
			return nil, errfmt.Errorf("documentation path %q escapes project root", raw)
		}
		baseRoot := absRoot
		if !fileutil.IsPathWithinDir(absPath, absRoot) {
			baseRoot = realRoot
		}
		rel, err := filepath.Rel(baseRoot, absPath)
		if err != nil {
			return nil, errfmt.Newf("failed to compute relative path for %q", raw).Wrap(err)
		}
		normRel = paths.NormalizeDocEntryPathForKey(rel)
	} else {
		normRel = paths.NormalizeDocEntryPathForKey(raw)
		absPath = filepath.Join(absRoot, filepath.FromSlash(normRel))
		if !fileutil.IsPathWithinDir(absPath, absRoot) {
			return nil, errfmt.Errorf("documentation path %q escapes project root", raw)
		}
	}

	// Resolve symlinks (both leaf symlinks and symlinked parent directories) before
	// enforcing root containment and file type checks (fixes #1966).
	resolvedPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return nil, errfmt.Newf("documentation path %q not found", raw).Wrap(err)
	}
	resolvedPath = filepath.Clean(resolvedPath)
	if !fileutil.IsPathWithinDir(resolvedPath, realRoot) {
		return nil, errfmt.Errorf("documentation path %q escapes project root via symlink", raw)
	}

	info, err := fileutil.Stat(resolvedPath)
	if err != nil {
		return nil, errfmt.Newf("documentation path %q not found", raw).Wrap(err)
	}
	if info.IsDir() {
		return nil, errfmt.Errorf("documentation path %q is a directory, expected a markdown file", raw)
	}
	if !info.Mode().IsRegular() {
		return nil, errfmt.Errorf("documentation path %q is not a regular file", raw)
	}
	if !strings.HasSuffix(strings.ToLower(normRel), markdownFileExtension) ||
		!strings.HasSuffix(strings.ToLower(resolvedPath), markdownFileExtension) {
		return nil, errfmt.Errorf("documentation path %q is not a markdown (%s) file", raw, markdownFileExtension)
	}

	return &MarkdownFile{
		Path:    resolvedPath,
		RelPath: normRel,
	}, nil
}

// registerFiles parses metadata and creates doc_entry objects for the given markdown files.
func (r *Registry) registerFiles(ctx context.Context, profile string, files []*MarkdownFile, dryRun bool) (registered, skipped int, err error) {
	logger := logging.GetLoggerFromProfile(profile)

	// Get existing entries
	existing, maxID, err := r.GetExistingEntries(ctx, profile)
	if err != nil {
		return 0, 0, errfmt.Newf("failed to get existing entries").Wrap(err)
	}

	logging.Fluent(logger).Info("Found existing doc_entries").
		Int("count", len(existing)).
		Int("max_id", maxID).
		Log()

	// Parse and register
	parser := NewParser()
	created := 0
	skipped = 0
	nextID := maxID + 1

	for _, file := range files {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return created, skipped, ctxErr
		}
		process.TouchMeaningfulActivity()

		// Skip if already exists
		key := paths.NormalizeDocEntryPathForKey(file.RelPath)
		if _, exists := existing[key]; exists {
			skipped++
			continue
		}
		if _, exists := existing[file.RelPath]; exists {
			skipped++
			continue
		}

		// Parse metadata
		metadata, err := parser.Parse(file.Path)
		if err != nil {
			logging.Fluent(logger).Warn("Failed to parse markdown file").
				Path(file.RelPath).
				WithError(err).
				Log()
			continue
		}

		// Generate ID
		docID := fmt.Sprintf("DOC-%03d", nextID)
		nextID++

		if dryRun {
			logging.Fluent(logger).Info("Would create doc_entry").
				ObjectID(docID).
				Path(file.RelPath).
				String("title", metadata.Title).
				Log()
			created++
			existing[key] = docID
			continue
		}

		// Create doc_entry
		err = r.CreateDocEntry(ctx, profile, file, metadata, docID)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return created, skipped, ctxErr
			}
			r.lastCreateError = err
			logging.Fluent(logger).Warn("Failed to create doc_entry").
				ObjectID(docID).
				Path(file.RelPath).
				WithError(err).
				Log()
			continue
		}

		created++
		existing[key] = docID
		process.TouchMeaningfulActivity()
	}

	registered = created
	return registered, skipped, nil
}

// StorageFactoryProvider constructs a StorageFactory for a project root.
type StorageFactoryProvider func(ctx context.Context, projectRoot string) (*storage.StorageFactory, error)

var defaultStorageFactoryProvider StorageFactoryProvider = storage.NewStorageFactory

// RegisterShippedDocs registers shipped documentation (architecture, best-practices, onboarding)
// during system init into the kernel doc_entry graph, skipping archive trees.
// Fails closed if any shipped markdown file in those trees fails to register or lacks a doc_entry.
func RegisterShippedDocs(ctx context.Context, projectRoot string, logger logging.Logger) (registered, skipped int, err error) {
	if projectRoot == emptyValue {
		return 0, 0, errfmt.Errorf("project root cannot be empty")
	}

	factory, err := defaultStorageFactoryProvider(ctx, projectRoot)
	if err != nil {
		return 0, 0, errfmt.Errorf("failed to initialize storage factory for docman: %w", err)
	}
	storageProvider := factory.GetStorageForKind(objects.KindDocEntry)
	registry := NewRegistry(storageProvider, projectRoot)

	releaseSkipWait := storage.AcquireSkipIndexUpdateWait()
	defer releaseSkipWait()

	profile := string(pkgctx.ProfileHuman)
	bulkCtx := storage.WithDeferAuditEvents(storage.WithBulkCreateDeferFlushAll(ctx))
	reg, skip, err := registry.RegisterSubtrees(bulkCtx, profile, ShippedInitDocSubtrees, false)
	if reg > 0 {
		if flushErr := caspkg.GetListingIndexWriteQueueForProjectRoot(projectRoot).FlushKindContext(ctx, objects.KindDocEntry, docmanIndexFlushTimeout); flushErr != nil {
			return reg, skip, errfmt.Errorf("failed to flush doc_entry listing index after shipped documentation registration: %w", flushErr)
		}
		if pendingErr := storage.FlushObjectIDCachePending(projectRoot); pendingErr != nil {
			logging.LogSwallowedError(pendingErr)
		}
		storage.FlushPendingAuditEvents(ctx, projectRoot, storageProvider, pkgctx.NewSystemSecurityContext())
	}
	if err != nil {
		return reg, skip, errfmt.Errorf("failed to register shipped documentation: %w", err)
	}

	// Fail-closed verification: ensure every discovered markdown file in ShippedInitDocSubtrees has a doc_entry
	discoverer := NewDiscovererWithSubtrees(projectRoot, ShippedInitDocSubtrees)
	files, err := discoverer.Discover()
	if err != nil {
		return reg, skip, errfmt.Errorf("failed to scan shipped docs during post-init verification: %w", err)
	}
	if len(files) > 0 {
		existing, _, err := registry.GetExistingEntries(ctx, profile)
		if err != nil {
			return reg, skip, errfmt.Errorf("failed to list doc_entries during post-init verification: %w", err)
		}
		for _, f := range files {
			key := paths.NormalizeDocEntryPathForKey(f.RelPath)
			if _, ok := existing[key]; !ok {
				if _, ok2 := existing[paths.PathRefFromRelPath(f.RelPath)]; !ok2 && existing[f.RelPath] == "" {
					errMsg := fmt.Sprintf("fail-closed: shipped doc %q has no registered doc_entry in kernel graph", f.RelPath)
					if registry.lastCreateError != nil {
						errMsg = fmt.Sprintf("%s (last creation error: %v)", errMsg, registry.lastCreateError)
					}
					return reg, skip, errfmt.Errorf("%s", errMsg)
				}
			}
		}
	}

	return reg, skip, nil
}

// Helper function to validate YAML structure (for testing)
//
//nolint:unused // Test helper - reserved for future use
func validateDocEntryYAML(data []byte) error {
	var entry map[string]any
	return yaml.Unmarshal(data, &entry)
}
