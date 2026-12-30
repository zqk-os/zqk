package ambient

import (
	"errors"
	"testing"
)

func TestHostDaemonEnabled_falseInGoTest(t *testing.T) {
	if HostDaemonEnabled(t.TempDir()) {
		t.Fatal("ambient host daemon must stay disabled inside go test")
	}
	if HostDaemonEnabled("") {
		t.Fatal("empty root must be disabled")
	}
}

func TestHostDaemonEnabled_AllBranches(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		root           string
		testingVal     bool
		isInTestVal    bool
		exePath        string
		exeErr         error
		isGoTestBinary bool
		want           bool
	}{
		{name: "whitespace_root", root: "   ", want: false},
		{name: "testing_true", root: "/tmp/proj", testingVal: true, want: false},
		{name: "in_test_true", root: "/tmp/proj", isInTestVal: true, want: false},
		{name: "go_test_binary", root: "/tmp/proj", exePath: "/tmp/ambient.test", isGoTestBinary: true, want: false},
		{name: "exe_error_allows", root: "/tmp/proj", exeErr: errors.New("stat failed"), want: true},
		{name: "production_binary", root: "/tmp/proj", exePath: "/usr/local/bin/zqk", want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := hostDaemonEnabled(
				tc.root,
				func() bool { return tc.testingVal },
				func() bool { return tc.isInTestVal },
				func() (string, error) { return tc.exePath, tc.exeErr },
				func(string) bool { return tc.isGoTestBinary },
			)
			if got != tc.want {
				t.Fatalf("hostDaemonEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}
