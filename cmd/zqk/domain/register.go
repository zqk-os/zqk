package domain

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	internal "github.com/zqk-os/zqk/pkg/zqkcli"
)

var domainRegistryIDRe = regexp.MustCompile(`^DOMAIN-REG-(\d+)$`)

// NewRegisterCmd creates the register command from the generated builder
func NewRegisterCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDomainRegisterCommandBuilder()
	cmd.Flags().String("domain-id", "", "Domain ID to register")
	cmd.Flags().String(objects.KindNamespace, "", "Namespace for domain objects")
	cmd.Flags().String("spec-file", "", "Path to YAML spec file describing domain ontology")
	cmd.Flags().Bool("dry-run", false, "Preview changes without creating or updating registry")
	cli.BindAsyncProgress(cmd, runRegister)
	return cmd
}

func runRegister(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		domainID, err := cmd.Flags().GetString("domain-id")
		if err != nil {
			return errfmt.Newf("failed to get domain-id flag").Wrap(err)
		}
		namespace, err := cmd.Flags().GetString(objects.KindNamespace)
		if err != nil {
			return errfmt.Newf("failed to get namespace flag").Wrap(err)
		}
		specFile, err := cmd.Flags().GetString("spec-file")
		if err != nil {
			return errfmt.Newf("failed to get spec-file flag").Wrap(err)
		}
		dryRun, err := cmd.Flags().GetBool("dry-run")
		if err != nil {
			return errfmt.Newf("failed to get dry-run flag").Wrap(err)
		}

		domainID = strings.TrimSpace(domainID)
		namespace = strings.TrimSpace(namespace)
		specFile = strings.TrimSpace(specFile)

		if domainID == emptyValue {
			return errfmt.Errorf("%s", errfmt.Newf("--domain-id is required").Build())
		}

		if dryRun {
			msg := fmt.Sprintf("Dry run: would register domain %q (namespace=%q, spec-file=%q)\n", domainID, namespace, specFile)
			return cli.WriteOutput(cmd, []byte(msg))
		}

		entry := map[string]any{
			objects.FieldKeyID: domainID,
		}
		if namespace != emptyValue {
			entry[objects.KindNamespace] = namespace
		}
		if specFile != emptyValue {
			entry["spec_file"] = specFile
		}

		listResult, err := listDomainRegistries(proc, 1000)
		if err != nil {
			return errfmt.Newf("failed to list domain_registry").Wrap(err)
		}

		ctx, secCtx, store := proc.StorageTuple()
		if store == nil {
			return errfmt.Errorf("storage provider unavailable")
		}

		var existingRegs []map[string]any
		if listResult != nil {
			existingRegs = listResult.Objects
		}

		if len(existingRegs) == 0 {
			regID := internal.NextSequentialID(existingRegs, domainRegistryIDRe, "DOMAIN-REG-%03d")
			obj := map[string]any{
				objects.FieldKeyID:            regID,
				objects.FieldKeyKind:          objects.KindDomainRegistry,
				objects.FieldKeyTitle:         "Domain registry",
				objects.FieldKeyDomains:       []any{entry},
				objects.FieldKeyStatus:        objects.ObjectStatusActive,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			}
			opCtx := pkgctx.WithCacheUpdate(ctx, regID, objects.KindDomainRegistry, "")
			if err := store.Create(opCtx, secCtx, obj); err != nil {
				return errfmt.Newf("failed to create domain_registry").Wrap(err)
			}
			msg := fmt.Sprintf("Domain registered: %s\nRegistry: %s\n", domainID, regID)
			return cli.WriteOutput(cmd, []byte(msg))
		}

		regObj := existingRegs[0]
		regID, _ := regObj[objects.FieldKeyID].(string)
		if strings.TrimSpace(regID) == "" {
			return errfmt.Errorf("existing domain_registry is missing an id")
		}
		domains := extractDomainEntries(regObj[objects.FieldKeyDomains])
		domains = append(domains, entry)
		opCtx := pkgctx.WithCacheUpdate(ctx, regID, objects.KindDomainRegistry, "")
		if err := store.Update(opCtx, secCtx, regID, map[string]any{objects.FieldKeyDomains: domains}); err != nil {
			return errfmt.Newf("failed to update domain_registry").Wrap(err)
		}
		regObj[objects.FieldKeyDomains] = domains
		msg := fmt.Sprintf("Domain registered: %s\nRegistry: %s\n", domainID, regID)
		return cli.WriteOutput(cmd, []byte(msg))
	})(cmd, args)
}

func extractDomainEntries(raw any) []any {
	switch v := raw.(type) {
	case []any:
		out := make([]any, len(v))
		copy(out, v)
		return out
	case []map[string]any:
		out := make([]any, 0, len(v))
		for _, m := range v {
			out = append(out, m)
		}
		return out
	default:
		return []any{}
	}
}
