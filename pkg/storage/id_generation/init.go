package id_generation

import "github.com/zqk-os/zqk/pkg/logging"

const emptyValue = ""

func init() {
	// Register default strategies
	for _, strategy := range []Strategy{
		NewSequentialStrategy(),
		NewUUIDStrategy(),
	} {
		if err := RegisterStrategy(strategy); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}
