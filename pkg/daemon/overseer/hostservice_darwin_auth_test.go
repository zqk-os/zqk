//go:build darwin

package overseer

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestDarwinOverseerLaunchdPlist_OmitsBareAccountAPIKey(t *testing.T) {
	t.Parallel()
	body := overseerLaunchdPlistBody("/tmp/zqk-overseer-root", "/tmp/zqk-overseer-root/bin/zqk")
	if strings.Contains(body, zqkenv.APIKey().Name()) {
		t.Fatalf("darwin overseer launchd plist must not pin %s:\n%s", zqkenv.APIKey().Name(), body)
	}
}
