package qa

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestBuildQASuccessObjectWithGrade(t *testing.T) {
	obj, err := BuildQASuccessObjectWithGrade("BLI-GRADE-1", "deadbeef", "cafebabe", string(objects.EvidenceGradeSimulated))
	require.NoError(t, err)
	assert.Equal(t, string(objects.EvidenceGradeSimulated), obj[objects.FieldKeyEvidenceGrade])

	rep := ExtractQAReport(obj)
	assert.Equal(t, "BLI-GRADE-1", rep.ItemID)
	assert.Equal(t, string(objects.EvidenceGradeSimulated), rep.EvidenceGrade)
}
