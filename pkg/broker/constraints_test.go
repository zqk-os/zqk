package broker

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConstraintViolationError_Error(t *testing.T) {
	t.Parallel()

	var nilErr *ConstraintViolationError
	assert.Equal(t, "constraint violation", nilErr.Error())

	noDetail := &ConstraintViolationError{Constraint: "digest", Detail: "   "}
	assert.Equal(t, "constraint violation: digest", noDetail.Error())

	withDetail := &ConstraintViolationError{Constraint: "registry", Detail: "not allowlisted"}
	assert.Equal(t, "constraint violation (registry): not allowlisted", withDetail.Error())
}

func TestValidateConstraints_DigestRegistryPrivilegedAndBindRoots(t *testing.T) {
	t.Parallel()

	const validDigestImage = "ghcr.io/zqk-os/builder@sha256:0123456789abcdef"

	cases := []struct {
		name           string
		constraints    map[string]any
		args           map[string]any
		wantConstraint string
	}{
		{
			name:        "empty constraints allow anything",
			constraints: nil,
			args:        map[string]any{"privileged": true},
		},
		{
			name:        "require_digest passes with sha256 digest",
			constraints: map[string]any{constraintRequireDigest: true},
			args:        map[string]any{argImage: validDigestImage},
		},
		{
			name:        "require_digest string bool passes with digest",
			constraints: map[string]any{constraintRequireDigest: "true"},
			args:        map[string]any{argImage: validDigestImage},
		},
		{
			name:           "require_digest fails when image missing",
			constraints:    map[string]any{constraintRequireDigest: true},
			args:           map[string]any{},
			wantConstraint: "digest",
		},
		{
			name:           "require_digest fails on mutable tag",
			constraints:    map[string]any{constraintRequireDigest: true},
			args:           map[string]any{argImage: "ghcr.io/zqk-os/builder:latest"},
			wantConstraint: "digest",
		},
		{
			name:        "require_digest false allows tag",
			constraints: map[string]any{constraintRequireDigest: false},
			args:        map[string]any{argImage: "ghcr.io/zqk-os/builder:v1.0.0"},
		},
		{
			name:        "allowed_registries passes case-insensitively with []string",
			constraints: map[string]any{constraintAllowedRegistries: []string{"GHCR.IO", "gcr.io"}},
			args:        map[string]any{argImage: validDigestImage},
		},
		{
			name:        "allowed_registries passes with []any and default docker.io",
			constraints: map[string]any{constraintAllowedRegistries: []any{"docker.io", nil, ""}},
			args:        map[string]any{argImage: "alpine:3.20"},
		},
		{
			name:        "allowed_registries supports localhost and host:port",
			constraints: map[string]any{constraintAllowedRegistries: []string{"localhost:5000", "localhost"}},
			args:        map[string]any{argImage: "localhost:5000/zqk/dev:1"},
		},
		{
			name:           "allowed_registries fails when image missing",
			constraints:    map[string]any{constraintAllowedRegistries: []string{"ghcr.io"}},
			args:           nil,
			wantConstraint: "registry",
		},
		{
			name:           "allowed_registries rejects unlisted registry",
			constraints:    map[string]any{constraintAllowedRegistries: []string{"ghcr.io"}},
			args:           map[string]any{argImage: "quay.io/evil/img@sha256:deadbeef"},
			wantConstraint: "registry",
		},
		{
			name:           "forbid_privileged rejects bool true",
			constraints:    map[string]any{constraintForbidPrivileged: true},
			args:           map[string]any{argPrivileged: true},
			wantConstraint: "privileged",
		},
		{
			name:           "forbid_privileged rejects string true",
			constraints:    map[string]any{constraintForbidPrivileged: true},
			args:           map[string]any{argPrivileged: "true"},
			wantConstraint: "privileged",
		},
		{
			name:        "forbid_privileged allows false and missing",
			constraints: map[string]any{constraintForbidPrivileged: true},
			args:        map[string]any{argPrivileged: false},
		},
		{
			name:        "allowed_bind_roots accepts exact root and nested subpaths",
			constraints: map[string]any{constraintAllowedBindRoots: []string{"/workspace", "/tmp/cache"}},
			args: map[string]any{
				argBindMount:  "/workspace",
				argBindMounts: []string{"/workspace/src", "/tmp/cache/go", "  "},
			},
		},
		{
			name:           "allowed_bind_roots blocks path traversal escape",
			constraints:    map[string]any{constraintAllowedBindRoots: []string{"/workspace"}},
			args:           map[string]any{argBindMount: "/workspace/../../etc/passwd"},
			wantConstraint: "bind",
		},
		{
			name:           "allowed_bind_roots blocks sibling prefix spoofing",
			constraints:    map[string]any{constraintAllowedBindRoots: []string{"/workspace"}},
			args:           map[string]any{argBindMount: "/workspace-evil/secrets"},
			wantConstraint: "bind",
		},
		{
			name:           "allowed_bind_roots checks []any bind_mounts list",
			constraints:    map[string]any{constraintAllowedBindRoots: []any{"/workspace"}},
			args:           map[string]any{argBindMounts: []any{"/workspace/ok", nil, "", "/var/run/docker.sock"}},
			wantConstraint: "bind",
		},
		{
			name: "combined constraints all satisfied",
			constraints: map[string]any{
				constraintRequireDigest:     true,
				constraintAllowedRegistries: []string{"ghcr.io"},
				constraintForbidPrivileged:  true,
				constraintAllowedBindRoots:  []string{"/workspace"},
			},
			args: map[string]any{
				argImage:      validDigestImage,
				argPrivileged: false,
				argBindMount:  "/workspace/app",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateConstraints(tc.constraints, tc.args)
			if tc.wantConstraint == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			var cve *ConstraintViolationError
			require.ErrorAs(t, err, &cve)
			assert.Equal(t, tc.wantConstraint, cve.Constraint)
		})
	}
}

func TestMaxOutputFromConstraints(t *testing.T) {
	t.Parallel()

	assert.Equal(t, DefaultMaxOutputBytes, MaxOutputFromConstraints(nil, 0))
	assert.Equal(t, 4096, MaxOutputFromConstraints(nil, 4096))
	assert.Equal(t, 4096, MaxOutputFromConstraints(map[string]any{constraintMaxOutputBytes: nil}, 4096))
	assert.Equal(t, 1024, MaxOutputFromConstraints(map[string]any{constraintMaxOutputBytes: 1024}, 4096))
	assert.Equal(t, 512, MaxOutputFromConstraints(map[string]any{constraintMaxOutputBytes: int64(512)}, 4096))
	assert.Equal(t, 256, MaxOutputFromConstraints(map[string]any{constraintMaxOutputBytes: float64(256)}, 4096))
	assert.Equal(t, 128, MaxOutputFromConstraints(map[string]any{constraintMaxOutputBytes: float32(128)}, 4096))
	assert.Equal(t, 2048, MaxOutputFromConstraints(map[string]any{constraintMaxOutputBytes: " 2048 "}, 4096))
	// Larger grant limit cannot exceed defaultMax.
	assert.Equal(t, 4096, MaxOutputFromConstraints(map[string]any{constraintMaxOutputBytes: 8192}, 4096))
	// Invalid or non-positive values fall back to defaultMax.
	assert.Equal(t, 4096, MaxOutputFromConstraints(map[string]any{constraintMaxOutputBytes: 0}, 4096))
	assert.Equal(t, 4096, MaxOutputFromConstraints(map[string]any{constraintMaxOutputBytes: -10}, 4096))
	assert.Equal(t, 4096, MaxOutputFromConstraints(map[string]any{constraintMaxOutputBytes: "not-a-number"}, 4096))
	assert.Equal(t, 4096, MaxOutputFromConstraints(map[string]any{constraintMaxOutputBytes: true}, 4096))
}

func TestConstraintHelpers_EdgeCases(t *testing.T) {
	t.Parallel()

	// stringArg
	assert.Equal(t, "", stringArg(nil, "k"))
	assert.Equal(t, "", stringArg(map[string]any{"k": nil}, "k"))
	assert.Equal(t, "val", stringArg(map[string]any{"k": "  val  "}, "k"))
	assert.Equal(t, "42", stringArg(map[string]any{"k": 42}, "k"))

	// boolArg
	assert.False(t, boolArg(nil, "k"))
	assert.False(t, boolArg(map[string]any{"k": nil}, "k"))
	assert.True(t, boolArg(map[string]any{"k": true}, "k"))
	assert.False(t, boolArg(map[string]any{"k": false}, "k"))
	assert.True(t, boolArg(map[string]any{"k": " true "}, "k"))
	assert.False(t, boolArg(map[string]any{"k": "invalid"}, "k"))
	assert.False(t, boolArg(map[string]any{"k": 1}, "k"))

	// boolConstraint
	assert.False(t, boolConstraint(map[string]any{}, "k"))
	assert.False(t, boolConstraint(map[string]any{"k": nil}, "k"))
	assert.True(t, boolConstraint(map[string]any{"k": true}, "k"))
	assert.True(t, boolConstraint(map[string]any{"k": "TRUE"}, "k"))
	assert.False(t, boolConstraint(map[string]any{"k": "nope"}, "k"))
	assert.False(t, boolConstraint(map[string]any{"k": 123}, "k"))

	// stringSliceConstraint
	assert.Nil(t, stringSliceConstraint(map[string]any{}, "k"))
	assert.Nil(t, stringSliceConstraint(map[string]any{"k": nil}, "k"))
	assert.Nil(t, stringSliceConstraint(map[string]any{"k": 123}, "k"))
	assert.Equal(t, []string{"a", "b"}, stringSliceConstraint(map[string]any{"k": []string{" a ", "", "b"}}, "k"))
	assert.Equal(t, []string{"a", "42"}, stringSliceConstraint(map[string]any{"k": []any{" a ", nil, "", 42}}, "k"))

	// bindMountArgs
	assert.Empty(t, bindMountArgs(nil))
	assert.Equal(t, []string{"/a"}, bindMountArgs(map[string]any{argBindMount: "/a"}))
	assert.Equal(t, []string{"/a"}, bindMountArgs(map[string]any{argBindMount: "/a", argBindMounts: nil}))
	assert.Equal(t, []string{"/a", "/b"}, bindMountArgs(map[string]any{argBindMount: "/a", argBindMounts: []string{"/b", "  "}}))
	assert.Equal(t, []string{"/c"}, bindMountArgs(map[string]any{argBindMounts: []any{" /c ", nil, ""}}))

	// registryHost
	assert.Equal(t, "", registryHost("   "))
	assert.Equal(t, "docker.io", registryHost("alpine:latest"))
	assert.Equal(t, "docker.io", registryHost("library/alpine@sha256:abc"))
	assert.Equal(t, "ghcr.io", registryHost("ghcr.io/org/app@sha256:abc"))
	assert.Equal(t, "localhost", registryHost("localhost/org/app:v1"))
	assert.Equal(t, "localhost:5000", registryHost("localhost:5000/app:v1"))

	// pathUnderRoots
	assert.True(t, pathUnderRoots("workspace/sub", []string{"/workspace"}))
	assert.False(t, pathUnderRoots("/etc/passwd", []string{"/workspace"}))

	// asPositiveInt error paths
	_, err := asPositiveInt("not-int")
	assert.Error(t, err)
	_, err = asPositiveInt(struct{}{})
	assert.Error(t, err)
}

func TestValidateConstraints_ConsolidatedHelperNegativeBoundaries(t *testing.T) {
	t.Parallel()

	var typedNil *string
	// Malformed slice elements (<nil>, typed nil, blank) are ignored while valid items are enforced.
	err := ValidateConstraints(
		map[string]any{constraintAllowedRegistries: []any{nil, typedNil, "<nil>", "  ", "ghcr.io"}},
		map[string]any{argImage: "quay.io/bad/img@sha256:abc"},
	)
	require.Error(t, err)
	var cve *ConstraintViolationError
	require.ErrorAs(t, err, &cve)
	assert.Equal(t, "registry", cve.Constraint)

	// Single-string allowed_registries constraint is honored and rejects unlisted registries.
	err = ValidateConstraints(
		map[string]any{constraintAllowedRegistries: "ghcr.io"},
		map[string]any{argImage: "quay.io/bad/img@sha256:abc"},
	)
	require.Error(t, err)
	require.ErrorAs(t, err, &cve)
	assert.Equal(t, "registry", cve.Constraint)

	// Malformed non-bool privileged flag fails closed to false (no panic on non-string/non-bool).
	assert.NoError(t, ValidateConstraints(
		map[string]any{constraintForbidPrivileged: true},
		map[string]any{argPrivileged: struct{}{}},
	))

	// Malformed bind_mounts types fail closed without panic.
	assert.Empty(t, bindMountArgs(map[string]any{argBindMounts: 999}))
}
