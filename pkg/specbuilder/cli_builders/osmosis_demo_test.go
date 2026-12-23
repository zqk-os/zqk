package cli_builders_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/specbuilder/cli_builders"
)

func TestOsmosisDemo(t *testing.T) {
	spec := cli_builders.CLISpec{
		Name:    "demo",
		Command: "go",
		Timeout: 5 * time.Second,
	}

	builder := cli_builders.NewCLIBuilder(spec, nil).
		WithArg("help").
		WithArg("build")

	_, _ = fmt.Fprintln(os.Stdout, "Running `go help build` through CLI Wrapper...")
	output, err := builder.Execute(context.Background())
	if err != nil {
		t.Fatalf("Failed to run command: %v", err)
	}

	_, _ = fmt.Fprintf(os.Stdout, "Command exited cleanly (output len: %d bytes)\n", len(output))

	// Graceful shutdown drains and flushes any queued aggregator events deterministically.
	cli_builders.GetKnowledgeAggregator().Stop()
}
