package system

import (
	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/migration/parser"
)

// CheckObjectLegacyContext groups state for legacy checkObject
type CheckObjectLegacyContext struct {
	Ctx               *cli.Context
	Cmd               *cobra.Command
	Obj               *parser.ParsedObject
	FilePath          string
	Kind              string
	HashRegistryCache *HashRegistryCacheType
	ProjectRoot       string
}
