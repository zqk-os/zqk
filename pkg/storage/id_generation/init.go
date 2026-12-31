package id_generation

import "github.com/zqk-os/zqk/pkg/logging"

const emptyValue = ""

func init() {
	registerDefaultStrategies(RegisterStrategy)
}

func registerDefaultStrategies(register func(Strategy) error) {
	// Register default strategies
	for _, strategy := range []Strategy{
		NewSequentialStrategy(),
		NewUUIDStrategy(),
	} {
		if err := register(strategy); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}
