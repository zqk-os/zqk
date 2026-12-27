package agentonboard

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newHostHookPaths(t *testing.T) HostHookPaths {
	t.Helper()
	return HostHookPaths{ProjectRoot: t.TempDir(), HomeDir: t.TempDir()}
}

func writeHostHookFixture(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(path)))
	require.NoError(t, fileutil.WriteFile(path, []byte(content), 0o644))
}

func readHostHookFixture(t *testing.T, path string) string {
	t.Helper()
	data, err := fileutil.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

func TestHostHookJSONRoundTripPreservesLayout(t *testing.T) {
	cases := map[string]string{
		"two-space":    "{\n  \"b\": 1,\n  \"a\": [\n    true,\n    null\n  ],\n  \"c\": {}\n}\n",
		"four-space":   "{\n    \"z\": \"x\",\n    \"hooks\": {\n        \"Stop\": []\n    }\n}\n",
		"tab":          "{\n\t\"k\": 1.50,\n\t\"s\": \"\\u003cb\\u003e\"\n}",
		"compact":      `{"version":1,"hooks":{"preToolUse":[{"command":"x","timeout":1e1}]}}`,
		"empty-object": "{}\n",
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			doc, err := parseHostSettingsJSON([]byte(input))
			require.NoError(t, err)
			out, err := doc.encode()
			require.NoError(t, err)
			assert.Equal(t, input, string(out))
		})
	}
}

func TestHostHookJSONRejectsInvalidDocuments(t *testing.T) {
	for _, input := range []string{`{"a":`, `[1,2]`, `{"a":1} {"b":2}`, `"x"`} {
		_, err := parseHostSettingsJSON([]byte(input))
		assert.Error(t, err, input)
	}
}

func TestHostHookJSONEmptyInputIsEmptyObject(t *testing.T) {
	doc, err := parseHostSettingsJSON([]byte("  \n"))
	require.NoError(t, err)
	doc.root.set("hooks", newHJObject())
	out, err := doc.encode()
	require.NoError(t, err)
	assert.Equal(t, "{\n  \"hooks\": {}\n}\n", string(out))
}

func TestHostHookJSONFromAnySortsKeysAndKeepsHTML(t *testing.T) {
	node, err := hjFromAny(map[string]any{"timeout": float64(10), "command": "a && b <c>", "type": "command"})
	require.NoError(t, err)
	doc := &hjDocument{root: node, indent: "  "}
	out, err := doc.encode()
	require.NoError(t, err)
	assert.Equal(t, "{\n  \"command\": \"a && b <c>\",\n  \"timeout\": 10,\n  \"type\": \"command\"\n}", string(out))
	assert.Equal(t, "a && b <c>", node.get("command").str())
	n, ok := node.get("timeout").number()
	assert.True(t, ok)
	assert.InDelta(t, 10, n, 0)
}

func TestHostHookJSONNodeAccessors(t *testing.T) {
	doc, err := parseHostSettingsJSON([]byte(`{"a":true,"b":"s","c":[1]}`))
	require.NoError(t, err)
	v, ok := doc.root.get("a").boolean()
	assert.True(t, v && ok)
	_, ok = doc.root.get("b").boolean()
	assert.False(t, ok)
	_, ok = doc.root.get("b").number()
	assert.False(t, ok)
	assert.Empty(t, doc.root.get("c").str())
	assert.Nil(t, doc.root.get("missing"))
	assert.True(t, doc.root.del("a"))
	assert.False(t, doc.root.del("a"))
	assert.Equal(t, map[string]any{"b": "s", "c": []any{json.Number("1")}}, doc.root.toAny())
}

func TestHostHookUnifiedDiff(t *testing.T) {
	assert.Empty(t, unifiedLineDiff("f", []byte("a\nb\n"), []byte("a\nb\n")))
	before := "1\n2\n3\n4\n5\n6\n7\n8\n9\n"
	after := "1\n2\n3\n4\nfive\n6\n7\n8\n9\n"
	want := "--- a/f\n+++ b/f\n@@ -2,7 +2,7 @@\n 2\n 3\n 4\n-5\n+five\n 6\n 7\n 8\n"
	assert.Equal(t, want, unifiedLineDiff("f", []byte(before), []byte(after)))

	created := unifiedLineDiff("new.json", nil, []byte("{}"))
	assert.Equal(t, "--- a/new.json\n+++ b/new.json\n@@ -0,0 +1,1 @@\n+{}\n\\ No newline at end of file\n", created)
	assert.Equal(t, "--- a/f\n+++ b/f\n@@ -0,0 +1,2 @@\n+{\n+}\n", unifiedLineDiff("f", nil, []byte("{\n}\n")))
	assert.Equal(t, "--- a/f\n+++ b/f\n@@ -1,1 +1,1 @@\n-a\n+a\n\\ No newline at end of file\n", unifiedLineDiff("f", []byte("a\n"), []byte("a")))
}

func TestHostHookUnifiedDiffSplitsDistantHunks(t *testing.T) {
	var before, after []string
	for i := 0; i < 30; i++ {
		line := string(rune('a' + i%26))
		before = append(before, line)
		if i == 2 || i == 25 {
			line += "!"
		}
		after = append(after, line)
	}
	diff := unifiedLineDiff("f", []byte(strings.Join(before, "\n")+"\n"), []byte(strings.Join(after, "\n")+"\n"))
	assert.Equal(t, 2, strings.Count(diff, "@@ -"), diff)
}
