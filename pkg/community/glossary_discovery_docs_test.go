// Copyright (c) 2026 ZQK Authors.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package community_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGlossaryDiscovery_DocsSurfaceSchemaGroupedExplain verifies agents are
// directed to schema-grouped glossary lookup (zqk explain / zqk glossary) from
// AGENTS.md, regenerable onboard payload, and onboarding guides.
func TestGlossaryDiscovery_DocsSurfaceSchemaGroupedExplain(t *testing.T) {
	repoRoot := findRepoRoot(t)

	agents := readRepoFile(t, repoRoot, ".agents", "AGENTS.md")
	assertGlossaryDiscoverySurface(t, ".agents/AGENTS.md", agents)

	payload := readRepoFile(t, repoRoot, "pkg", "agentonboard", "payload.go")
	assert.Contains(t, payload, "glossary", "regenerable BootPayload must promote glossary discovery")
	assert.Contains(t, payload, "explain", "regenerable BootPayload must mention explain")
	assert.Contains(t, payload, "--scheme", "regenerable BootPayload must mention vocabulary --scheme filter")

	onboarding := readRepoFile(t, repoRoot, "docs", "onboarding", "AI_AGENT_ONBOARDING.md")
	assertGlossaryDiscoverySurface(t, "docs/onboarding/AI_AGENT_ONBOARDING.md", onboarding)

	firstRun := readRepoFile(t, repoRoot, "docs", "onboarding", "COMMUNITY_FIRST_RUN.md")
	assertGlossaryDiscoverySurface(t, "docs/onboarding/COMMUNITY_FIRST_RUN.md", firstRun)

	readme := readRepoFile(t, repoRoot, "docs", "onboarding", "README.md")
	require.True(t,
		strings.Contains(readme, "zqk explain") || strings.Contains(readme, "zqk glossary"),
		"docs/onboarding/README.md must mention explain/glossary discovery",
	)
}

func assertGlossaryDiscoverySurface(t *testing.T, label, body string) {
	t.Helper()
	assert.Contains(t, body, "zqk explain", "%s must mention zqk explain", label)
	assert.Contains(t, body, "glossary", "%s must mention glossary", label)
	assert.Contains(t, body, "--scheme", "%s must mention --scheme vocabulary filter", label)
	assert.True(t,
		strings.Contains(body, "schema-group") || strings.Contains(body, "schema group") || strings.Contains(body, "VOC-KERNEL"),
		"%s must describe schema-grouped vocabulary / VOC schemes", label,
	)
}
