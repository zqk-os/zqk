package qa

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	changeScopeTestPath = "pkg/sample/sample.go"
	changeScopeSHA      = "5ffaa3dfd5727c37416a757a2d07366ac62591c8"
	changeScopeBaseline = `package sample

import "strconv"

func Legacy() int {
	n, _ := strconv.Atoi("1")
	return n
}
`
	changeScopeUnchanged = `package sample

import "strconv"

// Doc comment shifts every line down without changing behavior.

func Legacy() int {
	n, _ := strconv.Atoi("1")
	return n
}
`
	changeScopeIntroduced = `package sample

import "strconv"

func Legacy() int {
	n, _ := strconv.Atoi("1")
	return n
}

func Added() int {
	m, _ := strconv.Atoi("2")
	return m
}
`
)

type fakeBaselineReader struct {
	oldest     string
	oldestOK   bool
	content    string
	existed    bool
	parentOK   bool
	gotCommit  string
	gotRelPath string
}

func (f *fakeBaselineReader) OldestCommit(_ context.Context, _ []string) (string, bool) {
	return f.oldest, f.oldestOK
}

func (f *fakeBaselineReader) FileAtParent(_ context.Context, commit, relPath string) ([]byte, bool, bool) {
	f.gotCommit, f.gotRelPath = commit, relPath
	return []byte(f.content), f.existed, f.parentOK
}

func blockingFindings(t *testing.T, a *ASTAuditor, src string) []Violation {
	t.Helper()
	vs, err := a.AuditSource(changeScopeTestPath, src)
	require.NoError(t, err)
	var out []Violation
	for _, v := range vs {
		if v.Severity == "high" || v.Severity == "medium" {
			out = append(out, v)
		}
	}
	return out
}

func healthyReader() *fakeBaselineReader {
	return &fakeBaselineReader{oldest: changeScopeSHA, oldestOK: true, content: changeScopeBaseline, existed: true, parentOK: true}
}

func TestChangeScope_PreExistingFindingsAreTolerated(t *testing.T) {
	a := NewASTAuditor()
	current := blockingFindings(t, a, changeScopeUnchanged)
	require.NotEmpty(t, current, "fixture must trigger at least one blocking finding")

	reader := healthyReader()
	scoper := newChangeScoper(context.Background(), a, reader, "", []string{changeScopeSHA})
	require.NotNil(t, scoper)

	assert.Empty(t, scoper.Scope(context.Background(), changeScopeTestPath, current))
	assert.Equal(t, changeScopeSHA, reader.gotCommit)
	assert.Equal(t, changeScopeTestPath, reader.gotRelPath)
}

func TestChangeScope_IntroducedFindingsStillBlock(t *testing.T) {
	a := NewASTAuditor()
	baseline := blockingFindings(t, a, changeScopeBaseline)
	current := blockingFindings(t, a, changeScopeIntroduced)
	require.Greater(t, len(current), len(baseline))

	scoper := newChangeScoper(context.Background(), a, healthyReader(), "", []string{changeScopeSHA})
	got := scoper.Scope(context.Background(), changeScopeTestPath, current)
	assert.Len(t, got, len(current)-len(baseline))
}

func TestChangeScope_FailsClosedToWholeFile(t *testing.T) {
	a := NewASTAuditor()
	current := blockingFindings(t, a, changeScopeUnchanged)
	ctx := context.Background()

	cases := map[string]struct {
		hashes []string
		reader *fakeBaselineReader
	}{
		"no commit evidence":     {hashes: nil, reader: healthyReader()},
		"malformed hash":         {hashes: []string{"--upload-pack=evil"}, reader: healthyReader()},
		"numeric short sha only": {hashes: []string{"12345"}, reader: healthyReader()},
		"oldest unresolvable":    {hashes: []string{changeScopeSHA}, reader: &fakeBaselineReader{}},
		"parent unresolvable":    {hashes: []string{changeScopeSHA}, reader: &fakeBaselineReader{oldest: changeScopeSHA, oldestOK: true}},
		"file new in change":     {hashes: []string{changeScopeSHA}, reader: &fakeBaselineReader{oldest: changeScopeSHA, oldestOK: true, parentOK: true}},
		"baseline unparseable": {hashes: []string{changeScopeSHA}, reader: &fakeBaselineReader{
			oldest: changeScopeSHA, oldestOK: true, parentOK: true, existed: true, content: "not go",
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			scoper := newChangeScoper(ctx, a, tc.reader, "", tc.hashes)
			assert.Equal(t, current, scoper.Scope(ctx, changeScopeTestPath, current))
		})
	}
}

func TestChangeScope_AbsolutePathOutsideRootFailsClosed(t *testing.T) {
	a := NewASTAuditor()
	current := blockingFindings(t, a, changeScopeUnchanged)
	scoper := newChangeScoper(context.Background(), a, healthyReader(), "/repo/root", []string{changeScopeSHA})
	assert.Equal(t, current, scoper.Scope(context.Background(), "/elsewhere/sample.go", current))
}

func TestSubtractBaseline_MatchesAsMultisetIgnoringLineAndCounts(t *testing.T) {
	long := func(n string) Violation {
		return Violation{Type: "abstraction_violation", Message: "Function 'f' is too long (" + n + " lines)."}
	}
	swallowed := Violation{Type: "error_handling_debt", Message: "Potential swallowed error"}

	got := subtractBaseline(
		[]Violation{long("340"), swallowed, swallowed},
		[]Violation{long("329"), swallowed},
	)
	assert.Equal(t, []Violation{swallowed}, got)
}
