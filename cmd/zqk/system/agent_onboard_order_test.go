package system

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRequireInitializedForAgentOnboard(t *testing.T) {
	root := t.TempDir()
	err := requireInitializedForAgentOnboard(root)
	require.ErrorContains(t, err, "system init")

	credentialPath := paths.CredentialsPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(credentialPath)))
	require.NoError(t, fileutil.WriteSecureFile(credentialPath, []byte("credential")))
	require.NoError(t, requireInitializedForAgentOnboard(root))
}
