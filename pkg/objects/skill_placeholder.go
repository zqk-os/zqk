package objects

import "strings"

// PlaceholderSkillInstructions is the scaffold text written by `zqk agent new`
// before an operator supplies real skill instructions.
const PlaceholderSkillInstructions = "TODO: Add instructions here."

// IsPlaceholderSkillInstructions reports whether an agent_skill still carries
// only the agent-new TODO scaffold.
func IsPlaceholderSkillInstructions(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	return strings.TrimSpace(GetString(obj, FieldKeyInstructions)) == PlaceholderSkillInstructions
}
