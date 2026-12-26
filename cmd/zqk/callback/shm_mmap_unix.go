//go:build unix || darwin || linux

package callback

import (
	"os"
	"syscall"
)

func mmapFile(f *os.File, size int) ([]byte, error) {
	return syscall.Mmap(int(f.Fd()), 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED) //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
}

func munmapFile(data []byte) error {
	return syscall.Munmap(data)
}
