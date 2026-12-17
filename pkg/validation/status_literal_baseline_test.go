package validation

// statusLiteralBaseline records how many literals currently write each illegal (kind, status)
// pair, so TestStatusLiterals_matchTheLifecycleOfTheKindTheyAreWrittenWith can refuse new ones
// while the existing debt is paid down.
//
// Every entry is a literal asserting a status its kind's lifecycle does not define. Each fails at
// the storage boundary with a lifecycle error naming the kind, which reads like a defect in the
// code under test rather than a wrong fixture — that is how they accumulated, and why several cost
// real debugging time before the vocabulary was checkable at all.
//
// Two production sites this scan found are fixed: pkg/scheduler/convergence_engine.go created
// priority_plan at "planning" (that is evolution_management's origin; priority_plan's is grooming)
// and persisted it only because the call runs under lifecycle break-glass, and
// cmd/zqk/system/evolve.go created evolution_management at "implemented", which that lifecycle does
// not define, so every cycle record was rejected silently because the create error is discarded.
//
// Counts are a ceiling, not a target: the test fails when a count grows or a new pair appears, and
// logs when a count shrinks so the ceiling can be lowered. Do not add pairs — fix the fixture.
//
// All test-fixture debt and base_metric=completed have been resolved. Only the single production
// Governor-pattern create site (pkg/cliapp/processor.go creating audit_event at "proposed", paired
// with cmd/zqk/system/sign.go) remains baselined here until Governor audit_event lifecycle semantics
// are decided.
var statusLiteralBaseline = map[string]int{
	"audit_event=proposed": 1,
}
