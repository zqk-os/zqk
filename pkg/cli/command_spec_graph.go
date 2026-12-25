package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/appledouble"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	commandSpecExtYAML                        = ".yaml"
	commandSpecExtYML                         = ".yml"
	commandSpecFilenameTokenCommand           = "command"
	commandSpecLogMsgParseInfoFailed          = "Failed to parse command spec info"
	commandSpecLogFieldFile                   = "file"
	commandSpecFieldOperationType             = "operation_type"
	commandSpecPropertyName                   = "name"
	commandSpecPropertyType                   = "type"
	commandSpecPropertyFilePath               = "file_path"
	commandSpecPropertyTargetKind             = "target_kind"
	commandSpecPropertyShort                  = "short"
	commandSpecPropertyDescription            = "description"
	commandSpecPropertyArgsType               = "args_type"
	commandSpecPropertyArgsCount              = "args_count"
	commandSpecPropertyAliases                = "aliases"
	commandSpecPropertySynonyms               = "synonyms"
	commandSpecPropertyDataInput              = "data_input"
	commandSpecPropertyUpdateFlags            = "update_flags"
	commandSpecPropertyDryRun                 = "dry_run"
	commandSpecPropertyCascade                = "cascade"
	commandSpecPropertyUnlinkReferences       = "unlink_references"
	commandSpecPropertyQueryFlags             = "query_flags"
	commandSpecPropertyListHarnessFlags       = "list_harness_flags"
	commandSpecPropertyCountHarnessFlags      = "count_harness_flags"
	commandSpecPropertyFieldsHarnessFlags     = "fields_harness_flags"
	commandSpecPropertyFieldsIncludeListKinds = "fields_include_list_kinds"
	commandSpecEdgePropertyRelation           = "relationship"
	commandSpecLogMsgCreateEdgeFail           = "Failed to create edge"
	commandSpecLogFieldFrom                   = "from"
	commandSpecLogFieldTo                     = "to"
	commandSpecLogFieldType                   = "type"
	commandSpecQueryParamTargetKind           = "targetKind"
	commandSpecQueryParamOperation            = "operationType"
	commandSpecQueryParamName                 = "name"
	commandSpecQueryReturnAliasCmd            = "cmd"
	commandSpecTypeRegularCommand             = "command"
	commandSpecTypeCRUDCommand                = "crud_command"
	commandSpecEdgeTypeObjectKind             = "object_kind"
	commandSpecEdgeTypeAlias                  = "alias"
	commandSpecEdgeTypeSynonym                = "synonym"
	commandSpecEdgeTypeSubcommand             = "subcommand"
	commandSpecEdgeTypeOperation              = "operation"
	commandSpecEdgeTokenSeparator             = ":"
)

var commandSpecCommonKinds = []string{
	objects.KindBacklogItem,
	objects.KindRequirement,
	objects.KindGoal,
	objects.KindMilestone,
	objects.KindComponent,
	objects.KindCriteria,
}

// CommandSpecGraph represents the graph structure of command specifications
// This enables relationship discovery and GraphRAG understanding
type CommandSpecGraph struct {
	specsDir string
	specs    map[string]*CommandSpecInfo // command name -> spec info
	edges    map[string][]string         // command name -> list of related commands/objects
}

// CommandSpecInfo contains information about a command spec for graph analysis
type CommandSpecInfo struct {
	Name          string
	Type          string // "command" or "crud_command"
	FilePath      string
	Spec          *CommandSpec     // Full spec (loaded when needed)
	CRUDSpec      *CRUDCommandSpec // Full CRUD spec (if applicable)
	OperationType string           // For CRUD commands: "create", "read", "update", "delete", "list"
	TargetKind    string           // Object kind this command operates on (e.g., "backlog_item")
	Subcommands   []string         // Subcommand names
}

// NewCommandSpecGraph creates a new command spec graph
func NewCommandSpecGraph(specsDir string) *CommandSpecGraph {
	return &CommandSpecGraph{
		specsDir: specsDir,
		specs:    make(map[string]*CommandSpecInfo),
		edges:    make(map[string][]string),
	}
}

// BuildGraph scans all command spec files and builds the graph structure
func (csg *CommandSpecGraph) BuildGraph() error {
	if csg == nil {
		return errfmt.Errorf("command spec graph is nil")
	}
	if csg.specsDir == emptyValue {
		return errfmt.Errorf("specs directory not provided")
	}
	if csg.specs == nil {
		csg.specs = make(map[string]*CommandSpecInfo)
	}
	if csg.edges == nil {
		csg.edges = make(map[string][]string)
	}

	if err := csg.collectCommandSpecs(); err != nil {
		return err
	}
	for name, info := range csg.specs {
		csg.buildCommandEdges(name, info)
	}
	return nil
}

func (csg *CommandSpecGraph) collectCommandSpecs() error {
	entries, err := fileutil.ReadDir(csg.specsDir)
	if err != nil {
		return errfmt.Newf("failed to read spec directory").Wrap(err)
	}

	for _, entry := range entries {
		if entry.IsDir() || appledouble.IsSidecarFileName(entry.Name()) {
			continue
		}
		lowerName := strings.ToLower(entry.Name())
		if !strings.HasSuffix(lowerName, commandSpecExtYAML) && !strings.HasSuffix(lowerName, commandSpecExtYML) {
			continue
		}
		if !strings.Contains(entry.Name(), commandSpecFilenameTokenCommand) {
			continue
		}

		specPath := filepath.Join(csg.specsDir, entry.Name())
		info, parseErr := csg.parseCommandSpecInfo(specPath)
		if parseErr != nil {
			eventLogger := logging.NewEventLogger(pkgctx.NewSystemContext())
			eventLogger.LogWarning(commandSpecLogMsgParseInfoFailed,
				logging.String(commandSpecLogFieldFile, specPath),
				logging.Error(parseErr))
			continue
		}

		if info.Name != emptyValue {
			csg.specs[info.Name] = info
		}
	}
	return nil
}

func (csg *CommandSpecGraph) appendEdgeToken(name, edgeType, value string) {
	csg.edges[name] = append(csg.edges[name], edgeToken(edgeType, value))
}

func (csg *CommandSpecGraph) buildCommandEdges(name string, info *CommandSpecInfo) {
	if info.TargetKind != emptyValue {
		csg.appendEdgeToken(name, commandSpecEdgeTypeObjectKind, info.TargetKind)
	}
	if info.Spec != nil {
		for _, alias := range info.Spec.Aliases {
			csg.appendEdgeToken(name, commandSpecEdgeTypeAlias, alias)
		}
		for _, synonym := range info.Spec.Synonyms {
			csg.appendEdgeToken(name, commandSpecEdgeTypeSynonym, synonym)
		}
	}
	if info.CRUDSpec != nil {
		for _, alias := range info.CRUDSpec.Aliases {
			csg.appendEdgeToken(name, commandSpecEdgeTypeAlias, alias)
		}
		for _, synonym := range info.CRUDSpec.Synonyms {
			csg.appendEdgeToken(name, commandSpecEdgeTypeSynonym, synonym)
		}
	}
	for _, subcmd := range info.Subcommands {
		csg.appendEdgeToken(name, commandSpecEdgeTypeSubcommand, subcmd)
	}
	if info.OperationType != emptyValue {
		csg.appendEdgeToken(name, commandSpecEdgeTypeOperation, info.OperationType)
	}
}

// parseCommandSpecInfo parses minimal info from a command spec file without full loading
func (csg *CommandSpecGraph) parseCommandSpecInfo(filePath string) (*CommandSpecInfo, error) {
	data, err := fileutil.ReadFile(filePath)
	if err != nil {
		return nil, err
	}

	// First check if it's a CRUD spec
	var tempSpec map[string]any
	if err := yaml.Unmarshal(data, &tempSpec); err != nil {
		return nil, err
	}

	info := &CommandSpecInfo{
		FilePath: filePath,
	}

	// Check if it's a CRUD command spec
	if operationType, ok := tempSpec[commandSpecFieldOperationType].(string); ok {
		info.Type = commandSpecTypeCRUDCommand
		info.OperationType = operationType

		// Parse as CRUDCommandSpec
		var crudSpec CRUDCommandSpec
		if err := yaml.Unmarshal(data, &crudSpec); err == nil {
			info.CRUDSpec = &crudSpec
			info.Name = crudSpec.Name
			// Extract target kind from name or description
			info.TargetKind = csg.extractTargetKind(crudSpec.Name, crudSpec.Description)
		}
	} else {
		// Regular command spec
		info.Type = commandSpecTypeRegularCommand

		var spec CommandSpec
		if err := yaml.Unmarshal(data, &spec); err == nil {
			info.Spec = &spec
			info.Name = spec.Name
			// Extract target kind from name or description
			info.TargetKind = csg.extractTargetKind(spec.Name, spec.Description)
			// Extract subcommands
			if len(spec.Subcommands) > 0 {
				info.Subcommands = make([]string, len(spec.Subcommands))
				for i, subcmd := range spec.Subcommands {
					info.Subcommands[i] = subcmd.Name
				}
			}
		}
	}

	return info, nil
}

// extractTargetKind extracts the object kind a command operates on
// This is inferred from command name or description
func (csg *CommandSpecGraph) extractTargetKind(name, description string) string {
	// Common patterns:
	// - "get <id>" -> operates on objects (generic)
	// - "object get" -> operates on objects
	// - "backlog_item create" -> operates on backlog_item
	// - "delete <id>" -> operates on objects (generic)

	// Check if name contains object kind hints
	lowerName := strings.ToLower(name)
	if strings.Contains(lowerName, "object") {
		return "object" // Generic object operations
	}

	// Check description for object kind references
	lowerDesc := strings.ToLower(description)
	// Look for patterns like "backlog_item", "requirement", etc.
	// This is a simple heuristic - could be enhanced with NLP
	for _, kind := range commandSpecCommonKinds {
		if strings.Contains(lowerDesc, kind) {
			return kind
		}
	}

	return "" // Unknown or generic
}

// GetSpecInfo returns spec info for a command
func (csg *CommandSpecGraph) GetSpecInfo(commandName string) (*CommandSpecInfo, error) {
	if csg == nil {
		return nil, errfmt.Errorf("command spec graph is nil")
	}
	info, exists := csg.specs[commandName]
	if !exists {
		return nil, errfmt.Errorf("command spec not found: %s", commandName)
	}
	return info, nil
}

// GetAllSpecs returns all command spec infos
func (csg *CommandSpecGraph) GetAllSpecs() map[string]*CommandSpecInfo {
	if csg == nil {
		return nil
	}
	return csg.specs
}

// GetEdges returns edges for a command
func (csg *CommandSpecGraph) GetEdges(commandName string) []string {
	if csg == nil {
		return nil
	}
	return csg.edges[commandName]
}

func edgeToken(edgeType, value string) string {
	return fmt.Sprintf("%s:%s", edgeType, value)
}

// StoreInGraph stores command specs as nodes in the graph backend
// This enables GraphRAG queries and relationship discovery
func (csg *CommandSpecGraph) StoreInGraph(ctx context.Context, conn provider.GraphConnection) error {
	if csg == nil {
		return errfmt.Errorf("command spec graph is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if conn == nil {
		return errfmt.Errorf("graph connection not provided")
	}

	names := make([]string, 0, len(csg.specs))
	for name := range csg.specs {
		names = append(names, name)
	}
	slices.Sort(names)

	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		info := csg.specs[name]
		if info == nil {
			continue
		}
		node := buildCommandSpecNode(name, info)
		if err := conn.CreateNode(ctx, node); err != nil {
			return errfmt.Errorf("failed to create node for command %s: %w", name, err)
		}
		csg.storeCommandSpecEdges(ctx, conn, node.ID, name)
	}

	return nil
}

func buildCommandSpecNode(name string, info *CommandSpecInfo) provider.Node {
	node := provider.Node{
		ID:     fmt.Sprintf("cmd_spec_%s", name),
		Labels: []string{"CommandSpec", "Spec"},
		Properties: map[string]any{
			commandSpecPropertyName:       name,
			commandSpecPropertyType:       info.Type,
			commandSpecPropertyFilePath:   info.FilePath,
			commandSpecFieldOperationType: info.OperationType,
			commandSpecPropertyTargetKind: info.TargetKind,
		},
	}

	if info.Spec != nil {
		populateCommandSpecNodeProps(node.Properties, info.Spec)
	}
	if info.CRUDSpec != nil {
		populateCRUDCommandSpecNodeProps(node.Properties, info.CRUDSpec)
	}
	return node
}

func populateCommandSpecNodeProps(props map[string]any, spec *CommandSpec) {
	props[commandSpecPropertyShort] = spec.Short
	props[commandSpecPropertyDescription] = spec.Description
	if spec.Args != nil {
		props[commandSpecPropertyArgsType] = spec.Args.Type
		if spec.Args.Count != nil {
			props[commandSpecPropertyArgsCount] = *spec.Args.Count
		}
	}
	if len(spec.Aliases) > 0 {
		props[commandSpecPropertyAliases] = spec.Aliases
	}
	if len(spec.Synonyms) > 0 {
		props[commandSpecPropertySynonyms] = spec.Synonyms
	}
	props[commandSpecPropertyListHarnessFlags] = spec.ListHarnessFlags
	props[commandSpecPropertyCountHarnessFlags] = spec.CountHarnessFlags
	props[commandSpecPropertyFieldsHarnessFlags] = spec.FieldsHarnessFlags
	props[commandSpecPropertyFieldsIncludeListKinds] = spec.FieldsIncludeListKinds
	props[commandSpecPropertyQueryFlags] = spec.QueryFlags
}

func populateCRUDCommandSpecNodeProps(props map[string]any, crudSpec *CRUDCommandSpec) {
	props[commandSpecPropertyShort] = crudSpec.Short
	props[commandSpecPropertyDescription] = crudSpec.Description
	props[commandSpecPropertyDataInput] = crudSpec.DataInput
	props[commandSpecPropertyUpdateFlags] = crudSpec.UpdateFlags
	props[commandSpecPropertyDryRun] = crudSpec.DryRun
	props[commandSpecPropertyCascade] = crudSpec.Cascade
	props[commandSpecPropertyUnlinkReferences] = crudSpec.UnlinkReferences
	props[commandSpecPropertyQueryFlags] = crudSpec.QueryFlags
	props[commandSpecPropertyListHarnessFlags] = crudSpec.ListHarnessFlags
	props[commandSpecPropertyCountHarnessFlags] = crudSpec.CountHarnessFlags
	props[commandSpecPropertyFieldsHarnessFlags] = crudSpec.FieldsHarnessFlags
	props[commandSpecPropertyFieldsIncludeListKinds] = crudSpec.FieldsIncludeListKinds
	if len(crudSpec.Aliases) > 0 {
		props[commandSpecPropertyAliases] = crudSpec.Aliases
	}
	if len(crudSpec.Synonyms) > 0 {
		props[commandSpecPropertySynonyms] = crudSpec.Synonyms
	}
}

func (csg *CommandSpecGraph) storeCommandSpecEdges(ctx context.Context, conn provider.GraphConnection, fromNodeID, name string) {
	for _, edgeTarget := range csg.edges[name] {
		edgeType, targetID, ok := strings.Cut(edgeTarget, commandSpecEdgeTokenSeparator)
		if !ok {
			continue
		}

		var targetNodeID string
		switch edgeType {
		case commandSpecEdgeTypeObjectKind:
			targetNodeID = fmt.Sprintf("spec_%s", targetID)
		case commandSpecEdgeTypeSubcommand:
			targetNodeID = fmt.Sprintf("cmd_spec_%s", targetID)
		case commandSpecEdgeTypeOperation:
			targetNodeID = fmt.Sprintf("operation_%s", targetID)
		default:
			continue
		}

		edge := provider.Edge{
			FromID: fromNodeID,
			ToID:   targetNodeID,
			Type:   strings.ToUpper(edgeType),
			Properties: map[string]any{
				commandSpecEdgePropertyRelation: edgeType,
			},
		}

		if err := conn.CreateEdge(ctx, edge); err != nil {
			eventLogger := logging.NewEventLogger(pkgctx.NewSystemContext())
			eventLogger.LogWarning(commandSpecLogMsgCreateEdgeFail,
				logging.String(commandSpecLogFieldFrom, fromNodeID),
				logging.String(commandSpecLogFieldTo, targetNodeID),
				logging.String(commandSpecLogFieldType, edgeType),
				logging.Error(err))
		}
	}
}

func buildCommandSpecCypherQuery(filter CommandSpecFilter) provider.Query {
	whereClauses := []string{}
	params := map[string]any{}

	if filter.TargetKind != emptyValue {
		whereClauses = append(whereClauses, "cmd.target_kind = $"+commandSpecQueryParamTargetKind)
		params[commandSpecQueryParamTargetKind] = filter.TargetKind
	}
	if filter.OperationType != emptyValue {
		whereClauses = append(whereClauses, "cmd.operation_type = $"+commandSpecQueryParamOperation)
		params[commandSpecQueryParamOperation] = filter.OperationType
	}
	if filter.Name != emptyValue {
		whereClauses = append(whereClauses, "cmd.name CONTAINS $"+commandSpecQueryParamName)
		params[commandSpecQueryParamName] = filter.Name
	}

	queryStr := "MATCH (cmd:CommandSpec)"
	if len(whereClauses) > 0 {
		queryStr += " WHERE " + strings.Join(whereClauses, " AND ")
	}
	queryStr += " RETURN " + commandSpecQueryReturnAliasCmd

	return provider.Query{
		Language: provider.QueryLanguageCypher,
		Query:    queryStr,
		Params:   params,
	}
}

func commandSpecInfoFromProperties(props map[string]any) *CommandSpecInfo {
	return &CommandSpecInfo{
		Name:          objects.GetString(props, commandSpecPropertyName),
		Type:          objects.GetString(props, commandSpecPropertyType),
		OperationType: objects.GetString(props, commandSpecFieldOperationType),
		TargetKind:    objects.GetString(props, commandSpecPropertyTargetKind),
	}
}

func commandSpecInfoFromRow(row map[string]any) (*CommandSpecInfo, bool) {
	cmdValue, ok := row[commandSpecQueryReturnAliasCmd]
	if !ok {
		return nil, false
	}
	switch v := cmdValue.(type) {
	case *provider.Node:
		if v == nil {
			return nil, false
		}
		return commandSpecInfoFromProperties(v.Properties), true
	case map[string]any:
		return commandSpecInfoFromProperties(v), true
	default:
		return nil, false
	}
}

// QueryCommandSpecs queries the graph for command specs matching criteria
func QueryCommandSpecs(ctx context.Context, conn provider.GraphConnection, filter CommandSpecFilter) ([]*CommandSpecInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, errfmt.Errorf("graph connection not provided")
	}

	result, err := conn.ExecuteQuery(ctx, buildCommandSpecCypherQuery(filter))
	if err != nil {
		return nil, errfmt.Newf("failed to execute query").Wrap(err)
	}

	specs := []*CommandSpecInfo{}
	if result == nil {
		return specs, nil
	}

	if len(result.Nodes) > 0 {
		for _, node := range result.Nodes {
			specs = append(specs, commandSpecInfoFromProperties(node.Properties))
		}
		return specs, nil
	}

	for _, row := range result.Rows {
		if info, ok := commandSpecInfoFromRow(row); ok {
			specs = append(specs, info)
		}
	}
	return specs, nil
}

// CommandSpecFilter filters command specs for queries
type CommandSpecFilter struct {
	TargetKind    string
	OperationType string
	Name          string
}
