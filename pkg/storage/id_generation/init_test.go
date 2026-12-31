package id_generation

import (
	"errors"
	"slices"
	"testing"
)

func TestInit_DefaultStrategiesRegistered(t *testing.T) {
	seq := GetStrategy("sequential")
	if seq == nil {
		t.Fatal("expected sequential strategy to be registered")
	}

	uuid := GetStrategy("uuid")
	if uuid == nil {
		t.Fatal("expected uuid strategy to be registered")
	}
}

func TestRegisterDefaultStrategies(t *testing.T) {
	cases := []struct {
		name      string
		errOnCall bool
	}{
		{name: "registers_both_default_strategies", errOnCall: false},
		{name: "logs_swallowed_error_and_continues_on_failure", errOnCall: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var registered []string
			registerDefaultStrategies(func(s Strategy) error {
				registered = append(registered, s.Name())
				if tc.errOnCall {
					return errors.New("already registered")
				}
				return nil
			})
			want := []string{"sequential", "uuid"}
			if !slices.Equal(registered, want) {
				t.Fatalf("registered = %v, want %v", registered, want)
			}
		})
	}
}
