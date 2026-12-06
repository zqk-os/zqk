package mcp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHandleObjectGet_RejectsFilesystemPaths_Issue1901(t *testing.T) {
	t.Parallel()

	outsideFile := filepath.Join(t.TempDir(), "o.yaml")
	if err := fileutil.WriteFile(outsideFile, []byte("id: OUT-1\nkind: goal\ntitle: SECRET\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	server := &Server{}
	ctx := context.Background()

	for _, badID := range []string{outsideFile, "../outside/o.yaml", `./local.yaml`, `..\outside\o.yaml`, ".env"} {
		res, err := HandleObjectGet(ctx, server, map[string]any{
			objects.FieldKeyID: badID,
		})
		if err == nil {
			t.Fatalf("HandleObjectGet(%q) expected error, got result %+v", badID, res)
		}
		if !strings.Contains(err.Error(), "invalid object ID") {
			t.Fatalf("HandleObjectGet(%q) unexpected error: %v", badID, err)
		}
	}
}
