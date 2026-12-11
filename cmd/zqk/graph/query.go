package graph

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const emptyValue = ""

// NewQueryCmd creates a new query command
func NewQueryCmd() *cobra.Command {
	var (
		language string
		limit    int
	)

	helpBuilder := clipkg.DynamicHelpBuilder(
		"Run raw graph queries",
		"Execute queries against the storage backend.",
		"",
		"On the default file backend, use '--language filter' with key=value predicates",
		"(e.g. 'status=planned' or 'kind=goal status=active') or use 'zqk query' for ZPARQL.",
		"Cypher queries (--language cypher, the default) require an external graph backend.",
	).
		AddExample("Filter backlog items on the default file backend", "%s graph query --language filter \"status=planned\"").
		AddExample("Filter goals on the default file backend", "%s graph query --language filter \"kind=goal\"").
		AddExample("Run a Cypher query (requires external graph backend)", "%s graph query \"MATCH (n:BacklogItem) RETURN n\"")

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewGraphQueryCommandBuilder(), &cobra.Command{
		Use:   "query [query-string]",
		Short: "Run raw graph queries",
		Args:  cobra.MaximumNArgs(1),
	})

	cli.BindAsyncProgress(cmd, func(cmd *cobra.Command, args []string) error {
		var queryStr string
		if len(args) > 0 {
			queryStr = args[0]
		} else {
			return errfmt.Errorf("query string required")
		}
		return runQuery(cmd, queryStr, language, limit)
	})

	// Apply help builder to command
	helpBuilder.ApplyToCommand(cmd)

	cmd.Flags().StringVarP(&language, "language", "l", "cypher", "Query language (filter, cypher; cypher requires an external graph backend)")
	cmd.Flags().IntVar(&limit, "limit", 0, "Limit the number of results (0 = no limit)")

	return cmd
}

func parseFilterQuery(queryStr string) (string, map[string]any, error) {
	kind := objects.KindBacklogItem
	params := make(map[string]any)
	trimmed := strings.TrimSpace(queryStr)
	if trimmed == "" || trimmed == "*" {
		return kind, params, nil
	}
	normalized := strings.ReplaceAll(trimmed, ",", " ")
	for _, token := range strings.Fields(normalized) {
		k, v, ok := strings.Cut(token, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return "", nil, errfmt.Errorf("invalid filter expression %q (expected key=value, e.g. status=planned or kind=goal)", token)
		}
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if key == objects.FieldKeyKind {
			if val != "" {
				kind = val
			}
			continue
		}
		params[key] = val
	}
	return kind, params, nil
}

func runQuery(cmd *cobra.Command, queryStr string, language string, limit int) error {
	queryStr = strings.TrimSpace(queryStr)
	if queryStr == "" {
		return errfmt.Errorf("query string required")
	}

	normalizedLang := strings.ToLower(strings.TrimSpace(language))
	if normalizedLang == "" {
		normalizedLang = "cypher"
	}
	if normalizedLang != "cypher" && normalizedLang != "filter" {
		return errfmt.Errorf("unsupported query language %q; supported languages: filter, cypher", language)
	}

	if limit < 0 {
		return errfmt.Errorf("--limit must be >= 0, got %d", limit)
	}

	// Create processor
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return err
	}

	factory := proc.StorageFactory()
	if factory == nil {
		return errfmt.Errorf("storage factory unavailable")
	}

	// Prepare query
	query := storage.Query{
		Kind:       objects.KindBacklogItem, // Used for routing if not handled by explicit targeting
		Type:       storage.QueryTypeCypher,
		Expression: queryStr,
		Parameters: make(map[string]any),
	}
	if normalizedLang == "filter" {
		kind, params, parseErr := parseFilterQuery(queryStr)
		if parseErr != nil {
			return parseErr
		}
		query.Kind = kind
		query.Type = storage.QueryTypeFilter
		query.Parameters = params
	}

	// Ensure we have storage for the target kind
	storageForKind := factory.GetStorageForKind(query.Kind)

	var graphStorage storage.ObjectStorageProvider
	if hybrid, ok := storageForKind.(*storage.HybridObjectStorage); ok {
		graphStorage = hybrid.GetPrimary()
	} else {
		// If it's not hybrid, check if it's already graph or if filter query is requested
		if factory.IsGraphBackend(query.Kind) || normalizedLang == "filter" {
			graphStorage = storageForKind
		} else {
			return errfmt.Errorf("graph backend is not enabled or available for kind %s (use --language filter or 'zqk query' on the default file backend)", query.Kind)
		}
	}
	if graphStorage == nil {
		return errfmt.Errorf("graph backend is not enabled or available for kind %s", query.Kind)
	}

	// Execute query
	result, err := graphStorage.Query(proc.OperationContext(), proc.SecurityContext(), proc.StorageContext(), query)
	if err != nil {
		if normalizedLang == "cypher" && strings.Contains(err.Error(), "file backend only supports filter queries") {
			return errfmt.Newf("query execution failed (Cypher requires an external graph backend; on the default file backend use '--language filter' or 'zqk query')").Wrap(err)
		}
		return errfmt.Newf("query execution failed").Wrap(err)
	}

	result = applyQueryLimit(result, limit)

	// Output results
	return outputQueryResults(cmd, proc, result)
}

func applyQueryLimit(result *storage.QueryResult, limit int) *storage.QueryResult {
	if result == nil || limit <= 0 || len(result.Objects) <= limit {
		return result
	}
	return &storage.QueryResult{
		Objects: result.Objects[:limit],
		Groups:  result.Groups,
		Meta:    result.Meta,
	}
}

func outputQueryResults(cmd *cobra.Command, proc *cli.Processor, result *storage.QueryResult) error {
	if result == nil {
		result = &storage.QueryResult{}
	}
	format := cli.GetFormat(cmd)

	// For structured formats (JSON/YAML), output the whole result
	if format == cli.FormatJSON || format == cli.FormatYAML {
		return cli.FormatOutput(cmd, result)
	}

	// For table/human output, show objects if present, else inform user
	if len(result.Objects) > 0 {
		var sb strings.Builder
		for _, obj := range result.Objects {
			id, _ := obj[objects.FieldKeyID].(string)
			kind, _ := obj[objects.FieldKeyKind].(string)
			title, _ := obj[objects.FieldKeyTitle].(string)

			if id != "" {
				fmt.Fprintf(&sb, "[%s] %s: %s\n", kind, id, title)
			} else {
				// Non-object row
				fmt.Fprintf(&sb, "%v\n", obj)
			}
		}
		return cli.WriteOutput(cmd, []byte(sb.String()))
	}

	// No results
	return cli.WriteOutput(cmd, []byte("No results found.\n"))
}
