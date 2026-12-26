package datacell

import (
	"strings"
	"testing"
)

func copyProfileContracts() map[StorageProfile]ProfileContract {
	clone := make(map[StorageProfile]ProfileContract, len(profileContracts))
	for k, v := range profileContracts {
		clone[k] = v
	}
	return clone
}

func TestValidateMigrationOrder_ValidAndContractErrors(t *testing.T) {
	if err := ValidateMigrationOrder(); err != nil {
		t.Fatalf("expected canonical migration order to validate, got: %v", err)
	}

	cases := []struct {
		name    string
		mutate  func(m map[StorageProfile]ProfileContract)
		wantSub string
	}{
		{
			name: "missing_from_contract",
			mutate: func(m map[StorageProfile]ProfileContract) {
				delete(m, ProfileLightFile)
			},
			wantSub: "missing contract for " + string(ProfileLightFile),
		},
		{
			name: "missing_to_contract",
			mutate: func(m map[StorageProfile]ProfileContract) {
				delete(m, ProfileCASEntity)
			},
			wantSub: "missing contract for " + string(ProfileCASEntity),
		},
		{
			name: "unchanged_migration_mode",
			mutate: func(m map[StorageProfile]ProfileContract) {
				cas := m[ProfileCASEntity]
				cas.MigrationMode = m[ProfileLightFile].MigrationMode
				m[ProfileCASEntity] = cas
			},
			wantSub: "MigrationMode unchanged",
		},
	}

	orig := copyProfileContracts()
	t.Cleanup(func() {
		profileContracts = orig
	})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mutated := copyProfileContracts()
			tc.mutate(mutated)
			profileContracts = mutated
			t.Cleanup(func() {
				profileContracts = orig
			})

			err := ValidateMigrationOrder()
			if err == nil {
				t.Fatalf("expected ValidateMigrationOrder error containing %q, got nil", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}
