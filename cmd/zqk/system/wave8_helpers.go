// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import "github.com/zqk-os/zqk/pkg/storage"

// wave8StorageFactoryProvider supplies a StorageFactory for Wave 8 system commands and helpers.
// Package-level indirection keeps storage instantiation decoupled and injectable for tests.
var wave8StorageFactoryProvider = storage.NewStorageFactory

// wave8RoutingStorageProvider builds a RoutingObjectStorage from a StorageFactory.
var wave8RoutingStorageProvider = storage.NewRoutingObjectStorage
