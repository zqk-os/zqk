package packcmd

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestPackValidate_StructuredOutputJSONAndYAML(t *testing.T) {
	t.Parallel()
	packDir := filepath.Join(t.TempDir(), "structured-pack")

	initCmd := newInitCmd()
	initCmd.SetOut(&bytes.Buffer{})
	initCmd.SetArgs([]string{"--name", "structured-pack", "--version", "1.2.3", packDir})
	require.NoError(t, initCmd.Execute())

	t.Run("unsealed_json", func(t *testing.T) {
		var buf bytes.Buffer
		cmd := newValidateCmd()
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"-f", "json", packDir})
		require.NoError(t, cmd.Execute())

		var got packValidateResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
		assert.Equal(t, "structured-pack", got.Name)
		assert.Equal(t, "1.2.3", got.Version)
		assert.True(t, got.Valid)
		assert.False(t, got.Sealed)
		assert.Empty(t, got.ContentDigest)
	})

	t.Run("unsealed_yaml", func(t *testing.T) {
		var buf bytes.Buffer
		cmd := newValidateCmd()
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"-f", "yaml", packDir})
		require.NoError(t, cmd.Execute())

		var got packValidateResult
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &got))
		assert.Equal(t, "structured-pack", got.Name)
		assert.Equal(t, "1.2.3", got.Version)
		assert.True(t, got.Valid)
		assert.False(t, got.Sealed)
	})

	pubPath := filepath.Join(t.TempDir(), "pub.hex")
	sealCmd := newSealCmd()
	sealCmd.SetOut(&bytes.Buffer{})
	sealCmd.SetArgs([]string{"--signer-id", "release@zqkos.com", "--pubkey-out", pubPath, packDir})
	require.NoError(t, sealCmd.Execute())

	t.Run("sealed_json", func(t *testing.T) {
		var buf bytes.Buffer
		cmd := newValidateCmd()
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--key", pubPath, "-f", "json", packDir})
		require.NoError(t, cmd.Execute())

		var got packValidateResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
		assert.Equal(t, "structured-pack", got.Name)
		assert.Equal(t, "1.2.3", got.Version)
		assert.True(t, got.Valid)
		assert.True(t, got.Sealed)
		assert.NotEmpty(t, got.ContentDigest)
		assert.Equal(t, "release@zqkos.com", got.SignerID)
	})

	t.Run("sealed_yaml", func(t *testing.T) {
		var buf bytes.Buffer
		cmd := newValidateCmd()
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--key", pubPath, "-f", "yaml", packDir})
		require.NoError(t, cmd.Execute())

		var got packValidateResult
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &got))
		assert.Equal(t, "structured-pack", got.Name)
		assert.True(t, got.Valid)
		assert.True(t, got.Sealed)
		assert.NotEmpty(t, got.ContentDigest)
		assert.Equal(t, "release@zqkos.com", got.SignerID)
	})
}
