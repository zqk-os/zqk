package bootstrap

import (
	"sync"

	"github.com/zqk-os/zqk/pkg/objects"
)

// EmbeddedBaseLifecyclePath is the archive entry for the shared base_object lifecycle
// that lifecycle_inherit_base kinds fall back to.
const EmbeddedBaseLifecyclePath = "lifecycles/kernel/base_object_lifecycle.yaml"

var embeddedBaseLifecycle = sync.OnceValues(func() ([]byte, error) {
	return ReadEmbeddedFile(EmbeddedBaseLifecyclePath)
})

func init() {
	objects.SetBuiltinBaseLifecycleSource(embeddedBaseLifecycle)
}
