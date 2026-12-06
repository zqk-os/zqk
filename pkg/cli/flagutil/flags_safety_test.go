package flagutil

import (
	"testing"

	"github.com/spf13/pflag"
)

func TestIsTrueNilValueGuard(t *testing.T) {
	if IsTrue(nil) {
		t.Fatalf("IsTrue(nil) = true, want false")
	}
	if IsTrue(&pflag.Flag{Name: "empty-value"}) {
		t.Fatalf("IsTrue(&pflag.Flag{Value: nil}) = true, want false")
	}
}
