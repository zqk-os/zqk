package signedurl

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

var (
	// ErrInvalidSignature indicates the signature does not match the payload.
	ErrInvalidSignature = errors.New("invalid signature")
	// ErrExpired indicates the URL's TTL has passed.
	ErrExpired = errors.New("url has expired")
	// ErrInvalidFormat indicates the provided string is not a valid signed URL.
	ErrInvalidFormat = errors.New("invalid url format")
	// ErrEmptySecret indicates the Signer was configured with an empty HMAC secret.
	ErrEmptySecret = errors.New("signing secret is empty")
)

// Signer handles generating and validating signed URLs.
type Signer struct {
	secret []byte
	now    func() time.Time // useful for testing
}

// NewSigner creates a new Signer with the provided secret.
func NewSigner(secret string) *Signer {
	return &Signer{
		secret: []byte(secret),
		now:    time.Now,
	}
}

func (s *Signer) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Signer) signPayload(path string, expires int64) string {
	payload := fmt.Sprintf("%s:%d", path, expires)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// Generate creates a cryptographically signed string including the path, expiration, and signature.
func (s *Signer) Generate(path string, ttl time.Duration) (string, error) {
	if s == nil || len(s.secret) == 0 {
		return "", ErrEmptySecret
	}
	if path == "" || ttl <= 0 {
		return "", ErrInvalidFormat
	}
	expires := s.currentTime().Add(ttl).Unix()
	signature := s.signPayload(path, expires)

	v := url.Values{}
	v.Set("path", path)
	v.Set("expires", strconv.FormatInt(expires, 10))
	v.Set("sig", signature)

	return v.Encode(), nil
}

// Validate verifies a signed string, checking format, signature, and expiration.
// It returns the original path if successful.
func (s *Signer) Validate(signedString string) (string, error) {
	if s == nil || len(s.secret) == 0 {
		return "", ErrEmptySecret
	}
	v, err := url.ParseQuery(signedString)
	if err != nil {
		return "", ErrInvalidFormat
	}
	if len(v["path"]) != 1 || len(v["expires"]) != 1 || len(v["sig"]) != 1 {
		return "", ErrInvalidFormat
	}

	path := v["path"][0]
	expiresStr := v["expires"][0]
	sig := v["sig"][0]

	if path == "" || expiresStr == "" || sig == "" {
		return "", ErrInvalidFormat
	}

	expires, err := strconv.ParseInt(expiresStr, 10, 64)
	if err != nil {
		return "", ErrInvalidFormat
	}

	// Verify the signature first to prevent timing-based analysis of expiration logic
	expectedSig := s.signPayload(path, expires)

	if !hmac.Equal([]byte(sig), []byte(expectedSig)) {
		return "", ErrInvalidSignature
	}

	// Check expiration
	if s.currentTime().Unix() > expires {
		return "", ErrExpired
	}

	return path, nil
}
