package meshbroker

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

var federationLeaseRandRead = rand.Read

// newFederationLeaseToken mints an unpredictable lease token.
// REQ-CEF-SEC-004 / CRIT-CEF-SEC-004A
// (crypto/rand, not time.Now().UnixNano seed).
func newFederationLeaseToken() (string, error) {
	var buf [16]byte
	if _, err := federationLeaseRandRead(buf[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("TOK-%s", hex.EncodeToString(buf[:])), nil
}
