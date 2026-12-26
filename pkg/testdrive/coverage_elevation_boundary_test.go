// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package testdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	errTestDriveWriteFault = errors.New("simulated testdrive write failure")
	errTestDriveReadFault  = errors.New("simulated testdrive read failure")
)

type countingTestDriveWriter struct {
	writes int
	buf    bytes.Buffer
}

func (w *countingTestDriveWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.buf.Write(p)
}

type failOnNthWriteWriter struct {
	failAt int
	writes int
	buf    bytes.Buffer
}

func (w *failOnNthWriteWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt {
		return 0, errTestDriveWriteFault
	}
	return w.buf.Write(p)
}

type cancelAfterNWritesWriter struct {
	cancelAt int
	writes   atomic.Int32
	cancel   context.CancelFunc
	buf      bytes.Buffer
}

func (w *cancelAfterNWritesWriter) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if int(w.writes.Add(1)) == w.cancelAt && w.cancel != nil {
		w.cancel()
	}
	return n, err
}

type failingTestDriveReader struct{}

func (failingTestDriveReader) Read([]byte) (int, error) {
	return 0, errTestDriveReadFault
}

// TestEngine_Run_EveryWriteFailurePointFailsClosed sweeps every write call emitted
// across header, all 4 stages, minted object formatting, swarm seat lines, VDS receipt,
// and summary output to guarantee every write error propagates cleanly.
func TestEngine_Run_EveryWriteFailurePointFailsClosed(t *testing.T) {
	t.Parallel()

	counter := &countingTestDriveWriter{}
	baseEngine, err := NewEngine(TestDriveOptions{
		Scenario:       ScenarioAPIService,
		Intent:         "Verify every testdrive write failure boundary",
		Speed:          SpeedInstant,
		NonInteractive: true,
		Writer:         counter,
	})
	require.NoError(t, err)

	baseReport, err := baseEngine.Run(context.Background())
	require.NoError(t, err)
	require.NotNil(t, baseReport)
	require.Greater(t, counter.writes, 20)

	for failAt := 1; failAt <= counter.writes; failAt++ {
		fw := &failOnNthWriteWriter{failAt: failAt}
		eng, engErr := NewEngine(TestDriveOptions{
			Scenario:       ScenarioAPIService,
			Intent:         "Verify every testdrive write failure boundary",
			Speed:          SpeedInstant,
			NonInteractive: true,
			Writer:         fw,
		})
		require.NoError(t, engErr)

		report, runErr := eng.Run(context.Background())
		require.Error(t, runErr, "expected write failure at call %d/%d", failAt, counter.writes)
		assert.Nil(t, report)
		assert.ErrorIs(t, runErr, errTestDriveWriteFault)
		assert.Contains(t, runErr.Error(), "failed to write testdrive output")
	}
}

// TestEngine_Run_InteractivePromptWriteAndReadErrors covers interactive prompt
// write failures (both writeLines and writef prompt caret) and scanner read faults.
func TestEngine_Run_InteractivePromptWriteAndReadErrors(t *testing.T) {
	t.Parallel()

	// Measure total writes emitted through interactive prompt + full run.
	probeWriter := &countingTestDriveWriter{}
	probeEng, err := NewEngine(TestDriveOptions{
		Speed:          SpeedInstant,
		NonInteractive: false,
		Reader:         strings.NewReader("Build a deterministic policy validator\n"),
		Writer:         probeWriter,
	})
	require.NoError(t, err)

	probeReport, err := probeEng.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, "Build a deterministic policy validator", probeReport.Intent)

	// Sweep header + interactive prompt write points (header is 6 lines, prompt is 2 lines + "> ").
	for failAt := 1; failAt <= 12; failAt++ {
		fw := &failOnNthWriteWriter{failAt: failAt}
		eng, engErr := NewEngine(TestDriveOptions{
			Speed:          SpeedInstant,
			NonInteractive: false,
			Reader:         strings.NewReader("\n"),
			Writer:         fw,
		})
		require.NoError(t, engErr)

		report, runErr := eng.Run(context.Background())
		require.Error(t, runErr, "expected interactive write failure at write %d", failAt)
		assert.Nil(t, report)
		assert.ErrorIs(t, runErr, errTestDriveWriteFault)
	}

	// Failing reader triggers scanner.Err() branch in resolveIntent.
	var out bytes.Buffer
	readFailEng, err := NewEngine(TestDriveOptions{
		Speed:          SpeedInstant,
		NonInteractive: false,
		Reader:         failingTestDriveReader{},
		Writer:         &out,
	})
	require.NoError(t, err)

	report, runErr := readFailEng.Run(context.Background())
	require.Error(t, runErr)
	assert.Nil(t, report)
	assert.ErrorIs(t, runErr, errTestDriveReadFault)
	assert.Contains(t, runErr.Error(), "failed to read intent input")
}

// TestEngine_ExecuteStages_MidPipelineCancellationBetweenStages deterministically cancels
// the context right before each inter-stage sleep boundary (after stage 1, stage 2, and stage 3)
// using a counting writer hook with zero wall-clock sleeps.
func TestEngine_ExecuteStages_MidPipelineCancellationBetweenStages(t *testing.T) {
	t.Parallel()

	// Measure write count boundaries by running each stage helper individually.
	measure := func(fn func(*Engine) error) int {
		cw := &countingTestDriveWriter{}
		eng, err := NewEngine(TestDriveOptions{
			Speed:          SpeedInstant,
			NonInteractive: true,
			Intent:         "Measure stage write boundaries deterministically",
			Writer:         cw,
		})
		require.NoError(t, err)
		require.NoError(t, fn(eng))
		return cw.writes
	}

	headerWrites := measure(func(e *Engine) error { return e.printHeader() })
	stage1Writes := measure(func(e *Engine) error {
		_, _, err := e.runStageSeedIntent(context.Background(), e.opts.Intent)
		return err
	})
	stage2Writes := measure(func(e *Engine) error {
		_, _, err := e.runStageOntologyCascade(context.Background(), e.opts.Intent)
		return err
	})
	stage3Writes := measure(func(e *Engine) error {
		_, _, err := e.runStageSwarmAST(context.Background())
		return err
	})

	cases := []struct {
		name     string
		cancelAt int
		speed    string
	}{
		{
			name:     "cancel_after_stage1_before_sleep1",
			cancelAt: headerWrites + stage1Writes,
			speed:    SpeedInstant,
		},
		{
			name:     "cancel_after_stage2_before_sleep2",
			cancelAt: headerWrites + stage1Writes + stage2Writes,
			speed:    SpeedInstant,
		},
		{
			name:     "cancel_after_stage3_before_sleep3",
			cancelAt: headerWrites + stage1Writes + stage2Writes + stage3Writes,
			speed:    SpeedInstant,
		},
		{
			name:     "cancel_after_stage2_fast_delay_returns_immediately",
			cancelAt: headerWrites + stage1Writes + stage2Writes,
			speed:    SpeedFast,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			cw := &cancelAfterNWritesWriter{
				cancelAt: tc.cancelAt,
				cancel:   cancel,
			}
			eng, err := NewEngine(TestDriveOptions{
				Scenario:       ScenarioCLITool,
				Intent:         "Cancel deterministically between stages",
				Speed:          tc.speed,
				NonInteractive: true,
				Writer:         cw,
			})
			require.NoError(t, err)

			report, runErr := eng.Run(ctx)
			require.Error(t, runErr)
			assert.Nil(t, report)
			assert.ErrorIs(t, runErr, context.Canceled)
		})
	}
}

// TestEngine_Run_ReportArtifactRoundTripWithFileutil verifies deterministic report
// generation and JSON persistence via pkg/utils/fileutil in an isolated temp directory.
func TestEngine_Run_ReportArtifactRoundTripWithFileutil(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	eng, err := NewEngine(TestDriveOptions{
		Scenario:       ScenarioStreamPipeline,
		Speed:          SpeedInstant,
		NonInteractive: true,
		Writer:         &out,
	})
	require.NoError(t, err)

	report, err := eng.Run(context.Background())
	require.NoError(t, err)
	require.NotNil(t, report)
	require.True(t, report.Success)
	require.Len(t, report.VDSReceiptHash, 64)

	raw, err := json.MarshalIndent(report, "", "  ")
	require.NoError(t, err)

	reportPath := filepath.Join(t.TempDir(), "reports", "testdrive-report.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(reportPath)))
	require.NoError(t, fileutil.WriteStandardFile(reportPath, raw))

	loadedBytes, err := fileutil.ReadFile(reportPath)
	require.NoError(t, err)

	var decoded TestDriveReport
	require.NoError(t, json.Unmarshal(loadedBytes, &decoded))
	assert.Equal(t, report.Intent, decoded.Intent)
	assert.Equal(t, report.Scenario, decoded.Scenario)
	assert.Equal(t, report.VDSReceiptHash, decoded.VDSReceiptHash)
	assert.Len(t, decoded.Stages, 4)
	assert.Len(t, decoded.MintedObjects, 8)
	assert.Len(t, decoded.SwarmWorkers, DefaultSwarmSeatCount)
	assert.Equal(t, report.NextSteps, decoded.NextSteps)
}
