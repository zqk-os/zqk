package mutation

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
)

type stubGraphConn struct {
	provider.GraphConnection
	nodes     map[string]*provider.Node
	getErr    error
	createErr error
	created   []provider.Node
}

func (s *stubGraphConn) GetNode(_ context.Context, id string, _ []string) (*provider.Node, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	return s.nodes[id], nil
}

func (s *stubGraphConn) CreateNode(_ context.Context, node provider.Node) error {
	if s.createErr != nil {
		return s.createErr
	}
	s.created = append(s.created, node)
	return nil
}

type stubGraphPool struct {
	provider.ConnectionPool
	conn        provider.GraphConnection
	getErr      error
	returnCount int
}

func (p *stubGraphPool) GetConnection(_ context.Context) (provider.GraphConnection, error) {
	if p.getErr != nil {
		return nil, p.getErr
	}
	return p.conn, nil
}

func (p *stubGraphPool) ReturnConnection(_ provider.GraphConnection) error {
	p.returnCount++
	return nil
}

type configurableLLM struct {
	codeResp   string
	codeErr    error
	docsResp   string
	docsErr    error
	gotParents []string
}

func (l *configurableLLM) GenerateCode(_ context.Context, _ string, parentCode ...string) (string, error) {
	l.gotParents = append([]string(nil), parentCode...)
	return l.codeResp, l.codeErr
}

func (l *configurableLLM) GenerateDocs(_ context.Context, _ string) (string, error) {
	return l.docsResp, l.docsErr
}

type configurableSemantic struct {
	valid bool
	err   error
}

func (s *configurableSemantic) ValidateCode(_ context.Context, _ string) (bool, error) {
	return s.valid, s.err
}

func TestSkillSynthesisClient_DefaultsAndErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	mock := &mockCentralLLM{completionResp: "```\npackage demo\n```"}
	c := NewSkillSynthesisClient(mock)
	c.SystemPromptCode = ""
	c.SystemPromptDocs = ""

	code, err := c.GenerateCode(ctx, "build parser")
	if err != nil {
		t.Fatalf("GenerateCode failed: %v", err)
	}
	if code != "package demo" {
		t.Fatalf("unexpected cleaned code: %q", code)
	}
	if mock.receivedSystem != DefaultSystemPromptCode {
		t.Fatalf("expected default code system prompt, got %q", mock.receivedSystem)
	}

	mock.completionResp = "  # Docs  "
	docs, err := c.GenerateDocs(ctx, code)
	if err != nil {
		t.Fatalf("GenerateDocs failed: %v", err)
	}
	if docs != "# Docs" {
		t.Fatalf("unexpected docs: %q", docs)
	}
	if mock.receivedSystem != DefaultSystemPromptDocs {
		t.Fatalf("expected default docs system prompt, got %q", mock.receivedSystem)
	}

	mock.completionErr = errors.New("upstream unavailable")
	if _, err := c.GenerateCode(ctx, "fail"); err == nil || !strings.Contains(err.Error(), "failed to generate code via LLM") {
		t.Fatalf("expected GenerateCode error, got %v", err)
	}
	if _, err := c.GenerateDocs(ctx, "package x"); err == nil || !strings.Contains(err.Error(), "failed to generate docs via LLM") {
		t.Fatalf("expected GenerateDocs error, got %v", err)
	}
}

func TestEngine_MutateSkill_DeterministicSuccessAndErrorPaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("happy path with parent skill hydration and persistence", func(t *testing.T) {
		conn := &stubGraphConn{
			nodes: map[string]*provider.Node{
				"p1": {ID: "p1", Properties: map[string]any{objects.FieldKeyCode: "func P1() {}"}},
				"p2": {ID: "p2", Properties: map[string]any{objects.FieldKeyCode: "func P2() {}"}},
			},
		}
		pool := &stubGraphPool{conn: conn}
		llmClient := &configurableLLM{codeResp: "func Child() {}", docsResp: "Child docs"}
		eng := NewEngine(llmClient, &configurableSemantic{valid: true}, pool)

		code, docs, err := eng.MutateSkill(ctx, "ChildSkill", "combine parents", []string{"p1", "p2"})
		if err != nil {
			t.Fatalf("MutateSkill failed: %v", err)
		}
		if code != "func Child() {}" || docs != "Child docs" {
			t.Fatalf("unexpected output: code=%q docs=%q", code, docs)
		}
		if len(llmClient.gotParents) != 2 {
			t.Fatalf("expected 2 parent codes, got %v", llmClient.gotParents)
		}
		if len(conn.created) != 1 || conn.created[0].ID != "ChildSkill" {
			t.Fatalf("expected created node ChildSkill, got %+v", conn.created)
		}
		if pool.returnCount != 1 {
			t.Fatalf("expected connection returned once, got %d", pool.returnCount)
		}
	})

	t.Run("db pool GetConnection error", func(t *testing.T) {
		pool := &stubGraphPool{getErr: errors.New("pool exhausted")}
		eng := NewEngine(&configurableLLM{}, &configurableSemantic{valid: true}, pool)
		if _, _, err := eng.MutateSkill(ctx, "S", "p", nil); err == nil || !strings.Contains(err.Error(), "failed to get db connection") {
			t.Fatalf("expected pool error, got %v", err)
		}
	})

	t.Run("parent GetNode error", func(t *testing.T) {
		conn := &stubGraphConn{getErr: errors.New("node read timeout")}
		eng := NewEngine(&configurableLLM{}, &configurableSemantic{valid: true}, &stubGraphPool{conn: conn})
		if _, _, err := eng.MutateSkill(ctx, "S", "p", []string{"p1"}); err == nil || !strings.Contains(err.Error(), "failed to get parent skill p1") {
			t.Fatalf("expected parent fetch error, got %v", err)
		}
	})

	t.Run("LLM GenerateCode error", func(t *testing.T) {
		eng := NewEngine(&configurableLLM{codeErr: errors.New("quota")}, &configurableSemantic{valid: true}, &stubGraphPool{conn: &stubGraphConn{}})
		if _, _, err := eng.MutateSkill(ctx, "S", "p", nil); err == nil || !strings.Contains(err.Error(), "failed to generate code") {
			t.Fatalf("expected code gen error, got %v", err)
		}
	})

	t.Run("semantic ValidateCode error and false result", func(t *testing.T) {
		engErr := NewEngine(&configurableLLM{codeResp: "code"}, &configurableSemantic{err: errors.New("ast broken")}, &stubGraphPool{conn: &stubGraphConn{}})
		if _, _, err := engErr.MutateSkill(ctx, "S", "p", nil); err == nil || !strings.Contains(err.Error(), "semantic validation error") {
			t.Fatalf("expected semantic error, got %v", err)
		}

		engInvalid := NewEngine(&configurableLLM{codeResp: "code"}, &configurableSemantic{valid: false}, &stubGraphPool{conn: &stubGraphConn{}})
		if _, _, err := engInvalid.MutateSkill(ctx, "S", "p", nil); err == nil || !strings.Contains(err.Error(), "failed semantic validation") {
			t.Fatalf("expected semantic invalid error, got %v", err)
		}
	})

	t.Run("LLM GenerateDocs error", func(t *testing.T) {
		eng := NewEngine(&configurableLLM{codeResp: "code", docsErr: errors.New("docs failed")}, &configurableSemantic{valid: true}, &stubGraphPool{conn: &stubGraphConn{}})
		if _, _, err := eng.MutateSkill(ctx, "S", "p", nil); err == nil || !strings.Contains(err.Error(), "failed to generate docs") {
			t.Fatalf("expected docs gen error, got %v", err)
		}
	})

	t.Run("CreateNode persistence error", func(t *testing.T) {
		conn := &stubGraphConn{createErr: errors.New("write rejected")}
		eng := NewEngine(&configurableLLM{codeResp: "code", docsResp: "docs"}, &configurableSemantic{valid: true}, &stubGraphPool{conn: conn})
		if _, _, err := eng.MutateSkill(ctx, "S", "p", nil); err == nil || !strings.Contains(err.Error(), "failed to store mutated skill") {
			t.Fatalf("expected store error, got %v", err)
		}
	})
}
