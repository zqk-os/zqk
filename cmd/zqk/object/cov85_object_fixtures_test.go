package object

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

var errCov85Obj = errors.New("cov85 storage failure")

// cov85ObjStorage is an in-memory provider: the first failReads Reads fail with
// readErr (default ErrObjectNotFound), then Reads serve objs.
type cov85ObjStorage struct {
	storage.ObjectStorageProvider
	mu        sync.Mutex
	objs      map[string]map[string]any
	failReads int
	readErr   error
	readCalls int
	assignID  string
	listRes   *storage.QueryResult
	listErr   error
	listCalls int
	createErr error
	updateErr error
	bulkErr   error
	created   []map[string]any
	updated   map[string]map[string]any
	bulkItems []storage.BulkUpdateItem
}

func (s *cov85ObjStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readCalls++
	if s.failReads > 0 {
		s.failReads--
		if s.readErr != nil {
			return nil, s.readErr
		}
		return nil, storage.ErrObjectNotFound
	}
	obj, ok := s.objs[id]
	if !ok {
		return nil, storage.ErrObjectNotFound
	}
	return maps.Clone(obj), nil
}

func (s *cov85ObjStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.createErr != nil {
		return s.createErr
	}
	if s.assignID != "" && objects.GetString(obj, objects.FieldKeyID) == "" {
		obj[objects.FieldKeyID] = s.assignID
	}
	s.created = append(s.created, maps.Clone(obj))
	if s.objs == nil {
		s.objs = map[string]map[string]any{}
	}
	s.objs[objects.GetString(obj, objects.FieldKeyID)] = maps.Clone(obj)
	return nil
}

func (s *cov85ObjStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, updates map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.updateErr != nil {
		return s.updateErr
	}
	if s.updated == nil {
		s.updated = map[string]map[string]any{}
	}
	s.updated[id] = maps.Clone(updates)
	return nil
}

func (s *cov85ObjStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *wave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listCalls++
	if s.listErr != nil {
		return nil, s.listErr
	}
	if s.listRes == nil {
		return &storage.QueryResult{}, nil
	}
	return s.listRes, nil
}

func (s *cov85ObjStorage) BulkUpdate(_ context.Context, _ *pkgctx.SecurityContext, items []storage.BulkUpdateItem) (*storage.BulkResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bulkItems = append(s.bulkItems, items...)
	if s.bulkErr != nil {
		return nil, s.bulkErr
	}
	return &storage.BulkResult{}, nil
}

// newCov85BareCmd returns a command carrying only --format plus the named bool/string flags.
func newCov85BareCmd(format string, boolFlags, stringFlags []string) *cobra.Command {
	cmd := &cobra.Command{Use: "cov85"}
	cmd.Flags().String("format", format, "")
	for _, name := range boolFlags {
		cmd.Flags().Bool(name, false, "")
	}
	for _, name := range stringFlags {
		cmd.Flags().String(name, "", "")
	}
	return cmd
}

// cov85Harness bundles a command wired to a test provider with its processor and captured output.
type cov85Harness struct {
	cmd  *cobra.Command
	proc *cli.Processor
	out  *bytes.Buffer
}

// attachCov85Proc wires st and a project root into cmd and returns the resulting harness.
func attachCov85Proc(t *testing.T, cmd *cobra.Command, st storage.ObjectStorageProvider, root string) cov85Harness {
	t.Helper()
	out := &bytes.Buffer{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetContext(cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(context.Background(), out), st))
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	return cov85Harness{cmd: cmd, proc: proc, out: out}
}

func setCov85Flags(t *testing.T, cmd *cobra.Command, kv ...string) {
	t.Helper()
	for i := 0; i+1 < len(kv); i += 2 {
		require.NoError(t, cmd.Flags().Set(kv[i], kv[i+1]), "set --%s", kv[i])
	}
}
