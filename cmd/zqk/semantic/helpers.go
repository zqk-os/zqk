package semantic

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/semantic"
)

func defaultMaturityAssessor() *semantic.MaturityAssessor {
	return semantic.NewMaturityAssessor([]semantic.MaturityScanner{
		&semantic.StructuredDataScanner{},
		&semantic.SchemaScanner{},
		&semantic.OntologyScanner{},
		&semantic.SemanticRepositoryScanner{},
	})
}

func runMaturityAssessment(projectRoot string) (*semantic.MaturityAssessment, error) {
	return defaultMaturityAssessor().Assess(projectRoot)
}

func resolveSemanticProjectRoot(cmd *cobra.Command) (string, error) {
	ctx := cli.GetContext(cmd)
	if ctx == nil {
		return "", errfmt.Errorf("failed to get context")
	}
	projectRoot := ctx.ProjectRoot
	if projectRoot == emptyValue {
		projectRoot = cli.ResolveProjectRoot(".")
		if projectRoot == emptyValue {
			return "", errfmt.Errorf("project root not found")
		}
	}
	return projectRoot, nil
}

func assessSemanticMaturity(cmd *cobra.Command, errPrefix string) (*semantic.MaturityAssessment, error) {
	projectRoot, err := resolveSemanticProjectRoot(cmd)
	if err != nil {
		return nil, err
	}
	assessment, err := runMaturityAssessment(projectRoot)
	if err != nil {
		return nil, errfmt.Newf("%s", errPrefix).Wrap(err)
	}
	return assessment, nil
}

type textBuffer struct {
	sb  strings.Builder
	err error
}

func (b *textBuffer) println(s string) {
	if b.err != nil {
		return
	}
	_, b.err = fmt.Fprintln(&b.sb, s)
}

func (b *textBuffer) printf(format string, args ...any) {
	if b.err != nil {
		return
	}
	_, b.err = fmt.Fprintf(&b.sb, format, args...)
}

func (b *textBuffer) writeTo(cmd *cobra.Command) error {
	if b.err != nil {
		return b.err
	}
	return cli.WriteOutput(cmd, []byte(b.sb.String()))
}
