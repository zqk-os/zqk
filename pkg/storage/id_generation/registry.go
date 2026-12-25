package id_generation

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
)

var (
	strategies     = make(map[string]Strategy)
	strategiesLock sync.RWMutex
)

// RegisterStrategy registers an ID generation strategy
// Should be called during package initialization
func RegisterStrategy(strategy Strategy) error {
	if strategy == nil {
		return fmt.Errorf("%s", ConstCannotRegisterNilStrategy)
	}
	name := strings.TrimSpace(strategy.Name())
	if name == emptyValue {
		return fmt.Errorf("%s", ConstStrategyMustHaveANonEmptyName)
	}

	return concurrency.RunInLockOrLog(&strategiesLock, locknames.LockNameIdGenerationRegisterStrategy, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		if _, exists := strategies[name]; exists {
			return fmt.Errorf(ConstStrategySAlreadyRegistered, name)
		}
		strategies[name] = strategy
		return nil
	})
}

// GetStrategy returns a strategy by name
// Returns nil if strategy not found
func GetStrategy(name string) Strategy {
	var strategy Strategy
	runInRLockLogged(&strategiesLock, locknames.LockNameIdGenerationGetStrategy, func() {
		strategy = strategies[name]
	})
	return strategy
}

// GetDefaultStrategy returns the default sequential strategy
func GetDefaultStrategy() Strategy {
	var strategy Strategy
	runInRLockLogged(&strategiesLock, locknames.LockNameIdGenerationGetDefaultStrategy, func() {
		if s, ok := strategies["sequential"]; ok {
			strategy = s
		}
	})
	return strategy
}

// ListStrategies returns all registered strategy names
func ListStrategies() []string {
	var names []string
	runInRLockLogged(&strategiesLock, locknames.LockNameIdGenerationListStrategies, func() {
		names = make([]string, 0, len(strategies))
		for name := range strategies {
			names = append(names, name)
		}
		slices.Sort(names)
	})
	return names
}
