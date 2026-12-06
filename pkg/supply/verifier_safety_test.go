package supply

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVerifier_SecurityGuards(t *testing.T) {
	t.Parallel()
	v := NewVerifier()

	// 1. OpenVEX @context prefix spoofing must be rejected.
	spoofedVEX := []byte(`{
		"@context": "https://openvex.dev/ns.evil.example/v0.2.0",
		"@id": "id1",
		"author": "author",
		"statements": [{"status": "fixed"}]
	}`)
	assert.Error(t, v.VerifyOpenVEXBytes(spoofedVEX))

	// 2. Nil readFile callback must return error instead of panicking.
	sum := sha256.Sum256([]byte("ok"))
	validHex := hex.EncodeToString(sum[:])
	assert.Error(t, v.VerifyChecksums([]byte(validHex+"  ok.tar.gz\n"), nil))

	// 3. Traversal and absolute filenames in checksums manifest must be rejected before readFile.
	called := false
	reader := func(filename string) ([]byte, error) {
		called = true
		return []byte("ok"), nil
	}
	for _, bad := range []string{"../secret.txt", "/etc/passwd", "a/../../b", "dir\\file", "bad\x00file"} {
		err := v.VerifyChecksums([]byte(fmt.Sprintf("%s  %s\n", validHex, bad)), reader)
		assert.Error(t, err, "expected error for filename %q", bad)
	}
	assert.False(t, called, "readFile must not be called for unsafe manifest filenames")

	// 4. Short/malformed digest length must fail.
	assert.Error(t, v.VerifyChecksums([]byte("deadbeef  ok.tar.gz\n"), reader))

	// 5. Standard sha256sum binary-mode '*' prefix is supported cleanly.
	assert.NoError(t, v.VerifyChecksums([]byte(validHex+"  *ok.tar.gz\n"), func(filename string) ([]byte, error) {
		assert.Equal(t, "ok.tar.gz", filename)
		return []byte("ok"), nil
	}))
}
