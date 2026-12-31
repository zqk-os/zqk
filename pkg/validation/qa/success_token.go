package qa

import (
	"crypto/rand"
	"fmt"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_kernel"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
)

// qaSuccessTitlePrefix is the human-readable name for a minted token. base_object
// requires title; the signed payload remains item_id+"success" and does not cover title.
const qaSuccessTitlePrefix = "QA success for "

// QASuccessTitle returns the required title for a qa_success token covering itemID.
func QASuccessTitle(itemID string) string {
	return qaSuccessTitlePrefix + itemID
}

func newQASuccessID() string {
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Sprintf("QAS-%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("QAS-%d-%x", time.Now().UnixNano(), suffix)
}

// BuildQASuccessObject builds a verified qa_success instance.
func BuildQASuccessObject(itemID, signature, publicKey string) (map[string]any, error) {
	return buildQASuccessObjectWithGrade(itemID, signature, publicKey, "")
}

// BuildQASuccessObjectWithGrade builds a verified qa_success instance with an optional evidence grade.
func BuildQASuccessObjectWithGrade(itemID, signature, publicKey, evidenceGrade string) (map[string]any, error) {
	return buildQASuccessObjectWithGrade(itemID, signature, publicKey, evidenceGrade)
}

func buildQASuccessObject(itemID, signature, publicKey string) (map[string]any, error) {
	return buildQASuccessObjectWithGrade(itemID, signature, publicKey, "")
}

func buildQASuccessObjectWithGrade(itemID, signature, publicKey, evidenceGrade string) (map[string]any, error) {
	b := instance_builders.NewForKind(KindQASuccess, objects.DefaultSchemaVersion)
	b.SetID(newQASuccessID()).
		SetField(objects.FieldKeyTitle, QASuccessTitle(itemID)).
		SetField(objects.FieldKeyItemID, itemID).
		SetStatus(string(domain_kernel.QASuccessStatusSuccess)).
		SetField(objects.FieldKeySignature, signature).
		SetField(objects.FieldKeyPublicKey, publicKey)
	if parsed, err := objects.ParseEvidenceGrade(evidenceGrade); err == nil {
		b.SetField(objects.FieldKeyEvidenceGrade, string(parsed))
	}
	return b.Build()
}
