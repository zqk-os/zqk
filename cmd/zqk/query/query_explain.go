package query

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/traversal"
)

// OperatorActual projects one physical-plan operator for explain-analyze.
// Rows and ElapsedMs are pointers so missing attribution omits fields (no zero fabrication).
type OperatorActual struct {
	OpType    string   `json:"op_type" yaml:"op_type"`
	ID        string   `json:"id" yaml:"id"`
	Rows      *int     `json:"rows,omitempty" yaml:"rows,omitempty"`
	RowsIn    *int     `json:"rows_in,omitempty" yaml:"rows_in,omitempty"`
	ElapsedMs *float64 `json:"elapsed_ms,omitempty" yaml:"elapsed_ms,omitempty"`
}

// ExplainAnalyzeReport projects a PhysicalPlan with runtime execution stats.
type ExplainAnalyzeReport struct {
	Plan         *traversal.PhysicalPlan `json:"plan" yaml:"plan"`
	RowsReturned int                     `json:"rows_returned" yaml:"rows_returned"`
	ElapsedMs    float64                 `json:"elapsed_ms" yaml:"elapsed_ms"`
	Operators    []OperatorActual        `json:"operators,omitempty" yaml:"operators,omitempty"`
}

// newExplainAnalyzeReport builds a report with per-operator entries.
// SeedOperator rows use executor seed inspection / candidate metrics when
// recorded; otherwise omit. SeedOperator elapsed_ms uses measured seed
// selection time when recorded; otherwise omit. Filter rows use residual
// WHERE binding counts when recorded; otherwise omit. Project rows use
// projection output counts when recorded; otherwise omit. EdgeExpand rows
// use expansion output counts when recorded; otherwise omit. Other operators
// omit numeric actuals (no fabrication when unavailable).
func newExplainAnalyzeReport(plan *traversal.PhysicalPlan, rows int, elapsedMs float64) *ExplainAnalyzeReport {
	return &ExplainAnalyzeReport{
		Plan:         plan,
		RowsReturned: rows,
		ElapsedMs:    elapsedMs,
		Operators:    collectOperatorActuals(plan, rows, elapsedMs),
	}
}

func planHasEdgeExpandScan(plan *traversal.PhysicalPlan) bool {
	scan := traversal.PlanScanRoot(plan)
	return scan != nil && scan.Type == traversal.OpEdgeExpand
}

func unwrapUnaryRoot(op *traversal.PhysicalOperator, kinds ...traversal.OperatorType) *traversal.PhysicalOperator {
	if op == nil {
		return nil
	}
	for _, kind := range kinds {
		if op.Type == kind && len(op.Children) > 0 && op.Children[0] != nil {
			return op.Children[0]
		}
	}
	return op
}

// attributionRoot returns the operator under Limit/Sort/Distinct wrappers so Project/Filter
// remain instrumentable when LIMIT/OFFSET, ORDER BY, or DISTINCT wraps the plan.
func attributionRoot(plan *traversal.PhysicalPlan) *traversal.PhysicalOperator {
	if plan == nil || plan.Root == nil {
		return nil
	}
	root := unwrapUnaryRoot(plan.Root, traversal.OpLimit)
	root = unwrapUnaryRoot(root, traversal.OpSort)
	return unwrapUnaryRoot(root, traversal.OpDistinct)
}

func instrumentableDistinct(plan *traversal.PhysicalPlan, op *traversal.PhysicalOperator) bool {
	if plan == nil || op == nil || op.Type != traversal.OpDistinct {
		return false
	}
	if op == plan.Root {
		return true
	}
	root := unwrapUnaryRoot(plan.Root, traversal.OpLimit)
	root = unwrapUnaryRoot(root, traversal.OpSort)
	return root == op
}

func instrumentableSort(plan *traversal.PhysicalPlan, op *traversal.PhysicalOperator) bool {
	if plan == nil || op == nil || op.Type != traversal.OpSort {
		return false
	}
	if op == plan.Root {
		return true
	}
	return plan.Root != nil && plan.Root.Type == traversal.OpLimit && len(plan.Root.Children) > 0 && plan.Root.Children[0] == op
}

// instrumentableNonSeed reports whether op is an EdgeExpand, Filter, Project,
// Sort, or Limit whose measured output is attributable from recorded metrics.
func instrumentableNonSeed(plan *traversal.PhysicalPlan, op *traversal.PhysicalOperator) bool {
	if plan == nil || op == nil {
		return false
	}
	if op.Type == traversal.OpLimit && op == plan.Root {
		return true
	}
	if instrumentableSort(plan, op) {
		return true
	}
	if instrumentableDistinct(plan, op) {
		return true
	}
	root := attributionRoot(plan)
	if op.Type == traversal.OpProject && op == root {
		return true
	}
	if op.Type == traversal.OpFilter {
		if op == root {
			return true
		}
		if root != nil && root.Type == traversal.OpProject && len(root.Children) > 0 && root.Children[0] == op {
			return true
		}
	}
	if op.Type == traversal.OpEdgeExpand {
		if op == plan.Root || op == root {
			return true
		}
		scan := traversal.PlanScanRoot(plan)
		return scan == op
	}
	return false
}

// seedOperatorRows picks measured seed rows from executor metrics when set,
// preferring candidates for EdgeExpand-rooted plans. Callers must omit
// SeedOperator actuals when SeedMetricsSet is false.
func seedOperatorRows(plan *traversal.PhysicalPlan, rootRows int) int {
	if plan == nil || !plan.SeedMetricsSet {
		return rootRows
	}
	if planHasEdgeExpandScan(plan) {
		return plan.SeedCandidates
	}
	return plan.SeedInspections
}

// collectOperatorActuals walks the physical plan in preorder and emits operator
// entries (type + stable path id). Measured rows/elapsed attach to the
// SeedOperator, residual Filter (binding output rows plus measured input rows),
// Project roots when projection output counts were recorded, and EdgeExpand
// when expansion output was recorded.
func collectOperatorActuals(plan *traversal.PhysicalPlan, rows int, elapsedMs float64) []OperatorActual {
	if plan == nil || plan.Root == nil {
		return nil
	}
	seed := traversal.SeedOperator(plan)
	out := make([]OperatorActual, 0, 8)
	var walk func(op *traversal.PhysicalOperator, id string)
	walk = func(op *traversal.PhysicalOperator, id string) {
		if op == nil {
			return
		}
		actual := OperatorActual{
			OpType: string(op.Type),
			ID:     id,
		}
		isSeed := seed != nil && op == seed
		isProject := op.Type == traversal.OpProject && instrumentableNonSeed(plan, op)
		isFilter := op.Type == traversal.OpFilter && instrumentableNonSeed(plan, op)
		isEdgeExpand := op.Type == traversal.OpEdgeExpand && instrumentableNonSeed(plan, op)
		isSort := op.Type == traversal.OpSort && instrumentableNonSeed(plan, op)
		isLimit := op.Type == traversal.OpLimit && instrumentableNonSeed(plan, op)
		isDistinct := op.Type == traversal.OpDistinct && instrumentableNonSeed(plan, op)
		seedAttributable := isSeed && plan.SeedMetricsSet
		filterAttributable := isFilter && plan.FilterMetricsSet
		projectAttributable := isProject && plan.ProjectMetricsSet
		expandAttributable := isEdgeExpand && plan.ExpandMetricsSet
		sortAttributable := isSort && plan.SortMetricsSet
		limitAttributable := isLimit && plan.LimitMetricsSet
		distinctAttributable := isDistinct && plan.DistinctMetricsSet
		if seedAttributable || projectAttributable || filterAttributable || expandAttributable || sortAttributable || limitAttributable || distinctAttributable {
			r := rows
			e := elapsedMs
			seedElapsedAttributable := seedAttributable && plan.SeedElapsedSet
			if seedAttributable {
				r = seedOperatorRows(plan, rows)
			}
			if seedElapsedAttributable {
				e = plan.SeedElapsedMs
			}
			if filterAttributable {
				r = plan.FilterOutput
				e = plan.FilterElapsedMs
				in := plan.FilterInput
				actual.RowsIn = &in
			}
			if projectAttributable {
				r = plan.ProjectOutput
				e = plan.ProjectElapsedMs
			}
			if expandAttributable {
				r = plan.ExpandOutput
				e = plan.ExpandElapsedMs
			}
			if sortAttributable {
				r = plan.SortOutput
				e = plan.SortElapsedMs
			}
			if limitAttributable {
				r = plan.LimitOutput
				e = plan.LimitElapsedMs
			}
			if distinctAttributable {
				r = plan.DistinctOutput
				e = plan.DistinctElapsedMs
			}
			actual.Rows = &r
			if !seedAttributable || seedElapsedAttributable {
				actual.ElapsedMs = &e
			}
		}
		out = append(out, actual)
		for i, child := range op.Children {
			childID := fmt.Sprintf("%s.%d", id, i)
			walk(child, childID)
		}
	}
	walk(plan.Root, "0")
	return out
}

// writeExplainAnalyze emits plan + runtime stats (JSON by default; yaml when requested).
func writeExplainAnalyze(out io.Writer, plan *traversal.PhysicalPlan, rows int, elapsedMs float64, format string) error {
	if plan == nil {
		return fmt.Errorf("query planning failed: physical plan is nil")
	}
	report := newExplainAnalyzeReport(plan, rows, elapsedMs)
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "table", "json", "plan":
		opType := ""
		if plan.Root != nil {
			opType = string(plan.Root.Type)
		}
		if strings.ToLower(strings.TrimSpace(format)) == "" || strings.ToLower(strings.TrimSpace(format)) == "table" {
			fmt.Fprintf(out, "PhysicalPlanAnalyze: root=%s rows_returned=%d elapsed_ms=%.3f index_seek_used=%t pushdown_done=%t\n",
				opType, rows, elapsedMs, plan.IndexSeekUsed, plan.PushdownDone)
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	case "yaml", "yml":
		data, err := yaml.Marshal(report)
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	default:
		return fmt.Errorf("unsupported --explain-analyze format %q: supported formats are table, json, yaml", format)
	}
}

// writeExplainPlan projects a PhysicalPlan for --explain (JSON by default; yaml when requested).
func writeExplainPlan(out io.Writer, plan *traversal.PhysicalPlan, format string) error {
	if plan == nil {
		return fmt.Errorf("query planning failed: physical plan is nil")
	}
	norm := strings.ToLower(strings.TrimSpace(format))
	if norm == "" || norm == "table" {
		opType := ""
		if plan.Root != nil {
			opType = string(plan.Root.Type)
		}
		fmt.Fprintf(out, "PhysicalPlan: root=%s index_seek_used=%t pushdown_done=%t total_cost=%d\n",
			opType, plan.IndexSeekUsed, plan.PushdownDone, plan.TotalCost)
	}
	switch norm {
	case "", "table", "json", "plan":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(plan)
	case "yaml", "yml":
		data, err := yaml.Marshal(plan)
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	default:
		return fmt.Errorf("unsupported --explain format %q: supported formats are table, json, yaml", format)
	}
}

func validateExplainFlagCombo(explain, analyze, interactive, visualize bool, format string) error {
	if explain && analyze {
		return fmt.Errorf("incompatible flags: --explain cannot be combined with --explain-analyze")
	}
	if !explain && !analyze {
		return nil
	}
	flagName := "--explain"
	if analyze {
		flagName = "--explain-analyze"
	}
	if interactive {
		return fmt.Errorf("incompatible flags: %s cannot be combined with --interactive", flagName)
	}
	if visualize {
		return fmt.Errorf("incompatible flags: %s cannot be combined with --visualize", flagName)
	}
	norm := strings.ToLower(strings.TrimSpace(format))
	if analyze {
		switch norm {
		case "", "table", "json", "yaml", "yml", "plan", "stream", "envelope":
			return nil
		case "visual":
			return fmt.Errorf("incompatible flags: --explain-analyze cannot be combined with --format %s", norm)
		default:
			return fmt.Errorf("unsupported --explain-analyze format %q: supported formats are table, json, yaml", format)
		}
	}
	switch norm {
	case "", "table", "json", "yaml", "yml", "plan", "stream", "envelope":
		return nil
	case "visual":
		return fmt.Errorf("incompatible flags: --explain cannot be combined with --format %s", norm)
	default:
		return fmt.Errorf("unsupported --explain format %q: supported formats are table, json, yaml", format)
	}
}
