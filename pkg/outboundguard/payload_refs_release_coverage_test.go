package outboundguard

import (
	"reflect"
	"testing"
)

func TestExtractPayloadFileRefsReleaseCoverage_FindsFileArguments(t *testing.T) {
	cases := []struct {
		name      string
		cmd       string
		args      []string
		files     []string
		readStdin bool
	}{
		{"gh body file", "gh", []string{"gh", "pr", "create", "--body-file", "body.md"}, []string{"body.md"}, false},
		{"gh notes file equals", "gh", []string{"gh", "release", "--notes-file=notes.md"}, []string{"notes.md"}, false},
		{"gh input stdin", "glab", []string{"glab", "api", "--input", "-"}, nil, true},
		{"gh input equals", "gh", []string{"gh", "api", "--input=payload.json"}, []string{"payload.json"}, false},
		{"gh body equals", "gh", []string{"gh", "issue", "--body-file=issue.md"}, []string{"issue.md"}, false},
		{"gh field file", "gh", []string{"gh", "api", "-F", "query=@query.graphql", "-F", "plain=value"}, []string{"query.graphql"}, false},
		{"gh attached field file", "gh", []string{"gh", "api", "-Fquery=@attached.graphql"}, []string{"attached.graphql"}, false},
		{"gh field path", "gh", []string{"gh", "issue", "create", "-F", "body.md", "-Fbody.txt"}, []string{"body.md", "body.txt"}, false},
		{"curl data file", "curl", []string{"curl", "-d", "@data.json", "--data", "inline", "https://example.com"}, []string{"data.json"}, false},
		{"curl attached data", "curl", []string{"curl", "-d@attached.json", "--data=@a.json", "--data-binary=@b.bin", "--data-urlencode=@c.txt", "--data-ascii=@d.txt", "--json=@e.json"}, []string{"attached.json", "a.json", "b.bin", "c.txt", "d.txt", "e.json"}, false},
		{"curl upload", "curl", []string{"curl", "-T", "upload.bin", "--upload-file=other.bin", "-T", "-"}, []string{"upload.bin", "other.bin"}, true},
		{"curl form", "curl", []string{"curl", "-F", "file=@form.txt;type=text/plain", "--form=doc=<doc.txt", "--form=name=value", "--form=novalue"}, []string{"form.txt", "doc.txt"}, false},
		{"wget post", "wget", []string{"wget", "--post-file", "post.json", "--body-file=body.json", "--post-file=p2.json", "--body-file", "-"}, []string{"post.json", "body.json", "p2.json"}, true},
		{"other command", "echo", []string{"echo", "--body-file", "ignored.md"}, nil, false},
		{"missing value", "gh", []string{"gh", "--body-file"}, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files, stdin := extractPayloadFileRefs(c.cmd, c.args)
			if !reflect.DeepEqual(files, c.files) {
				t.Errorf("files = %v, want %v", files, c.files)
			}
			if stdin != c.readStdin {
				t.Errorf("reads stdin = %v, want %v", stdin, c.readStdin)
			}
		})
	}
}

func TestIsLikelyBinaryReleaseCoverage_DetectsBinaryContent(t *testing.T) {
	if isLikelyBinary(nil) {
		t.Error("empty data is not binary")
	}
	if isLikelyBinary([]byte("plain text")) {
		t.Error("plain text is not binary")
	}
	if !isLikelyBinary([]byte{'a', 0, 'b'}) {
		t.Error("data containing NUL is binary")
	}
	if !isLikelyBinary([]byte{0xff, 0xfe, 0xfd}) {
		t.Error("invalid UTF-8 is binary")
	}
	large := make([]byte, 9000)
	for i := range large {
		large[i] = 'a'
	}
	large[8500] = 0
	if isLikelyBinary(large) {
		t.Error("only the first 8192 bytes are sampled")
	}
}
