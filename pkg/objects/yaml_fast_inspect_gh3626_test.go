package objects

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const gh3626TaskID = "ATK-1798389906206474000-5d5777ca"

// gh3626AgentTaskYAML mirrors a key-sorted agent_task whose description block
// pushes the top-level id line to start exactly at idOffset.
func gh3626AgentTaskYAML(t *testing.T, idOffset int) []byte {
	t.Helper()
	var b strings.Builder
	b.WriteString("assignee_persona_ref: PER-COMMUNITY-SOFTWARE-ENGINEER\ndescription: |\n")
	const lineLen = 64
	for idOffset-b.Len() >= 2*lineLen {
		b.WriteString("    " + strings.Repeat("x", lineLen-5) + "\n")
	}
	rest := idOffset - b.Len()
	if rest < 6 {
		t.Fatalf("idOffset %d too small for fixture", idOffset)
	}
	b.WriteString("    " + strings.Repeat("y", rest-5) + "\n")
	if b.Len() != idOffset {
		t.Fatalf("fixture id offset = %d, want %d", b.Len(), idOffset)
	}
	b.WriteString("id: " + gh3626TaskID + "\nkind: agent_task\nstatus: implemented\n")
	return []byte(b.String())
}

func TestGH3626_ExtractPropertiesFromFile_IDStraddlingPrefixWindow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for offset := defaultYAMLInspectReadLimit - 48; offset < defaultYAMLInspectReadLimit+4; offset++ {
		path := filepath.Join(dir, "task.yaml")
		if err := fileutil.WriteFile(path, gh3626AgentTaskYAML(t, offset), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		id, kind := ReadIDAndKindFromYAMLFile(path)
		if id != gh3626TaskID || kind != KindAgentTask {
			t.Fatalf("id line at offset %d: got id=%q kind=%q, want %q %q", offset, id, kind, gh3626TaskID, KindAgentTask)
		}
		if got := ReadIDFromYAMLFile(path); got != gh3626TaskID {
			t.Fatalf("ReadIDFromYAMLFile at offset %d = %q, want %q", offset, got, gh3626TaskID)
		}
	}
}

func TestGH3626_ExtractIDAndKindFromYAMLPrefix_NeverReturnsCutValue(t *testing.T) {
	t.Parallel()
	for offset := defaultYAMLInspectReadLimit - 48; offset < defaultYAMLInspectReadLimit; offset++ {
		id, kind := ExtractIDAndKindFromYAMLPrefix(gh3626AgentTaskYAML(t, offset))
		if (id != "" && id != gh3626TaskID) || kind != "" {
			t.Fatalf("id line at offset %d: prefix scan returned cut id=%q kind=%q", offset, id, kind)
		}
	}
	whole := []byte("kind: agent_task\nid: " + gh3626TaskID)
	if id, kind := ExtractIDAndKindFromYAMLPrefix(whole); id != gh3626TaskID || kind != KindAgentTask {
		t.Fatalf("unterminated last line of a whole document must still parse, got id=%q kind=%q", id, kind)
	}
}

func TestGH3626_ExtractPropertiesFromFile_ShortFileWithoutTrailingNewline(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "short.yaml")
	if err := fileutil.WriteFile(path, []byte("kind: agent_task\nid: "+gh3626TaskID), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if id, kind := ReadIDAndKindFromYAMLFile(path); id != gh3626TaskID || kind != KindAgentTask {
		t.Fatalf("got id=%q kind=%q", id, kind)
	}
}
