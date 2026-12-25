// Package stamping provides unstable cryptographic utilities for agent claim
// provenance stamping. This package is under pkg/internal/stamping and may
// change without notice; external consumers must not import it directly.
package stamping

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"

	"github.com/golang-jwt/jwt/v5"

	"github.com/zqk-os/zqk/pkg/agent"
)

// ErrInvalidMethod is returned when a token uses an unexpected signing method.
var ErrInvalidMethod = errors.New("unexpected signing method")

// ErrInvalidPublicKeySize is returned when the decoded public key has the wrong length.
var ErrInvalidPublicKeySize = errors.New("invalid public key size")

// ErrInvalidPrivateKeySize is returned when the private key has the wrong length.
var ErrInvalidPrivateKeySize = errors.New("invalid private key size")

// ErrInvalidStamp is returned when a stamp cannot be parsed or verified.
var ErrInvalidStamp = errors.New("invalid stamp")

// GenerateStamp creates a new JWT stamp signed with the given ed25519 private key
// and claims payload.
func GenerateStamp(privateKey ed25519.PrivateKey, claims jwt.MapClaims) (string, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("%w: got %d, expected %d", ErrInvalidPrivateKeySize, len(privateKey), ed25519.PrivateKeySize)
	}
	if claims == nil {
		claims = jwt.MapClaims{}
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	return token.SignedString(privateKey)
}

// VerifyStamp verifies a JWT stamp using the provided public key and returns its claims.
func VerifyStamp(stamp string, publicKey ed25519.PublicKey) (jwt.MapClaims, error) {
	if len(publicKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: got %d, expected %d", ErrInvalidPublicKeySize, len(publicKey), ed25519.PublicKeySize)
	}
	if strings.TrimSpace(stamp) == "" {
		return nil, ErrInvalidStamp
	}
	authentic := jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()})

	token, err := jwt.Parse(stamp, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodEd25519); !ok {
			return nil, fmt.Errorf("%w: %v", ErrInvalidMethod, token.Header["alg"])
		}
		return publicKey, nil
	}, authentic)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidStamp, err)
	}
	return verifiedMapClaims(token)
}

func verifiedMapClaims(token *jwt.Token) (jwt.MapClaims, error) {
	if token == nil || !token.Valid {
		return nil, ErrInvalidStamp
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return nil, ErrInvalidStamp
	}
	return claims, nil
}

// GetAuthorizedPublicKey returns the authorized public key for verifying stamps.
func GetAuthorizedPublicKey() (ed25519.PublicKey, error) {
	return agent.GetAuthorizedPublicKey()
}
