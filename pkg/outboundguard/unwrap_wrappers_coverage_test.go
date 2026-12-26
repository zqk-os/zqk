package outboundguard

import (
	"reflect"
	"testing"
)

func tokenValues(tokens []shellToken) []string {
	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		out = append(out, tok.value)
	}
	return out
}

func tokensFrom(values ...string) []shellToken {
	out := make([]shellToken, 0, len(values))
	for _, v := range values {
		out = append(out, shellToken{value: v})
	}
	return out
}

func TestUnwrapLeadingWrappers_ExposesWrappedCommand(t *testing.T) {
	cases := []struct {
		name  string
		input []string
		want  []string
	}{
		{"environment assignment", []string{"", "FOO=bar", "curl", "https://example.com"}, []string{"curl", "https://example.com"}},
		{"env options", []string{"/usr/bin/env", "-i", "-u", "HOME", "MODE=test", "--", "curl", "x"}, []string{"curl", "x"}},
		{"env command directly", []string{"env", "wget", "x"}, []string{"wget", "x"}},
		{"sudo options", []string{"sudo", "-n", "-u", "root", "--", "curl", "x"}, []string{"curl", "x"}},
		{"sudo command directly", []string{"sudo", "curl"}, []string{"curl"}},
		{"command flags", []string{"command", "-p", "curl", "x"}, []string{"curl", "x"}},
		{"nohup", []string{"nohup", "curl"}, []string{"curl"}},
		{"exec", []string{"exec", "curl"}, []string{"curl"}},
		{"time", []string{"time", "-p", "curl"}, []string{"curl"}},
		{"nice adjustment", []string{"nice", "-n", "5", "curl", "x"}, []string{"curl", "x"}},
		{"nice flag", []string{"nice", "-10", "curl"}, []string{"curl"}},
		{"timeout options and duration", []string{"timeout", "-k", "2", "-s", "TERM", "--foreground", "10", "curl", "x"}, []string{"curl", "x"}},
		{"nested wrappers", []string{"sudo", "env", "A=1", "timeout", "5", "nice", "curl"}, []string{"curl"}},
		{"only wrappers", []string{"sudo", "-n"}, nil},
		{"plain command", []string{"curl", "https://example.com"}, []string{"curl", "https://example.com"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tokenValues(unwrapLeadingWrappers(tokensFrom(tc.input...)))
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("unwrapLeadingWrappers(%v) = %v, want %v", tc.input, got, tc.want)
			}
		})
	}
}

func TestIsEnvAssignment_DistinguishesAssignments(t *testing.T) {
	if !isEnvAssignment("NAME=value") {
		t.Error("NAME=value should be an environment assignment")
	}
	if isEnvAssignment("=value") {
		t.Error("assignment without a name should be rejected")
	}
	if isEnvAssignment("curl") {
		t.Error("command without '=' should not be an assignment")
	}
}
