//go:build !darwin && !linux

package huggingface

import "errors"

func statPathMount(_ string) (RawMountStats, error) {
	return RawMountStats{}, errors.New("mount inspection not supported on this platform")
}
