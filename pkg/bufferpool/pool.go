// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

// Package bufferpool provides sync.Pool byte buffers and streaming readers for hot read/write paths (L:F-PERF-01).
package bufferpool

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"sync"
)

const (
	maxPooledBufferCap = 1024 * 1024 // 1MB
	streamReaderSize   = 64 * 1024   // 64KB
)

var (
	// ErrNilReader is returned by StreamRead when r is nil.
	ErrNilReader = errors.New("bufferpool: reader is nil")
	// ErrNilHandler is returned by StreamRead when handle is nil.
	ErrNilHandler = errors.New("bufferpool: handler is nil")
)

var defaultBufferPool = sync.Pool{
	New: func() interface{} {
		return new(bytes.Buffer)
	},
}

var defaultReaderPool = sync.Pool{
	New: func() interface{} {
		return bufio.NewReaderSize(nil, streamReaderSize)
	},
}

// Get returns a pooled *bytes.Buffer with its buffer reset.
func Get() *bytes.Buffer {
	buf := defaultBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	return buf
}

// Put returns a *bytes.Buffer to the pool if it hasn't exceeded max capacity.
func Put(buf *bytes.Buffer) {
	if buf == nil {
		return
	}
	// Avoid retaining oversized buffers
	if buf.Cap() > maxPooledBufferCap {
		return
	}
	buf.Reset()
	defaultBufferPool.Put(buf)
}

// StreamRead reads from r using a pooled bufio.Reader to prevent eager whole-file allocation.
func StreamRead(r io.Reader, handle func(reader *bufio.Reader) error) error {
	if r == nil {
		return ErrNilReader
	}
	if handle == nil {
		return ErrNilHandler
	}
	br := defaultReaderPool.Get().(*bufio.Reader)
	br.Reset(r)
	defer func() {
		// Release reference to r before returning to pool so callers' readers can be GC'd.
		br.Reset(nil)
		defaultReaderPool.Put(br)
	}()
	return handle(br)
}
