//go:build darwin

package huggingface

func statPathMount(path string) (RawMountStats, error) {
	st, avail, err := statfsAvailableBytes(path)
	if err != nil {
		return RawMountStats{}, err
	}
	return RawMountStats{
		MountPoint: int8ArrayToString(st.Mntonname[:]),
		FSType:     int8ArrayToString(st.Fstypename[:]),
		Source:     int8ArrayToString(st.Mntfromname[:]),
		AvailBytes: avail,
	}, nil
}

func int8ArrayToString(arr []int8) string {
	buf := make([]byte, 0, len(arr))
	for _, b := range arr {
		if b == 0 {
			break
		}
		buf = append(buf, byte(b)) //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
	}
	return string(buf)
}
