package cli

import "embed"

//go:embed profiles/*.yaml
var embeddedProfilesFS embed.FS
