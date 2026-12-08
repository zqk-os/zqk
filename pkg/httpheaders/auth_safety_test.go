// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package httpheaders

import "testing"

func TestExtractAPIKey_RejectsSchemeOnlyValues(t *testing.T) {
	t.Parallel()

	schemeOnly := []string{
		"Bearer",
		"bearer",
		"Bearer   ",
		"ApiKey",
		"apikey   ",
		"Key",
		"KEY  ",
		"Basic",
		"basic   ",
	}
	for _, hdr := range schemeOnly {
		if got := ExtractAPIKey(hdr, ""); got != "" {
			t.Errorf("ExtractAPIKey(%q, \"\") = %q; want empty string", hdr, got)
		}
	}
}
