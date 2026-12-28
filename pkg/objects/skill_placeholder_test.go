package objects

import "testing"

func TestIsPlaceholderSkillInstructions(t *testing.T) {
	if IsPlaceholderSkillInstructions(nil) {
		t.Fatal("nil object must not count as a placeholder skill")
	}
	if !IsPlaceholderSkillInstructions(map[string]any{FieldKeyInstructions: PlaceholderSkillInstructions}) {
		t.Fatal("exact TODO scaffold must count as a placeholder skill")
	}
	if !IsPlaceholderSkillInstructions(map[string]any{FieldKeyInstructions: "  " + PlaceholderSkillInstructions + "\n"}) {
		t.Fatal("trimmed TODO scaffold must count as a placeholder skill")
	}
	if IsPlaceholderSkillInstructions(map[string]any{FieldKeyInstructions: "Write tests first."}) {
		t.Fatal("real instructions must not count as a placeholder skill")
	}
}
