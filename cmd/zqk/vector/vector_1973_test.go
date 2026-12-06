package vector

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVector_RejectsNaNAndUnsupportedFormats_Issue1973(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Chdir(root)

	for _, bad := range []string{"VEC-SECURITY=NaN", "VEC-SECURITY=+Inf", "VEC-SECURITY=-Inf", "VEC-SECURITY=Inf"} {
		cmd := NewVectorCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"steer", bad})
		err := cmd.Execute()
		require.Error(t, err, "expected error for %s", bad)
		assert.Contains(t, err.Error(), "finite")
	}

	for _, badFmt := range []string{"json-rpc", "stream", "bogus", "csv"} {
		cmd := NewVectorCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"list", "-f", badFmt})
		err := cmd.Execute()
		require.Error(t, err, "expected error for format %s", badFmt)
		assert.Contains(t, err.Error(), "unsupported format")
	}
}
