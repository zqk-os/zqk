package whatsnext

import (
	"strings"

	observerpkg "github.com/zqk-os/zqk/pkg/observer"
)

// EvaluateStreamAdvisories returns non-empty active (not yet policy-covered)
// advisory recommendations produced by zqk-stream-interpreter.
// Returns nil when projectRoot is blank, no recommendations file exists,
// or every recorded pattern is already covered by a promoted policy.
func EvaluateStreamAdvisories(projectRoot string) []observerpkg.StreamRecommendation {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return nil
	}
	recs := observerpkg.LoadActiveStreamRecommendations(root)
	if len(recs) == 0 {
		return nil
	}
	return recs
}
