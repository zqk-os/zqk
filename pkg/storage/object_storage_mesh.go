package storage

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	// MeshObjectStorage aggregates data from the local kernel and all federated peers.
)

type MeshObjectStorage struct {
	local     ObjectStorageProvider
	transport federation.Transport
}

// NewMeshObjectStorage creates a new MeshObjectStorage.
func NewMeshObjectStorage(local ObjectStorageProvider, transport federation.Transport) *MeshObjectStorage {
	if transport == nil {
		transport = federation.GetDefaultTransport()
	}
	return &MeshObjectStorage{
		local:     local,
		transport: transport,
	}
}

// List aggregates objects from local and remote kernels.
func (m *MeshObjectStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *StorageContext, filter ListFilter) (*QueryResult, error) {
	localResult, err := m.local.List(ctx, secCtx, storageCtx, filter)
	if err != nil {
		return nil, err
	}
	if filter.Kind == objects.KindRemoteKernel {
		return localResult, nil
	}

	peerFilter := ListFilter{Kind: objects.KindRemoteKernel, Limit: 0}
	peers, err := m.local.List(ctx, secCtx, storageCtx, peerFilter)
	if err != nil || len(peers.Objects) == 0 {
		logging.LogSwallowedError(err)
		return localResult, nil
	}

	localID, err := federation.GetIdentityManager().GetKernelID()
	if err != nil {
		logging.LogSwallowedError(err)
	}

	allObjects := m.queryMeshPeers(ctx, filter, peers.Objects, localID, localResult.Objects)
	return m.finalizeMeshListResult(allObjects, storageCtx, filter), nil
}

func (m *MeshObjectStorage) queryMeshPeers(ctx context.Context, filter ListFilter, peers []map[string]any, localID string, localObjects []map[string]any) []map[string]any {
	var mu sync.Mutex
	allObjects := localObjects
	poolSize := len(peers)
	if poolSize > 5 {
		poolSize = 5
	}

	pool := goroutinelabels.NewPool(goroutinelabels.DefaultBudget(), ConstStreamMeshQueryPool, ConstStreamAggregatingFederatedProjectData, poolSize, poolSize)
	pool.Start(ctx)

	for _, peer := range peers {
		id := objects.GetString(peer, objects.FieldKeyID)
		endpoint := objects.GetString(peer, objects.FieldKeyEndpoint)
		if id == localID || strings.HasSuffix(id, localID) || endpoint == "" {
			continue
		}
		if submitErr := pool.Submit(ctx, func(workerCtx context.Context) error {
			m.fetchRemotePeerObjects(workerCtx, endpoint, filter, &mu, &allObjects)
			return nil
		}); submitErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, submitErr).Log()
		}
	}

	pool.Stop()
	return allObjects
}

func (m *MeshObjectStorage) fetchRemotePeerObjects(ctx context.Context, endpoint string, filter ListFilter, mu *sync.Mutex, allObjects *[]map[string]any) {
	peerCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	args := map[string]any{
		objects.FieldKeyKind: filter.Kind,
		"filters":            filter.Filters,
		"sort_by":            filter.SortBy,
		"sort_asc":           filter.SortAsc,
		"offset":             filter.Offset,
		"limit":              filter.Limit,
		"group_by":           filter.GroupBy,
	}

	raw, err := m.transport.ExecuteTool(peerCtx, endpoint, "object_list", args)
	if err != nil {
		return
	}

	var remoteResult QueryResult
	if err := json.Unmarshal(raw, &remoteResult); err != nil {
		return
	}

	mu.Lock()
	*allObjects = append(*allObjects, remoteResult.Objects...)
	mu.Unlock()
}

func (m *MeshObjectStorage) finalizeMeshListResult(allObjects []map[string]any, storageCtx *StorageContext, filter ListFilter) *QueryResult {
	if filter.SortBy != "" {
		sortObjects(allObjects, filter.SortBy, filter.SortAsc)
	}

	totalCount := len(allObjects)
	effectiveLimit := filter.Limit
	if effectiveLimit > 0 || filter.Offset > 0 {
		start := filter.Offset
		if start > len(allObjects) {
			start = len(allObjects)
		}
		end := start + effectiveLimit
		if end > len(allObjects) || effectiveLimit == 0 {
			end = len(allObjects)
		}
		allObjects = allObjects[start:end]
	}

	var grouped map[string][]map[string]any
	if filter.GroupBy != "" && storageCtx != nil && storageCtx.EnableGrouping {
		grouped = m.groupObjects(allObjects, filter.GroupBy, storageCtx.MaxGroupSize)
	}

	meta := map[string]any{
		"total_count": totalCount,
	}
	if grouped != nil {
		meta["total_groups"] = len(grouped)
	}

	return &QueryResult{
		Objects: allObjects,
		Groups:  grouped,
		Meta:    meta,
	}
}

// Read tries local first, then searches the mesh.
func (m *MeshObjectStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	obj, err := m.local.Read(ctx, secCtx, id)
	if err == nil {
		return obj, nil
	}
	return nil, err
}

// Create only creates locally. Federation is read-only for now.
func (m *MeshObjectStorage) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	return m.local.Create(ctx, secCtx, obj)
}

func (m *MeshObjectStorage) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	return m.local.Update(ctx, secCtx, id, updates)
}

func (m *MeshObjectStorage) Delete(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, cascade bool) error {
	return m.local.Delete(ctx, secCtx, id, cascade)
}

func (m *MeshObjectStorage) Exists(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (bool, error) {
	return m.local.Exists(ctx, secCtx, id)
}

func (m *MeshObjectStorage) Query(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *StorageContext, query Query) (*QueryResult, error) {
	return m.local.Query(ctx, secCtx, storageCtx, query)
}

func (m *MeshObjectStorage) Search(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *StorageContext, query SearchQuery) (*SearchResult, error) {
	return m.local.Search(ctx, secCtx, storageCtx, query)
}

func (m *MeshObjectStorage) BeginTransaction(ctx context.Context) (ObjectTransaction, error) {
	return m.local.BeginTransaction(ctx)
}

func (m *MeshObjectStorage) BulkCreate(ctx context.Context, secCtx *pkgctx.SecurityContext, objects []map[string]any) (*BulkResult, error) {
	return m.local.BulkCreate(ctx, secCtx, objects)
}

func (m *MeshObjectStorage) BulkUpdate(ctx context.Context, secCtx *pkgctx.SecurityContext, updates []BulkUpdateItem) (*BulkResult, error) {
	return m.local.BulkUpdate(ctx, secCtx, updates)
}

func (m *MeshObjectStorage) BulkGet(ctx context.Context, secCtx *pkgctx.SecurityContext, ids []string) (*BulkResult, error) {
	return m.local.BulkGet(ctx, secCtx, ids)
}

func (m *MeshObjectStorage) BulkDelete(ctx context.Context, secCtx *pkgctx.SecurityContext, ids []string, cascade bool) (*BulkResult, error) {
	return m.local.BulkDelete(ctx, secCtx, ids, cascade)
}

func (m *MeshObjectStorage) Count(ctx context.Context, secCtx *pkgctx.SecurityContext, filter ListFilter) (int, error) {
	res, err := m.List(ctx, secCtx, nil, filter)
	if err != nil {
		return 0, err
	}
	if val, ok := res.Meta["total_count"].(int); ok {
		return val, nil
	}
	return len(res.Objects), nil
}

func (m *MeshObjectStorage) Aggregate(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *StorageContext, filter ListFilter, aggregations []Aggregation) (*AggregateResult, error) {
	return m.local.Aggregate(ctx, secCtx, storageCtx, filter, aggregations)
}

func (m *MeshObjectStorage) GetRelated(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, relationshipType string, depth int) ([]map[string]any, error) {
	return m.local.GetRelated(ctx, secCtx, id, relationshipType, depth)
}

func (m *MeshObjectStorage) GetPath(ctx context.Context, secCtx *pkgctx.SecurityContext, fromID, toID string) ([]map[string]any, error) {
	return m.local.GetPath(ctx, secCtx, fromID, toID)
}

func (m *MeshObjectStorage) GetNeighbors(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, direction string) ([]map[string]any, error) {
	return m.local.GetNeighbors(ctx, secCtx, id, direction)
}

func (m *MeshObjectStorage) Move(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, newKind string, updateReferences bool) error {
	return m.local.Move(ctx, secCtx, id, newKind, updateReferences)
}

func (m *MeshObjectStorage) Rename(ctx context.Context, secCtx *pkgctx.SecurityContext, oldID, newID string, updateReferences bool) error {
	return m.local.Rename(ctx, secCtx, oldID, newID, updateReferences)
}

// Ensure MeshObjectStorage implements ObjectStorageProvider
var _ ObjectStorageProvider = (*MeshObjectStorage)(nil)

// GetLocal returns the local storage provider.
func (m *MeshObjectStorage) GetLocal() ObjectStorageProvider {
	return m.local
}

func (m *MeshObjectStorage) Shutdown(ctx context.Context) error {
	if m.local != nil {
		return m.local.Shutdown(ctx)
	}
	return nil
}

// groupObjects groups objects by a field or comma-separated fields
func (m *MeshObjectStorage) groupObjects(objList []map[string]any, groupBy string, maxGroups int) map[string][]map[string]any {
	return crud.GroupObjectsWithOptions(objList, groupBy, maxGroups, false)
}
