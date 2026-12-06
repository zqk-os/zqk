package hts

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// DataCell represents a cryptographically intact bundle of objects and assets.
type DataCell struct {
	RootHash  string                    `json:"root_hash"`
	Objects   map[string]map[string]any `json:"objects"`
	Manifest  map[string]string         `json:"manifest"` // ID -> Hash
	Metadata  map[string]any            `json:"metadata"`
	Signature string                    `json:"signature,omitempty"`
	PublicKey string                    `json:"public_key,omitempty"`
}

// Assemble creates a DataCell from a set of objects, calculating a Merkle-root for integrity.
func Assemble(ctx context.Context, cellID string, items []map[string]any) (*DataCell, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	cell := &DataCell{
		Objects:  make(map[string]map[string]any, len(items)),
		Manifest: make(map[string]string, len(items)),
		Metadata: make(map[string]any),
	}

	hashes := make([]string, 0, len(items))

	for _, obj := range items {
		if obj == nil {
			return nil, fmt.Errorf("object cannot be nil")
		}
		id, ok := obj[objects.FieldKeyID].(string)
		if !ok || strings.TrimSpace(id) == "" {
			return nil, fmt.Errorf("object missing ID")
		}
		if _, exists := cell.Objects[id]; exists {
			return nil, fmt.Errorf("duplicate object ID %q", id)
		}

		data, err := json.Marshal(obj)
		if err != nil {
			return nil, err
		}

		hash := fmt.Sprintf("%x", sha256.Sum256(data))
		hashes = append(hashes, hash)
		cell.Objects[id] = obj
		cell.Manifest[id] = hash
	}

	cell.RootHash = computeMerkleRootHash(hashes)

	cell.Metadata["cell_id"] = cellID
	cell.Metadata[objects.FieldKeyObjectCount] = len(cell.Objects)

	return cell, nil
}

// CellPackage writes the DataCell to a .skill Merkle-archive.
func CellPackage(ctx context.Context, cell *DataCell, outputPath string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if cell == nil {
		return fmt.Errorf("data cell cannot be nil")
	}
	if err := strutil.ErrorOnBlank(outputPath, "output path cannot be empty"); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cell, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteSecureFile(outputPath, data)
}

// Sign applies a cryptographic signature to the DataCell's RootHash.
func (c *DataCell) Sign(signer crypto.Signer) error {
	if c == nil {
		return fmt.Errorf("data cell cannot be nil")
	}
	if signer == nil {
		return fmt.Errorf("signer cannot be nil")
	}
	if err := strutil.ErrorOnBlank(c.RootHash, "cannot sign data cell with empty root hash"); err != nil {
		return err
	}
	sig, err := signer.Sign([]byte(c.RootHash))
	if err != nil {
		return err
	}
	c.Signature = sig
	c.PublicKey = signer.PublicKey()
	return nil
}

// Verify checks the integrity of a DataCell against its RootHash and verifies the signature if present.
func (c *DataCell) Verify() error {
	if c == nil {
		return fmt.Errorf("data cell cannot be nil")
	}
	if len(c.Manifest) > 0 && len(c.Manifest) != len(c.Objects) {
		return fmt.Errorf("integrity violation: manifest count (%d) does not match object count (%d)", len(c.Manifest), len(c.Objects))
	}

	hashes := make([]string, 0, len(c.Objects))
	for id, obj := range c.Objects {
		data, err := json.Marshal(obj)
		if err != nil {
			return err
		}
		objHash := fmt.Sprintf("%x", sha256.Sum256(data))
		if len(c.Manifest) > 0 {
			expectedHash, ok := c.Manifest[id]
			if !ok {
				return fmt.Errorf("integrity violation: object %q missing from manifest", id)
			}
			if subtle.ConstantTimeCompare([]byte(objHash), []byte(expectedHash)) != 1 {
				return fmt.Errorf("integrity violation: object %q hash does not match manifest", id)
			}
		}
		hashes = append(hashes, objHash)
	}

	calculatedRoot := computeMerkleRootHash(hashes)

	if subtle.ConstantTimeCompare([]byte(calculatedRoot), []byte(c.RootHash)) != 1 {
		return fmt.Errorf("integrity violation: calculated root %s does not match cell root %s", calculatedRoot, c.RootHash)
	}

	// Verify Signature if present
	if c.Signature != "" {
		if crypto.GlobalVerifier == nil {
			return fmt.Errorf("signature verification error: global verifier is nil")
		}
		valid, err := crypto.GlobalVerifier.Verify([]byte(c.RootHash), c.Signature, c.PublicKey)
		if err != nil {
			return fmt.Errorf("signature verification error: %w", err)
		}
		if !valid {
			return fmt.Errorf("invalid cell signature for public key %s", c.PublicKey)
		}
	}

	return nil
}

func computeMerkleRootHash(hashes []string) string {
	sort.Strings(hashes)
	var sb strings.Builder
	for _, h := range hashes {
		sb.WriteString(h)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(sb.String())))
}
