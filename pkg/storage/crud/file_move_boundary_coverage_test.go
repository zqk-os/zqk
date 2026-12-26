package crud

import "testing"

func TestFileMove_LayerWithoutDomainAndReferenceBranches(t *testing.T) {
	t.Parallel()

	// Layer present with empty domain ("zqk::kind:ID") exercises layer-only formatting branch
	// in both BuildReferenceWithNewID and BuildNewReference.
	gotNewID := BuildReferenceWithNewID("zqk::goal:GOL-101", "GOL-101", "GOL-202")
	if gotNewID != "zqk:goal:GOL-202" {
		t.Fatalf("BuildReferenceWithNewID layer-only = %q, want %q", gotNewID, "zqk:goal:GOL-202")
	}

	gotNewKind := BuildNewReference("zqk::goal:GOL-101", "GOL-202", "milestone")
	if gotNewKind != "zqk:milestone:GOL-202" {
		t.Fatalf("BuildNewReference layer-only = %q, want %q", gotNewKind, "zqk:milestone:GOL-202")
	}

	// ObjectFieldReferencesID covers string, []any (including non-string item), []string, and unsupported type.
	cases := []struct {
		name string
		val  any
		want bool
	}{
		{name: "matching_string", val: "zqk:kernel:goal:GOL-101", want: true},
		{name: "matching_any_slice", val: []any{42, "goal:GOL-101"}, want: true},
		{name: "non_matching_any_slice", val: []any{42, "goal:GOL-999"}, want: false},
		{name: "matching_string_slice", val: []string{"GOL-000", "GOL-101"}, want: true},
		{name: "non_matching_string_slice", val: []string{"GOL-000"}, want: false},
		{name: "unsupported_type", val: 12345, want: false},
	}
	for _, tc := range cases {
		if got := ObjectFieldReferencesID(tc.val, "GOL-101", "goal"); got != tc.want {
			t.Errorf("%s: ObjectFieldReferencesID(%#v) = %v, want %v", tc.name, tc.val, got, tc.want)
		}
	}
}
