package traversal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	persistedQueryIndexVersion = 1
	persistedQueryIndexPrefix  = "query-graph-index-"
	persistedQueryIndexSuffix  = ".gob"
)

func init() {
	storage.RegisterGobIndexTypes()
	gob.Register([]int{})
	gob.Register(map[any]any{})
	gob.Register(time.Time{})
	gob.Register(int(0))
	gob.Register(int64(0))
	gob.Register(uint64(0))
	gob.Register(float64(0))
}

// QueryIndexSource lists objects for the persisted query index. Implementations
// must apply the same permission and visibility rules as the query's storage.
type QueryIndexSource interface {
	List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
}

// PersistedQueryIndexRequest describes one load of the query graph index.
type PersistedQueryIndexRequest struct {
	ProjectRoot string
	Source      QueryIndexSource
	Context     context.Context
	Security    *pkgctx.SecurityContext
	Storage     *pkgctx.StorageContext
	// AllKinds are the kinds a full index contains.
	AllKinds []string
	// Kinds limits the returned index. Empty returns every kind in AllKinds.
	Kinds []string
}

type persistedQueryIndexFile struct {
	Version     int
	ProjectRoot string
	Scope       string
	Fingerprint string
	Global      string
	KindPrints  map[string]string
	Kinds       []string
	Snapshot    GraphIndexSnapshot
}

// LoadPersistedQueryIndex returns the graph index for the request. It reuses the
// index saved on disk when that index matches storage, applies recorded object
// changes when storage changed through recorded mutations, and rebuilds from
// storage when the saved index is missing, stale, or invalid.
func LoadPersistedQueryIndex(req PersistedQueryIndexRequest) *GraphIndex {
	if req.Source == nil || req.ProjectRoot == "" || len(req.AllKinds) == 0 {
		return buildQueryIndex(req, req.AllKinds)
	}
	if req.Context == nil {
		req.Context = context.Background()
	}
	if req.Security != nil && len(req.Security.ActiveVocabularySchemes) > 0 {
		return buildQueryIndex(req, kindsForBuild(req))
	}
	if !kindSubset(req.Kinds, req.AllKinds) {
		return buildQueryIndex(req, req.Kinds)
	}

	scope := queryIndexScope(req)
	scope = scope + "-" + kindSetKey(req.AllKinds)
	path := persistedQueryIndexPath(req.ProjectRoot, scope)
	state, fpErr := queryStorageFingerprint(req.ProjectRoot, req.AllKinds)
	if fpErr != nil {
		return buildQueryIndex(req, kindsForBuild(req))
	}
	fingerprint := state.combined()

	saved, ok := readPersistedQueryIndex(path, req.ProjectRoot, scope, req.AllKinds)
	if ok {
		idx := RestoreGraphIndex(saved.Snapshot)
		if saved.Fingerprint == fingerprint {
			return selectQueryIndexKinds(idx, req)
		}
		previous := queryStorageState{Global: saved.Global, Kinds: saved.KindPrints}
		if changed, assignable := state.changedKinds(previous); assignable && refreshChangedKinds(req, idx, saved.Kinds, changed) {
			// Record the state observed before reloading. A change made while
			// reloading then differs from the saved state and is applied by the
			// next load.
			savePersistedQueryIndex(path, req, scope, state, saved.Kinds, idx)
			return selectQueryIndexKinds(idx, req)
		}
	}

	full, complete := buildQueryIndexChecked(req, req.AllKinds)
	if complete {
		// Record the state observed before building, for the same reason.
		savePersistedQueryIndex(path, req, scope, state, req.AllKinds, full)
	}
	return selectQueryIndexKinds(full, req)
}

// refreshChangedKinds reloads the kinds whose stored files changed and replaces
// their nodes in the saved index.
func refreshChangedKinds(req PersistedQueryIndexRequest, idx *GraphIndex, savedKinds, changed []string) bool {
	included := make(map[string]struct{}, len(savedKinds))
	for _, kind := range savedKinds {
		included[kind] = struct{}{}
	}
	for _, kind := range changed {
		if _, ok := included[kind]; !ok {
			continue
		}
		res, err := req.Source.List(req.Context, req.Security, req.Storage, storage.ListFilter{Kind: kind})
		if err != nil {
			if strings.Contains(err.Error(), "unknown object kind") || errors.Is(err, storage.ErrPermissionDenied) {
				idx.DropKind(kind)
				continue
			}
			return false
		}
		idx.DropKind(kind)
		if res == nil {
			continue
		}
		for _, obj := range res.Objects {
			AddQueryObject(idx, kind, obj)
		}
	}
	return true
}

func kindsForBuild(req PersistedQueryIndexRequest) []string {
	if len(req.Kinds) > 0 {
		return req.Kinds
	}
	return req.AllKinds
}

func selectQueryIndexKinds(idx *GraphIndex, req PersistedQueryIndexRequest) *GraphIndex {
	if len(req.Kinds) == 0 {
		return idx
	}
	return idx.CopyKinds(req.Kinds)
}

func buildQueryIndex(req PersistedQueryIndexRequest, kinds []string) *GraphIndex {
	idx, _ := buildQueryIndexChecked(req, kinds)
	return idx
}

func buildQueryIndexChecked(req PersistedQueryIndexRequest, kinds []string) (*GraphIndex, bool) {
	idx := NewGraphIndex()
	if req.Source == nil {
		return idx, false
	}
	ctx := req.Context
	if ctx == nil {
		ctx = context.Background()
	}
	complete := true
	for _, kind := range kinds {
		res, err := req.Source.List(ctx, req.Security, req.Storage, storage.ListFilter{Kind: kind})
		if err != nil || res == nil {
			// The previous index build skipped kinds that storage cannot list, such
			// as registry kinds without object storage. Those omissions are stable.
			if err != nil && (strings.Contains(err.Error(), "unknown object kind") || errors.Is(err, storage.ErrPermissionDenied)) {
				continue
			}
			complete = false
			continue
		}
		for _, obj := range res.Objects {
			AddQueryObject(idx, kind, obj)
		}
	}
	return idx, complete
}

// AddQueryObject adds an object and the relationship edges derived from its
// reference fields to the graph index.
func AddQueryObject(idx *GraphIndex, kind string, obj map[string]any) {
	if idx == nil || obj == nil {
		return
	}
	id, _ := obj[objects.FieldKeyID].(string)
	if id == "" {
		return
	}
	idx.AddNode(id, kind, obj)
	AddQueryObjectEdges(idx, id, obj)
}

// AddQueryObjectEdges adds the relationship edges derived from an object's
// depends_on, *_refs, and *_ref fields.
func AddQueryObjectEdges(idx *GraphIndex, id string, obj map[string]any) {
	if idx == nil {
		return
	}
	for fieldName, fieldVal := range obj {
		switch {
		case fieldName == "depends_on":
			addQueryIndexEdges(idx, id, "depends_on", fieldVal)
		case strings.HasSuffix(fieldName, "_refs"):
			addQueryIndexEdges(idx, id, fieldName, fieldVal)
			if shortRel := strings.TrimSuffix(fieldName, "_refs"); shortRel != fieldName {
				addQueryIndexEdges(idx, id, shortRel, fieldVal)
			}
		case strings.HasSuffix(fieldName, "_ref"):
			addQueryIndexEdges(idx, id, fieldName, fieldVal)
			if shortRel := strings.TrimSuffix(fieldName, "_ref"); shortRel != fieldName {
				addQueryIndexEdges(idx, id, shortRel, fieldVal)
			}
		}
	}
}

func addQueryIndexEdges(idx *GraphIndex, sourceID, relation string, val any) {
	switch v := val.(type) {
	case string:
		if v != "" {
			idx.AddEdge(sourceID, relation, v)
		}
	case []string:
		for _, target := range v {
			if target != "" {
				idx.AddEdge(sourceID, relation, target)
			}
		}
	case []any:
		for _, item := range v {
			if target, ok := item.(string); ok && target != "" {
				idx.AddEdge(sourceID, relation, target)
			}
		}
	}
}

func queryIndexScope(req PersistedQueryIndexRequest) string {
	var b strings.Builder
	if req.Security == nil {
		b.WriteString("nil-security")
	} else {
		b.WriteString(req.Security.AccountID)
		b.WriteString("\x00")
		roles := append([]string(nil), req.Security.Roles...)
		sort.Strings(roles)
		b.WriteString(strings.Join(roles, ","))
		b.WriteString("\x00")
		perms := append([]string(nil), req.Security.Permissions...)
		sort.Strings(perms)
		b.WriteString(strings.Join(perms, ","))
		b.WriteString("\x00")
		b.WriteString(req.Security.NamespaceID)
		b.WriteString("\x00")
		b.WriteString(req.Security.PersonaID)
	}
	if req.Storage != nil {
		b.WriteString("\x00page=")
		b.WriteString(strconv.Itoa(req.Storage.MaxPageSize))
		b.WriteString(",")
		b.WriteString(strconv.Itoa(req.Storage.DefaultPageSize))
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

func queryIndexCacheDir(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir)
}

func persistedQueryIndexPath(projectRoot, scope string) string {
	return filepath.Join(queryIndexCacheDir(projectRoot), persistedQueryIndexPrefix+scope+persistedQueryIndexSuffix)
}

func savePersistedQueryIndex(path string, req PersistedQueryIndexRequest, scope string, state queryStorageState, kinds []string, idx *GraphIndex) {
	file := persistedQueryIndexFile{
		Version:     persistedQueryIndexVersion,
		ProjectRoot: filepath.Clean(req.ProjectRoot),
		Scope:       scope,
		Fingerprint: state.combined(),
		Global:      state.Global,
		KindPrints:  state.Kinds,
		Kinds:       append([]string(nil), kinds...),
		Snapshot:    idx.Snapshot(),
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(file); err != nil {
		return
	}
	sum := sha256.Sum256(buf.Bytes())
	buf.Write(sum[:])
	if err := fileutil.EnsureDir(filepath.Dir(path)); err != nil {
		return
	}
	if err := fileutil.WriteFileAtomic(path, buf.Bytes(), 0o600); err != nil {
		fileutil.ObserveSwallowedError(err)
	}
}

func readPersistedQueryIndex(path, projectRoot, scope string, allKinds []string) (persistedQueryIndexFile, bool) {
	var file persistedQueryIndexFile
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return file, false
	}
	if len(data) <= sha256.Size {
		return file, false
	}
	payload := data[:len(data)-sha256.Size]
	sum := sha256.Sum256(payload)
	if !bytes.Equal(sum[:], data[len(data)-sha256.Size:]) {
		return file, false
	}
	if err := gob.NewDecoder(bytes.NewReader(payload)).Decode(&file); err != nil {
		return persistedQueryIndexFile{}, false
	}
	if file.Version != persistedQueryIndexVersion || file.Scope != scope || file.ProjectRoot != filepath.Clean(projectRoot) {
		return persistedQueryIndexFile{}, false
	}
	if !sameKindSet(file.Kinds, allKinds) {
		return persistedQueryIndexFile{}, false
	}
	return file, true
}

func kindSetKey(kinds []string) string {
	sorted := append([]string(nil), kinds...)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, "\x00")))
	return hex.EncodeToString(sum[:6])
}

func kindSubset(kinds, all []string) bool {
	set := make(map[string]struct{}, len(all))
	for _, kind := range all {
		set[kind] = struct{}{}
	}
	for _, kind := range kinds {
		if _, ok := set[kind]; !ok {
			return false
		}
	}
	return true
}

func sameKindSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	left := append([]string(nil), a...)
	right := append([]string(nil), b...)
	sort.Strings(left)
	sort.Strings(right)
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
