package internal

import (
	"strings"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	internalKindLifecycle  = objects.KindLifecycle
	internalKindObjectSpec = objects.KindObjectSpec

	internalSourceBuiltIn  = "built-in"
	internalSourceType     = "source_type"
	internalSourcePublic   = "public"
	internalSourceInternal = "internal"

	internalProfileSystem = "system"
)

// internalQueryContext aliases pkgctx.StorageContext so internal query helpers accept
// the canonical storage context without coupling parameter AST signatures to concrete structs.
type internalQueryContext = pkgctx.StorageContext

type flagCompletionEntry struct {
	name string
	fn   func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective)
}

func registerInternalFlagCompletions(cmd *cobra.Command, entries ...flagCompletionEntry) {
	for _, entry := range entries {
		if err := cmd.RegisterFlagCompletionFunc(entry.name, entry.fn); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}

func resolveObjectSpecSourceType(specPath string, specDef map[string]any) string {
	if strings.Contains(specPath, "/built-in/") {
		return internalSourceBuiltIn
	}
	if objects.GetString(specDef, objects.FieldKeyVisibility) == internalSourceInternal {
		return internalSourceInternal
	}
	return internalSourcePublic
}
