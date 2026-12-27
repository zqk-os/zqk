package storage_test

import (
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"

	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// A Read served from the parse cache must return the same map a cache miss decodes from YAML,
// so a reference rewrite followed by a re-read does not change ref fields from []any to []string.
func TestGetParseCacheEntry_MatchesDecodedYAMLShape_GH3549(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{
			name: "requirement_ref_lists",
			yaml: "id: REQ-3549\nkind: requirement\ntitle: Req\ngoal_refs:\n  - GOAL-1\ncriteria_refs:\n  - CRIT-1000\n",
		},
		{
			name: "backlog_item_dependencies_and_artifacts",
			yaml: "id: BLI-3549\nkind: backlog_item\ntitle: Item\nrequirement_refs:\n  - REQ-1\n  - REQ-2\ndependencies:\n  - BLI-1\nartifacts:\n  - pkg/a.go\n",
		},
		{
			name: "no_list_fields",
			yaml: "id: GOAL-3549\nkind: goal\ntitle: Goal\nstatus: active\n",
		},
	}
	f := &storagepkg.FileObjectStorage{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var want map[string]any
			if err := yaml.Unmarshal([]byte(tt.yaml), &want); err != nil {
				t.Fatalf("decode want: %v", err)
			}
			var stored map[string]any
			if err := yaml.Unmarshal([]byte(tt.yaml), &stored); err != nil {
				t.Fatalf("decode stored: %v", err)
			}
			hash := "gh3549-parse-cache-shape-" + tt.name
			f.PutParseCacheEntry(hash, stored)

			got, ok := f.GetParseCacheEntry(hash)
			if !ok {
				t.Fatalf("parse cache entry %s not found", hash)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("parse cache hit shape differs from YAML decode:\n got  %#v\n want %#v", got, want)
			}

			for _, v := range got {
				if list, ok := v.([]any); ok && len(list) > 0 {
					list[0] = "MUTATED"
				}
			}
			again, ok := f.GetParseCacheEntry(hash)
			if !ok {
				t.Fatalf("parse cache entry %s not found on second read", hash)
			}
			if !reflect.DeepEqual(again, want) {
				t.Fatalf("mutating a returned list changed the cached entry:\n got  %#v\n want %#v", again, want)
			}
		})
	}
}
