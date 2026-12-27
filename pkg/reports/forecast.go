// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package reports

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/strutil"
)

// ForecastPeriod identifies the time bucket size used for historical throughput sampling.
type ForecastPeriod string

const (
	// ForecastPeriodDay buckets completions per UTC calendar day (1 day).
	ForecastPeriodDay ForecastPeriod = "day"
	// ForecastPeriodWeek buckets completions per ISO week starting Monday UTC (7 days).
	ForecastPeriodWeek ForecastPeriod = "week"
	// ForecastPeriodSprint buckets completions per 14-day window starting from the earliest week Monday UTC.
	ForecastPeriodSprint ForecastPeriod = "sprint"
)

// ForecastUnit identifies the kernel object kind counted for throughput sampling.
type ForecastUnit string

const (
	// ForecastUnitBacklogItem counts completed backlog_item objects.
	ForecastUnitBacklogItem ForecastUnit = "backlog_item"
	// ForecastUnitPlan counts completed priority_plan objects.
	ForecastUnitPlan ForecastUnit = "plan"
)

// Default forecast parameters.
const (
	DefaultForecastSimulations = 10000
	DefaultForecastSeed        = int64(42)
	DefaultForecastGrowth      = 1.0
	DefaultForecastMinSamples  = 5
	DefaultForecastPeriod      = ForecastPeriodWeek
	DefaultForecastUnit        = ForecastUnitBacklogItem

	maxSimulationPeriods = 1_000_000
	pcgStreamMix         = uint64(0x9e3779b97f4a7c15)
)

// ParseForecastPeriod parses and normalizes a forecast period flag value.
func ParseForecastPeriod(raw string) (ForecastPeriod, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ForecastPeriodWeek), "weeks":
		return ForecastPeriodWeek, nil
	case string(ForecastPeriodDay), "days":
		return ForecastPeriodDay, nil
	case string(ForecastPeriodSprint), "sprints":
		return ForecastPeriodSprint, nil
	default:
		return "", fmt.Errorf("invalid period %q (must be day, week, or sprint)", raw)
	}
}

// PeriodDays returns the number of calendar days represented by a ForecastPeriod.
func PeriodDays(p ForecastPeriod) int {
	switch p {
	case ForecastPeriodDay:
		return 1
	case ForecastPeriodSprint:
		return 14
	default:
		return 7
	}
}

// PeriodPlural returns the plural display label for a ForecastPeriod.
func PeriodPlural(p ForecastPeriod, count int) string {
	base := string(p)
	if base == "" {
		base = string(ForecastPeriodWeek)
	}
	return strutil.Pluralize(base, count)
}

// ParseForecastUnit parses and normalizes a forecast unit flag value.
func ParseForecastUnit(raw string) (ForecastUnit, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ForecastUnitBacklogItem), "bli", "item", "work_item":
		return ForecastUnitBacklogItem, nil
	case string(ForecastUnitPlan), "priority_plan":
		return ForecastUnitPlan, nil
	default:
		return "", fmt.Errorf("invalid unit %q (must be backlog_item or plan)", raw)
	}
}

// ForecastConfig holds inputs for a deterministic Monte Carlo delivery forecast.
type ForecastConfig struct {
	Remaining   int
	Growth      float64
	Period      ForecastPeriod
	Unit        ForecastUnit
	Simulations int
	Seed        int64
	MinSamples  int
	StartDate   time.Time
	ScopeSource string
	DataSource  string
}

// SampleStats summarizes the historical throughput sample distribution.
type SampleStats struct {
	Count  int     `json:"count" yaml:"count"`
	Mean   float64 `json:"mean" yaml:"mean"`
	Median float64 `json:"median" yaml:"median"`
	StdDev float64 `json:"stddev" yaml:"stddev"`
	CV     float64 `json:"cv" yaml:"cv"`
	Min    int     `json:"min" yaml:"min"`
	Max    int     `json:"max" yaml:"max"`
}

// ForecastResult holds the deterministic Monte Carlo delivery forecast output.
type ForecastResult struct {
	ScopeSource       string         `json:"scope_source" yaml:"scope_source"`
	DataSource        string         `json:"data_source" yaml:"data_source"`
	Unit              ForecastUnit   `json:"unit" yaml:"unit"`
	Period            ForecastPeriod `json:"period" yaml:"period"`
	RemainingRaw      int            `json:"remaining_raw" yaml:"remaining_raw"`
	GrowthFactor      float64        `json:"growth_factor" yaml:"growth_factor"`
	RemainingAdjusted int            `json:"remaining_adjusted" yaml:"remaining_adjusted"`
	Simulations       int            `json:"simulations" yaml:"simulations"`
	Seed              int64          `json:"seed" yaml:"seed"`
	P50Periods        int            `json:"p50_periods" yaml:"p50_periods"`
	P85Periods        int            `json:"p85_periods" yaml:"p85_periods"`
	P95Periods        int            `json:"p95_periods" yaml:"p95_periods"`
	P50Date           string         `json:"p50_date,omitempty" yaml:"p50_date,omitempty"`
	P85Date           string         `json:"p85_date,omitempty" yaml:"p85_date,omitempty"`
	P95Date           string         `json:"p95_date,omitempty" yaml:"p95_date,omitempty"`
	Samples           SampleStats    `json:"samples" yaml:"samples"`
	MinSamples        int            `json:"min_samples" yaml:"min_samples"`
	Provisional       bool           `json:"provisional" yaml:"provisional"`
	ProvisionalReason string         `json:"provisional_reason,omitempty" yaml:"provisional_reason,omitempty"`
}

func validateForecastInputs(cfg *ForecastConfig, samples []int) error {
	if cfg.Remaining < 0 {
		return fmt.Errorf("remaining count must be >= 0 (got %d)", cfg.Remaining)
	}
	if cfg.Growth <= 0 || math.IsNaN(cfg.Growth) || math.IsInf(cfg.Growth, 0) {
		return fmt.Errorf("growth factor must be > 0 (got %v)", cfg.Growth)
	}
	if cfg.Simulations <= 0 {
		return fmt.Errorf("simulations must be > 0 (got %d)", cfg.Simulations)
	}
	if cfg.MinSamples <= 0 {
		return fmt.Errorf("min-samples must be >= 1 (got %d)", cfg.MinSamples)
	}
	if cfg.Period == "" {
		cfg.Period = DefaultForecastPeriod
	}
	if cfg.Unit == "" {
		cfg.Unit = DefaultForecastUnit
	}
	if len(samples) == 0 {
		return errors.New("no throughput history samples available; complete some work items or supply --csv <path>")
	}

	positiveCount := 0
	for i, s := range samples {
		if s < 0 {
			return fmt.Errorf("throughput sample at index %d is negative (%d); all samples must be >= 0", i, s)
		}
		if s > 0 {
			positiveCount++
		}
	}
	if positiveCount == 0 {
		return errors.New("all historical throughput samples are zero; cannot forecast completion without positive throughput")
	}
	return nil
}

func simulateForecastDurations(adjusted int, cfg ForecastConfig, samples []int) ([]int, error) {
	// Deterministic PCG PRNG seeded from cfg.Seed.
	s1 := uint64(cfg.Seed) //nolint:gosec // intentional deterministic bit-pattern seed conversion
	s2 := s1 ^ pcgStreamMix
	rng := rand.New(rand.NewPCG(s1, s2)) //nolint:gosec // deterministic Monte Carlo simulation requires seeded PRNG

	durations := make([]int, cfg.Simulations)
	nSamples := len(samples)
	for i := 0; i < cfg.Simulations; i++ {
		rem := adjusted
		periods := 0
		for rem > 0 {
			rem -= samples[rng.IntN(nSamples)]
			periods++
			if periods >= maxSimulationPeriods {
				return nil, fmt.Errorf("simulation exceeded %d periods without converging", maxSimulationPeriods)
			}
		}
		durations[i] = periods
	}
	sort.Ints(durations)
	return durations, nil
}

// RunMonteCarloForecast runs a deterministic Monte Carlo throughput simulation
// over historical per-period completion counts.
func RunMonteCarloForecast(cfg ForecastConfig, samples []int) (ForecastResult, error) {
	if err := validateForecastInputs(&cfg, samples); err != nil {
		return ForecastResult{}, err
	}

	stats := ComputeSampleStats(samples)
	adjusted := scaleRemaining(cfg.Remaining, cfg.Growth)
	provisional := stats.Count < cfg.MinSamples
	provisionalReason := ""
	if provisional {
		provisionalReason = fmt.Sprintf("sample count (%d) is below minimum threshold (%d)", stats.Count, cfg.MinSamples)
	}

	res := ForecastResult{
		ScopeSource:       cfg.ScopeSource,
		DataSource:        cfg.DataSource,
		Unit:              cfg.Unit,
		Period:            cfg.Period,
		RemainingRaw:      cfg.Remaining,
		GrowthFactor:      cfg.Growth,
		RemainingAdjusted: adjusted,
		Simulations:       cfg.Simulations,
		Seed:              cfg.Seed,
		Samples:           stats,
		MinSamples:        cfg.MinSamples,
		Provisional:       provisional,
		ProvisionalReason: provisionalReason,
	}

	if adjusted == 0 {
		if !cfg.StartDate.IsZero() {
			dateStr := cfg.StartDate.UTC().Format("2006-01-02")
			res.P50Date = dateStr
			res.P85Date = dateStr
			res.P95Date = dateStr
		}
		return res, nil
	}

	durations, err := simulateForecastDurations(adjusted, cfg, samples)
	if err != nil {
		return ForecastResult{}, err
	}
	res.P50Periods = nearestRankPercentile(durations, 50)
	res.P85Periods = nearestRankPercentile(durations, 85)
	res.P95Periods = nearestRankPercentile(durations, 95)

	if !cfg.StartDate.IsZero() {
		days := PeriodDays(cfg.Period)
		base := cfg.StartDate.UTC()
		res.P50Date = base.AddDate(0, 0, res.P50Periods*days).Format("2006-01-02")
		res.P85Date = base.AddDate(0, 0, res.P85Periods*days).Format("2006-01-02")
		res.P95Date = base.AddDate(0, 0, res.P95Periods*days).Format("2006-01-02")
	}

	return res, nil
}

func scaleRemaining(remaining int, growth float64) int {
	if remaining <= 0 {
		return 0
	}
	return int(math.Ceil(float64(remaining) * growth))
}

func nearestRankPercentile(sorted []int, pct float64) int {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil((pct/100.0)*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// ComputeSampleStats calculates count, mean, median, sample stddev, CV, min, and max.
func ComputeSampleStats(samples []int) SampleStats {
	n := len(samples)
	if n == 0 {
		return SampleStats{}
	}

	sorted := make([]int, n)
	copy(sorted, samples)
	sort.Ints(sorted)

	sum := 0.0
	for _, v := range sorted {
		sum += float64(v)
	}
	mean := sum / float64(n)

	var median float64
	if n%2 == 1 {
		median = float64(sorted[n/2])
	} else {
		median = float64(sorted[n/2-1]+sorted[n/2]) / 2.0
	}

	var stddev float64
	if n > 1 {
		var sqDiff float64
		for _, v := range sorted {
			d := float64(v) - mean
			sqDiff += d * d
		}
		stddev = math.Sqrt(sqDiff / float64(n-1))
	}

	cv := 0.0
	if mean > 0 {
		cv = stddev / mean
	}

	return SampleStats{
		Count:  n,
		Mean:   round4(mean),
		Median: round4(median),
		StdDev: round4(stddev),
		CV:     round4(cv),
		Min:    sorted[0],
		Max:    sorted[n-1],
	}
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

// ParseThroughputCSV parses historical throughput counts from a CSV stream.
// Accepts single-column counts ("count") or two-column "period,count" rows,
// with an optional header row. Blank lines and '#' comment lines are ignored.
func ParseThroughputCSV(r io.Reader) ([]int, error) {
	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	reader.Comment = '#'

	var samples []int
	dataRowSeen := false
	lineNum := 0

	for {
		rec, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse throughput CSV: %w", err)
		}
		lineNum++

		// Skip blank records.
		nonEmpty := false
		for _, field := range rec {
			if strings.TrimSpace(field) != "" {
				nonEmpty = true
				break
			}
		}
		if !nonEmpty {
			continue
		}

		var rawVal string
		switch len(rec) {
		case 1:
			rawVal = strings.TrimSpace(rec[0])
		case 2:
			rawVal = strings.TrimSpace(rec[1])
		default:
			return nil, fmt.Errorf("CSV row %d: expected 1 or 2 columns (count or period,count), got %d", lineNum, len(rec))
		}

		val, parseErr := strconv.Atoi(rawVal)
		if parseErr != nil {
			// Allow a header row as the first non-empty record if it looks like a label.
			if !dataRowSeen && isLikelyHeader(rawVal) {
				dataRowSeen = true
				continue
			}
			return nil, fmt.Errorf("CSV row %d: invalid integer throughput %q", lineNum, rawVal)
		}
		if val < 0 {
			return nil, fmt.Errorf("CSV row %d: throughput count must be >= 0 (got %d)", lineNum, val)
		}
		dataRowSeen = true
		samples = append(samples, val)
	}

	if len(samples) == 0 {
		return nil, errors.New("CSV contained no throughput samples")
	}
	return samples, nil
}

func isLikelyHeader(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

// BucketCompletionTimes groups completion timestamps into contiguous per-period
// counts from the earliest completion period through the latest completion period
// (inclusive), filling empty intermediate periods with 0.
func BucketCompletionTimes(times []time.Time, period ForecastPeriod) []int {
	if len(times) == 0 {
		return nil
	}

	normalized := make([]time.Time, len(times))
	for i, ts := range times {
		normalized[i] = ts.UTC()
	}
	sort.Slice(normalized, func(i, j int) bool {
		return normalized[i].Before(normalized[j])
	})

	startOrigin := periodOrigin(normalized[0], period)
	daysPerPeriod := PeriodDays(period)

	maxIdx := 0
	counts := make(map[int]int)
	for _, ts := range normalized {
		bucketOrigin := periodOrigin(ts, period)
		days := int(bucketOrigin.Sub(startOrigin).Hours() / 24)
		idx := days / daysPerPeriod
		if idx < 0 {
			idx = 0
		}
		counts[idx]++
		if idx > maxIdx {
			maxIdx = idx
		}
	}

	var samples []int
	for idx := 0; idx <= maxIdx; idx++ {
		samples = append(samples, counts[idx])
	}
	return samples
}

func periodOrigin(ts time.Time, period ForecastPeriod) time.Time {
	u := ts.UTC()
	dayStart := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	if period == ForecastPeriodDay {
		return dayStart
	}
	// Shift to Monday of the ISO week (Monday=0 .. Sunday=6).
	offset := (int(dayStart.Weekday()) + 6) % 7
	return dayStart.AddDate(0, 0, -offset)
}

// FormatForecastText renders a human-readable table/text forecast report.
func FormatForecastText(res ForecastResult) string {
	var buf strings.Builder

	buf.WriteString("\nDelivery Forecast (Monte Carlo)\n")
	buf.WriteString("===============================\n\n")

	if res.Provisional {
		fmt.Fprintf(&buf, "WARNING: PROVISIONAL FORECAST (%s)\n\n", res.ProvisionalReason)
	}

	if res.ScopeSource != "" {
		fmt.Fprintf(&buf, "Scope:         %s\n", res.ScopeSource)
	}
	if res.DataSource != "" {
		fmt.Fprintf(&buf, "History:       %s\n", res.DataSource)
	}
	fmt.Fprintf(&buf, "Period:        %s (%d days)\n", res.Period, PeriodDays(res.Period))
	if res.GrowthFactor != 1.0 {
		fmt.Fprintf(&buf, "Remaining:     %d raw x %.2f growth = %d adjusted\n", res.RemainingRaw, res.GrowthFactor, res.RemainingAdjusted)
	} else {
		fmt.Fprintf(&buf, "Remaining:     %d\n", res.RemainingAdjusted)
	}
	fmt.Fprintf(&buf, "Simulations:   %d (seed=%d)\n\n", res.Simulations, res.Seed)

	buf.WriteString("Forecast Percentiles:\n")
	buf.WriteString("---------------------\n")
	writePercentileLine(&buf, "P50 (50%)", res.P50Periods, res.Period, res.P50Date)
	writePercentileLine(&buf, "P85 (85%)", res.P85Periods, res.Period, res.P85Date)
	writePercentileLine(&buf, "P95 (95%)", res.P95Periods, res.Period, res.P95Date)
	buf.WriteString("\n")

	buf.WriteString("Throughput Sample Statistics:\n")
	buf.WriteString("-----------------------------\n")
	fmt.Fprintf(&buf, "  Count:       %d %s (min-samples=%d)\n", res.Samples.Count, PeriodPlural(res.Period, res.Samples.Count), res.MinSamples)
	fmt.Fprintf(&buf, "  Mean:        %.2f / %s\n", res.Samples.Mean, res.Period)
	fmt.Fprintf(&buf, "  Median:      %.2f / %s\n", res.Samples.Median, res.Period)
	fmt.Fprintf(&buf, "  StdDev:      %.2f\n", res.Samples.StdDev)
	fmt.Fprintf(&buf, "  CV:          %.2f\n", res.Samples.CV)
	fmt.Fprintf(&buf, "  Range:       %d..%d\n", res.Samples.Min, res.Samples.Max)
	fmt.Fprintf(&buf, "  Provisional: %t\n", res.Provisional)

	return buf.String()
}

func writePercentileLine(buf *strings.Builder, label string, periods int, period ForecastPeriod, dateStr string) {
	if dateStr != "" {
		fmt.Fprintf(buf, "  %-10s %d %s  (projected: %s)\n", label+":", periods, PeriodPlural(period, periods), dateStr)
		return
	}
	fmt.Fprintf(buf, "  %-10s %d %s\n", label+":", periods, PeriodPlural(period, periods))
}
