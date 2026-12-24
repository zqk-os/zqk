package gotestparse

import (
	"bufio"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	statusPass             = "PASS"
	statusFail             = "FAIL"
	statusSkip             = "SKIP"
	goDurationSuffix       = "s"
	goBoundaryTestPrefix   = "---"
	goBoundaryPackageOK    = "ok"
	goFailureJoinSeparator = "\n"
	errParseOutputFmt      = "failed to parse test output: %w"
	scannerInitBufSize     = 64 * 1024
	scannerMaxBufSize      = 4 * 1024 * 1024
)

var (
	passPattern        = regexp.MustCompile(`^--- PASS:\s+(\S+)\s+\(([0-9.]+)s\)`)
	failPattern        = regexp.MustCompile(`^--- FAIL:\s+(\S+)`)
	skipPattern        = regexp.MustCompile(`^--- SKIP:\s+(\S+)`)
	runPattern         = regexp.MustCompile(`^=== RUN\s+(\S+)`)
	packagePassPattern = regexp.MustCompile(`^ok\s+(\S+)\s+([0-9.]+)s`)
	foundRacePattern   = regexp.MustCompile(`Found (\d+) data race\(s\)`)
)

// DataRaceIncident captures a data race event reported by the Go race detector.
type DataRaceIncident struct {
	TestName    string `json:"test_name,omitempty"`
	PackagePath string `json:"package_path,omitempty"`
	Description string `json:"description"`
	Details     string `json:"details"`
}

// TestResult represents the result of a test run.
type TestResult struct {
	PackagePath string
	TestName    string
	Status      string // "PASS", "FAIL", "SKIP"
	Duration    time.Duration
	Error       string
	HasDataRace bool
}

// TestRunSummary represents a summary of a test run.
type TestRunSummary struct {
	TotalTests        int
	PassedCount       int
	FailedCount       int
	SkippedCount      int
	Duration          time.Duration
	FailedTestList    []TestResult
	PassedTestList    []TestResult
	SkippedTestList   []TestResult
	HasDataRace       bool
	DataRaceCount     int
	DataRaceIncidents []DataRaceIncident
}

type testOutputParser struct {
	summary        *TestRunSummary
	currentTest    *TestResult
	inFailureBlock bool
	failureLines   []string
	activeTestName string
	inRaceBlock    bool
	raceLines      []string
}

// ParseGoTestOutput parses go test output and extracts test results.
func ParseGoTestOutput(output string) (*TestRunSummary, error) {
	p := &testOutputParser{
		summary: &TestRunSummary{
			FailedTestList:  []TestResult{},
			PassedTestList:  []TestResult{},
			SkippedTestList: []TestResult{},
		},
	}

	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, scannerInitBufSize), scannerMaxBufSize)

	for scanner.Scan() {
		p.processLine(scanner.Text())
	}

	p.finalize()

	if err := scanner.Err(); err != nil {
		return nil, errfmt.Errorf(errParseOutputFmt, err)
	}

	// Non-verbose `go test` often omits --- PASS lines and only prints `ok  <import>  0.05s` or `(cached)`.
	// Those lines were used for duration above but did not increment per-test counts — synthesize package-level
	// counts so scheduler test_summary / chat snippets are not all zeros on green runs.
	if p.summary.TotalTests == 0 {
		applyPackageResultLineFallback(p.summary, output)
	}

	return p.summary, nil
}

func (p *testOutputParser) processLine(line string) {
	if match := packagePassPattern.FindStringSubmatch(line); match != nil {
		if duration, err := time.ParseDuration(match[2] + goDurationSuffix); err == nil {
			p.summary.Duration += duration
		}
	}

	if match := runPattern.FindStringSubmatch(line); match != nil {
		p.activeTestName = match[1]
	}

	if foundRacePattern.FindStringSubmatch(line) != nil {
		p.summary.HasDataRace = true
	}

	p.processRaceLine(line)
	p.processTestOutcomeLine(line)
}

func (p *testOutputParser) processRaceLine(line string) {
	if strings.Contains(line, "WARNING: DATA RACE") {
		p.inRaceBlock = true
		p.summary.HasDataRace = true
		p.raceLines = []string{line}
		return
	}
	if !p.inRaceBlock {
		return
	}
	p.raceLines = append(p.raceLines, line)
	if strings.TrimSpace(line) == "==================" && len(p.raceLines) > 2 {
		p.recordRaceIncident(true)
		p.inRaceBlock = false
		p.raceLines = nil
	}
}

func (p *testOutputParser) recordRaceIncident(backfillFailed bool) {
	incident := DataRaceIncident{
		TestName:    p.activeTestName,
		Description: "WARNING: DATA RACE",
		Details:     strings.Join(p.raceLines, "\n"),
	}
	p.summary.DataRaceIncidents = append(p.summary.DataRaceIncidents, incident)
	p.summary.DataRaceCount++
	if p.currentTest != nil {
		p.currentTest.HasDataRace = true
		return
	}
	if !backfillFailed {
		return
	}
	for i := range p.summary.FailedTestList {
		if p.summary.FailedTestList[i].TestName == p.activeTestName {
			p.summary.FailedTestList[i].HasDataRace = true
		}
	}
}

func (p *testOutputParser) processTestOutcomeLine(line string) {
	if match := failPattern.FindStringSubmatch(line); match != nil {
		p.recordFailure(match[1])
		return
	}
	if match := passPattern.FindStringSubmatch(line); match != nil {
		p.recordPass(match[1], match[2])
		return
	}
	if match := skipPattern.FindStringSubmatch(line); match != nil {
		p.recordSkip(match[1])
		return
	}
	if p.inFailureBlock && p.currentTest != nil {
		p.appendFailureLine(line)
	}
}

func (p *testOutputParser) recordFailure(testName string) {
	pkg, test := splitPackageAndTest(testName)
	hasRace := false
	for _, inc := range p.summary.DataRaceIncidents {
		if inc.TestName == test || inc.TestName == testName {
			hasRace = true
			break
		}
	}
	p.currentTest = &TestResult{
		PackagePath: pkg,
		TestName:    test,
		Status:      statusFail,
		HasDataRace: hasRace,
	}
	p.inFailureBlock = true
	p.failureLines = []string{}

	p.summary.FailedTestList = append(p.summary.FailedTestList, *p.currentTest)
	p.summary.TotalTests++
	p.summary.FailedCount++
}

func (p *testOutputParser) recordPass(testName, rawSeconds string) {
	duration, err := time.ParseDuration(rawSeconds + goDurationSuffix)
	if err != nil {
		duration = 0
	}
	pkg, test := splitPackageAndTest(testName)
	p.summary.PassedTestList = append(p.summary.PassedTestList, TestResult{
		PackagePath: pkg,
		TestName:    test,
		Status:      statusPass,
		Duration:    duration,
	})
	p.summary.TotalTests++
	p.summary.PassedCount++
	p.inFailureBlock = false
}

func (p *testOutputParser) recordSkip(testName string) {
	pkg, test := splitPackageAndTest(testName)
	p.summary.SkippedTestList = append(p.summary.SkippedTestList, TestResult{
		PackagePath: pkg,
		TestName:    test,
		Status:      statusSkip,
	})
	p.summary.TotalTests++
	p.summary.SkippedCount++
	p.inFailureBlock = false
}

func (p *testOutputParser) appendFailureLine(line string) {
	p.failureLines = append(p.failureLines, line)
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, goBoundaryTestPrefix) ||
		strings.HasPrefix(trimmed, goBoundaryPackageOK) ||
		strings.HasPrefix(trimmed, statusFail) {
		p.flushFailureLines()
		p.inFailureBlock = false
	}
}

func (p *testOutputParser) flushFailureLines() {
	if len(p.summary.FailedTestList) > 0 {
		lastIdx := len(p.summary.FailedTestList) - 1
		p.summary.FailedTestList[lastIdx].Error = strings.Join(p.failureLines, goFailureJoinSeparator)
	}
}

func (p *testOutputParser) finalize() {
	if p.inRaceBlock && len(p.raceLines) > 0 {
		p.recordRaceIncident(false)
	}
	if p.inFailureBlock && len(p.failureLines) > 0 {
		p.flushFailureLines()
	}
}

func splitPackageAndTest(testName string) (pkg, test string) {
	parts := strings.Split(testName, ".")
	if len(parts) < 2 {
		return "", testName
	}
	return strings.Join(parts[:len(parts)-1], "."), parts[len(parts)-1]
}

// rePackageResultOK matches `ok  	import/path	0.05s` or `...	(cached)` (non-verbose package pass).
// rePackageResultFAIL matches final `FAIL	import/path	0.05s` when there was no --- FAIL line.
var (
	rePackageResultOK   = regexp.MustCompile(`^\s*ok\s+(\S+)\s+`)
	rePackageResultFAIL = regexp.MustCompile(`^\s*FAIL\s+(\S+)\s+`)
)

func applyPackageResultLineFallback(summary *TestRunSummary, output string) {
	if summary == nil {
		return
	}
	for _, line := range strings.Split(output, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "--- ") {
			continue
		}
		if rePackageResultOK.MatchString(s) {
			summary.TotalTests++
			summary.PassedCount++
			continue
		}
		if rePackageResultFAIL.MatchString(s) {
			summary.TotalTests++
			summary.FailedCount++
		}
	}
}

// GetFailedTestNames returns a list of failed test names in format "package.TestName"
func (s *TestRunSummary) GetFailedTestNames() []string {
	names := make([]string, 0, len(s.FailedTestList))
	for _, test := range s.FailedTestList {
		fullName := test.TestName
		if test.PackagePath != "" {
			fullName = fmt.Sprintf("%s.%s", test.PackagePath, test.TestName)
		}
		names = append(names, fullName)
	}
	return names
}

// GetFailedTestsByPackage groups failed tests by package.
func (s *TestRunSummary) GetFailedTestsByPackage() map[string][]TestResult {
	byPackage := make(map[string][]TestResult)
	for _, test := range s.FailedTestList {
		byPackage[test.PackagePath] = append(byPackage[test.PackagePath], test)
	}
	return byPackage
}
