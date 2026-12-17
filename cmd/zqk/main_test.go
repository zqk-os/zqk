package main

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/cmd/zqk/app"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestMainInit_PinsNetdnsGoAndBuildsRootCommand(t *testing.T) {
	if !strings.Contains(zqkenv.GoDebug().Get(), netdnsFlag) {
		t.Fatalf("expected GODEBUG to contain %q after init, got %q", netdnsFlag, zqkenv.GoDebug().Get())
	}
	root := app.NewRootCommand()
	if root == nil {
		t.Fatal("app.NewRootCommand() returned nil")
	}
	if len(root.Commands()) == 0 {
		t.Fatal("expected root command to have registered subcommands")
	}
}
