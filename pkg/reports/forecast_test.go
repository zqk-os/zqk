// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package reports

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunMonteCarloForecast_DeterministicSeed(t *testing.T) {
	t.Parallel()

	samples := []int{2, 4, 3, 5, 1, 6, 3, 4}
	cfg := ForecastConfig{
		Remaining:   20,
		Growth:      1.0,
		Period:      ForecastPeriodWeek,
		Unit:        ForecastUnitBacklogItem,
		Simulations: 5000,
		Seed:        42,
		MinSamples:  5,
		StartDate:   time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		ScopeSource: "explicit",
		DataSource:  "csv:test.csv",
	}

	res1, err := RunMonteCarloForecast(cfg, samples)
	require.NoError(t, err)

	res2, err := RunMonteCarloForecast(cfg, samples)
	require.NoError(t, err)

	assert.Equal(t, res1, res2, "identical seed must yield identical forecast results")
	assert.False(t, res1.Provisional)
	assert.LessOrEqual(t, res1.P50Periods, res1.P85Periods)
	assert.LessOrEqual(t, res1.P85Periods, res1.P95Periods)
	assert.Greater(t, res1.P50Periods, 0)
	assert.NotEmpty(t, res1.P50Date)
	assert.NotEmpty(t, res1.P85Date)
	assert.NotEmpty(t, res1.P95Date)
}

func TestRunMonteCarloForecast_GrowthFactorScaling(t *testing.T) {
	t.Parallel()

	// Constant throughput of 2/week makes exact completion periods deterministic.
	samples := []int{2, 2, 2, 2, 2}
	baseCfg := ForecastConfig{
		Remaining:   10,
		Growth:      1.0,
		Period:      ForecastPeriodWeek,
		Simulations: 500,
		Seed:        42,
		MinSamples:  5,
	}

	baseRes, err := RunMonteCarloForecast(baseCfg, samples)
	require.NoError(t, err)
	assert.Equal(t, 10, baseRes.RemainingAdjusted)
	assert.Equal(t, 5, baseRes.P50Periods)
	assert.Equal(t, 5, baseRes.P85Periods)

	// 1.25x growth on 10 items => ceil(12.5) = 13 items => 7 weeks at 2/week.
	growthCfg := baseCfg
	growthCfg.Growth = 1.25
	growthRes, err := RunMonteCarloForecast(growthCfg, samples)
	require.NoError(t, err)
	assert.Equal(t, 10, growthRes.RemainingRaw)
	assert.Equal(t, 13, growthRes.RemainingAdjusted)
	assert.Equal(t, 7, growthRes.P50Periods)
	assert.Equal(t, 7, growthRes.P85Periods)
}

func TestRunMonteCarloForecast_ZeroRemaining(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	res, err := RunMonteCarloForecast(ForecastConfig{
		Remaining:   0,
		Growth:      1.2,
		Period:      ForecastPeriodWeek,
		Simulations: 100,
		Seed:        42,
		MinSamples:  3,
		StartDate:   start,
	}, []int{3, 4, 5})
	require.NoError(t, err)
	assert.Equal(t, 0, res.RemainingAdjusted)
	assert.Equal(t, 0, res.P50Periods)
	assert.Equal(t, 0, res.P85Periods)
	assert.Equal(t, "2026-12-10", res.P50Date)
	assert.Equal(t, "2026-12-10", res.P85Date)
}

func TestRunMonteCarloForecast_ProvisionalThreshold(t *testing.T) {
	t.Parallel()

	cfg := ForecastConfig{
		Remaining:   10,
		Growth:      1.0,
		Period:      ForecastPeriodWeek,
		Simulations: 1000,
		Seed:        42,
		MinSamples:  5,
	}

	resProv, err := RunMonteCarloForecast(cfg, []int{2, 3, 4})
	require.NoError(t, err)
	assert.True(t, resProv.Provisional)
	assert.Contains(t, resProv.ProvisionalReason, "3")
	assert.Contains(t, resProv.ProvisionalReason, "5")

	cfg.MinSamples = 3
	resSolid, err := RunMonteCarloForecast(cfg, []int{2, 3, 4})
	require.NoError(t, err)
	assert.False(t, resSolid.Provisional)
	assert.Empty(t, resSolid.ProvisionalReason)
}

func TestRunMonteCarloForecast_ValidationErrors(t *testing.T) {
	t.Parallel()

	validCfg := ForecastConfig{
		Remaining:   10,
		Growth:      1.0,
		Period:      ForecastPeriodWeek,
		Simulations: 100,
		Seed:        42,
		MinSamples:  5,
	}

	t.Run("AllZeroSamples", func(t *testing.T) {
		_, err := RunMonteCarloForecast(validCfg, []int{0, 0, 0})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "all historical throughput samples are zero")
	})

	t.Run("EmptySamples", func(t *testing.T) {
		_, err := RunMonteCarloForecast(validCfg, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no throughput history samples")
	})

	t.Run("NegativeSample", func(t *testing.T) {
		_, err := RunMonteCarloForecast(validCfg, []int{2, -1, 3})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "negative")
	})

	t.Run("NegativeRemaining", func(t *testing.T) {
		cfg := validCfg
		cfg.Remaining = -1
		_, err := RunMonteCarloForecast(cfg, []int{2, 3})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "remaining count")
	})

	t.Run("InvalidGrowth", func(t *testing.T) {
		for _, g := range []float64{0, -0.5, math.NaN(), math.Inf(1)} {
			cfg := validCfg
			cfg.Growth = g
			_, err := RunMonteCarloForecast(cfg, []int{2, 3})
			require.Error(t, err)
		}
	})

	t.Run("InvalidSimulations", func(t *testing.T) {
		cfg := validCfg
		cfg.Simulations = 0
		_, err := RunMonteCarloForecast(cfg, []int{2, 3})
		require.Error(t, err)
	})

	t.Run("InvalidMinSamples", func(t *testing.T) {
		cfg := validCfg
		cfg.MinSamples = 0
		_, err := RunMonteCarloForecast(cfg, []int{2, 3})
		require.Error(t, err)
	})
}

func TestComputeSampleStats(t *testing.T) {
	t.Parallel()

	// Odd count: [2, 4, 4, 4, 6] => mean=4.0, median=4.0, sample stddev=sqrt(8/4)=1.4142, cv=0.3536
	stats := ComputeSampleStats([]int{4, 2, 6, 4, 4})
	assert.Equal(t, 5, stats.Count)
	assert.InDelta(t, 4.0, stats.Mean, 1e-4)
	assert.InDelta(t, 4.0, stats.Median, 1e-4)
	assert.InDelta(t, math.Sqrt(2), stats.StdDev, 1e-4)
	assert.InDelta(t, math.Sqrt(2)/4.0, stats.CV, 1e-4)
	assert.Equal(t, 2, stats.Min)
	assert.Equal(t, 6, stats.Max)

	// Even count: [1, 3, 5, 7] => median = 4.0
	evenStats := ComputeSampleStats([]int{7, 1, 5, 3})
	assert.Equal(t, 4, evenStats.Count)
	assert.InDelta(t, 4.0, evenStats.Median, 1e-4)

	// Single sample: stddev=0, cv=0
	singleStats := ComputeSampleStats([]int{5})
	assert.Equal(t, 1, singleStats.Count)
	assert.Equal(t, 0.0, singleStats.StdDev)
	assert.Equal(t, 0.0, singleStats.CV)
}

func TestParseThroughputCSV(t *testing.T) {
	t.Parallel()

	t.Run("SingleColumn_NoHeader", func(t *testing.T) {
		samples, err := ParseThroughputCSV(strings.NewReader("3\n5\n0\n4\n"))
		require.NoError(t, err)
		assert.Equal(t, []int{3, 5, 0, 4}, samples)
	})

	t.Run("SingleColumn_WithHeaderAndComments", func(t *testing.T) {
		csvData := "# weekly completions\ncount\n\n2\n4\n6\n"
		samples, err := ParseThroughputCSV(strings.NewReader(csvData))
		require.NoError(t, err)
		assert.Equal(t, []int{2, 4, 6}, samples)
	})

	t.Run("TwoColumns_WithHeader", func(t *testing.T) {
		csvData := "period,closed\n2026-W01,3\n2026-W02,5\n2026-W03,2\n"
		samples, err := ParseThroughputCSV(strings.NewReader(csvData))
		require.NoError(t, err)
		assert.Equal(t, []int{3, 5, 2}, samples)
	})

	t.Run("TwoColumns_NoHeader", func(t *testing.T) {
		csvData := "2026-W01,4\n2026-W02,1\n"
		samples, err := ParseThroughputCSV(strings.NewReader(csvData))
		require.NoError(t, err)
		assert.Equal(t, []int{4, 1}, samples)
	})

	t.Run("InvalidValue", func(t *testing.T) {
		_, err := ParseThroughputCSV(strings.NewReader("period,count\n2026-W01,abc\n"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid integer")
	})

	t.Run("NegativeValue", func(t *testing.T) {
		_, err := ParseThroughputCSV(strings.NewReader("3\n-2\n"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be >= 0")
	})

	t.Run("TooManyColumns", func(t *testing.T) {
		_, err := ParseThroughputCSV(strings.NewReader("a,b,c\n1,2,3\n"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected 1 or 2 columns")
	})

	t.Run("EmptyFile", func(t *testing.T) {
		_, err := ParseThroughputCSV(strings.NewReader("period,count\n\n"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no throughput samples")
	})
}

func TestBucketCompletionTimes(t *testing.T) {
	t.Parallel()

	// Monday 2026-01-05 (W02), Wednesday 2026-01-07 (W02), gap W03 (0), Tuesday 2026-01-20 (W04)
	times := []time.Time{
		time.Date(2026, 1, 20, 15, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 7, 12, 0, 0, 0, time.UTC),
	}

	weekly := BucketCompletionTimes(times, ForecastPeriodWeek)
	assert.Equal(t, []int{2, 0, 1}, weekly)

	daily := BucketCompletionTimes([]time.Time{
		time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 5, 18, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 8, 9, 0, 0, 0, time.UTC),
	}, ForecastPeriodDay)
	assert.Equal(t, []int{2, 0, 0, 1}, daily)

	sprint := BucketCompletionTimes([]time.Time{
		time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 12, 9, 0, 0, 0, time.UTC), // same 14-day sprint
		time.Date(2026, 1, 19, 9, 0, 0, 0, time.UTC), // next sprint
	}, ForecastPeriodSprint)
	assert.Equal(t, []int{2, 1}, sprint)

	assert.Nil(t, BucketCompletionTimes(nil, ForecastPeriodWeek))
}

func TestParseForecastEnumsAndFormatting(t *testing.T) {
	t.Parallel()

	p, err := ParseForecastPeriod("sprint")
	require.NoError(t, err)
	assert.Equal(t, ForecastPeriodSprint, p)
	assert.Equal(t, 14, PeriodDays(p))

	_, err = ParseForecastPeriod("decade")
	require.Error(t, err)

	u, err := ParseForecastUnit("plan")
	require.NoError(t, err)
	assert.Equal(t, ForecastUnitPlan, u)

	_, err = ParseForecastUnit("invalid")
	require.Error(t, err)

	res, err := RunMonteCarloForecast(ForecastConfig{
		Remaining:   6,
		Growth:      1.2,
		Period:      ForecastPeriodWeek,
		Unit:        ForecastUnitBacklogItem,
		Simulations: 500,
		Seed:        42,
		MinSamples:  5,
		StartDate:   time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		ScopeSource: "plan:PRI-001",
		DataSource:  "kernel:backlog_item",
	}, []int{2, 3, 1})
	require.NoError(t, err)

	txt := FormatForecastText(res)
	assert.Contains(t, txt, "Delivery Forecast (Monte Carlo)")
	assert.Contains(t, txt, "WARNING: PROVISIONAL FORECAST")
	assert.Contains(t, txt, "Scope:         plan:PRI-001")
	assert.Contains(t, txt, "P50 (50%):")
	assert.Contains(t, txt, "P85 (85%):")
	assert.Contains(t, txt, "CV:")
}
