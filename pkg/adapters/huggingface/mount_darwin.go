//go:build darwin

package huggingface

import (
	"syscall"
)

func statPathMount(path string) (RawMountStats, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return RawMountStats{}, err
	}
	avail := int64(st.Bavail) * int64(st.Bsize) //nolint:gosec // G115: filesystem block sizes fit comfortably in int64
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
