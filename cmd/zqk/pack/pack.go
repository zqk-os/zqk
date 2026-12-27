package packcmd

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/swarm/pack"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

// NewPackCmd creates the top-level 'zqk pack' command.
func NewPackCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewPackCommandBuilder(), &cobra.Command{})

	cmd.AddCommand(newInitCmd())
	cmd.AddCommand(newSealCmd())
	cmd.AddCommand(newValidateCmd())
	cmd.AddCommand(newManifestCmd())

	return cmd
}

func newInitCmd() *cobra.Command {
	var (
		name    string
		version string
		desc    string
	)

	cmd := &cobra.Command{
		Use:   "init [target_dir]",
		Short: "Scaffold a new holonic swarm package structure",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPackInit(cmd, args, name, version, desc)
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "Package name")
	cmd.Flags().StringVar(&version, "version", "1.0.0", "Semantic version (SemVer 2.0.0)")
	cmd.Flags().StringVar(&desc, "description", "A portable holonic swarm package", "Package description")

	return cmd
}

func runPackInit(cmd *cobra.Command, args []string, name, version, desc string) error {
	targetDir := "."
	if len(args) > 0 {
		targetDir = args[0]
		if err := fileutil.ValidateSafePath(targetDir); err != nil {
			return fmt.Errorf("invalid target directory: %w", err)
		}
	}

	if name == "" {
		name = filepath.Base(filepath.Clean(targetDir))
		if name == "." || name == "/" {
			name = "custom-swarm-pack"
		}
	}

	// Validate SemVer upfront
	if _, err := pack.ParseSemVer(version); err != nil {
		return fmt.Errorf("invalid package version: %w", err)
	}

	if err := fileutil.MkdirAll(targetDir, paths.DirPerm755); err != nil {
		return fmt.Errorf("failed to create target directory: %w", err)
	}

	templatesDir := filepath.Join(targetDir, "templates")
	if err := fileutil.MkdirAll(templatesDir, paths.DirPerm755); err != nil {
		return fmt.Errorf("failed to create templates directory: %w", err)
	}

	membranesDir := filepath.Join(targetDir, "membranes")
	if err := fileutil.MkdirAll(membranesDir, paths.DirPerm755); err != nil {
		return fmt.Errorf("failed to create membranes directory: %w", err)
	}

	manifestPath := filepath.Join(targetDir, "swarm.yaml")
	if fileutil.Exists(manifestPath) {
		return fmt.Errorf("swarm.yaml already exists at %s", manifestPath)
	}

	samplePkg := buildSampleSwarmPackage(name, version, desc)
	manifestBytes, err := yaml.Marshal(&samplePkg)
	if err != nil {
		return fmt.Errorf("failed to marshal scaffold manifest: %w", err)
	}

	if err := fileutil.WriteFileAtomic(manifestPath, manifestBytes, paths.FilePerm644); err != nil {
		return fmt.Errorf("failed to write swarm.yaml: %w", err)
	}

	// Add sample prompt template
	sampleTpl := filepath.Join(templatesDir, "eval_prompt.yaml")
	tplContent := `prompt: |
  Evaluate the system against defined requirements and record findings.
`
	if err := fileutil.WriteFileAtomic(sampleTpl, []byte(tplContent), paths.FilePerm644); err != nil {
		return fmt.Errorf("failed to write sample template: %w", err)
	}

	fmt.Fprintf(cmd.OutOrStdout(), strutil.GlyphSuccess+" Successfully scaffolded holonic swarm package %q in %s\n", name, targetDir)
	return nil
}

func buildSampleSwarmPackage(name, version, desc string) pack.SwarmPackage {
	return pack.SwarmPackage{
		Schema:      "https://zqk.dev/schemas/swarm_package_spec.schema.json",
		Name:        name,
		Version:     version,
		Description: desc,
		License:     "Apache-2.0",
		Parameters: map[string]pack.ParameterDef{
			"baseline": {
				Type:        "float",
				Default:     4.5,
				Description: "Target quality baseline",
				Required:    false,
			},
		},
		Membranes: []pack.MembraneRule{
			{Path: paths.ProcessDir + "/", Mode: "read_only"},
			{Path: filepath.ToSlash(filepath.Join(paths.ProjectDataDir, "audit")) + "/", Mode: "audit_log"},
		},
		Agents: []pack.AgentConfig{
			{
				Name:         "Lead Specialist",
				Role:         "software_engineer",
				Skills:       []string{"ASK-COMMUNITY-CODE-CRAFTSMAN"},
				SystemPrompt: "Execute tasks adhering to clean craftsmanship principles.",
			},
			{
				Name:         "Adversarial Verifier",
				Role:         "qa_auditor",
				Skills:       []string{"ASK-COMMUNITY-QA-VERIFICATION"},
				SystemPrompt: "Subject outcomes to falsifiable verification and fail-closed bounds.",
			},
		},
		Tasks: []pack.TaskConfig{
			{
				ID:    "task-evaluate",
				Title: fmt.Sprintf("Execute core evaluation for %s", name),
				Role:  "software_engineer",
			},
			{
				ID:        "task-verify",
				Title:     "Verify evaluation outcomes and certify compliance",
				Role:      "qa_auditor",
				DependsOn: []string{"task-evaluate"},
			},
		},
	}
}

func newSealCmd() *cobra.Command {
	var (
		signerID string
		keyPath  string
		pubOut   string
	)

	cmd := &cobra.Command{
		Use:   "seal [pack_dir]",
		Short: "Cryptographically seal a swarm package with Ed25519 signature",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			packDir := "."
			if len(args) > 0 {
				packDir = args[0]
			}

			var privKey ed25519.PrivateKey
			var pubKey ed25519.PublicKey
			defer func() {
				clear(privKey)
			}()

			if keyPath != "" {
				keyData, err := fileutil.ReadFile(keyPath)
				if err != nil {
					return fmt.Errorf("failed to read private key from %s: %w", keyPath, err)
				}
				keyStr := strings.TrimSpace(string(keyData))
				decoded, err := hex.DecodeString(keyStr)
				if err != nil || len(decoded) != ed25519.PrivateKeySize {
					// Fall back to raw bytes
					if len(keyData) == ed25519.PrivateKeySize {
						privKey = ed25519.PrivateKey(keyData)
					} else {
						return fmt.Errorf("invalid private key in %s (must be 64 bytes or hex-encoded)", keyPath)
					}
				} else {
					privKey = ed25519.PrivateKey(decoded)
				}
				pubKey = privKey.Public().(ed25519.PublicKey)
			} else {
				// Ephemeral/default key generation for sealing
				var err error
				pubKey, privKey, err = ed25519.GenerateKey(rand.Reader)
				if err != nil {
					return fmt.Errorf("failed to generate Ed25519 key: %w", err)
				}
			}

			if pubOut != "" {
				pubHex := hex.EncodeToString(pubKey)
				if err := fileutil.WriteFileAtomic(pubOut, []byte(pubHex), paths.FilePerm644); err != nil {
					return fmt.Errorf("failed to write public key to %s: %w", pubOut, err)
				}
			}

			integrity, err := pack.SealPack(packDir, privKey, signerID)
			if err != nil {
				return fmt.Errorf("failed to seal swarm package: %w", err)
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, strutil.GlyphSuccess+" Cryptographically sealed pack in %s\n", packDir)
			fmt.Fprintf(out, "  Signer:  %s\n", integrity.SignerID)
			fmt.Fprintf(out, "  Digest:  %s\n", integrity.ContentDigest)
			fmt.Fprintf(out, "  Pubkey:  %s\n", hex.EncodeToString(pubKey))
			return nil
		},
	}

	cmd.Flags().StringVar(&signerID, "signer-id", "support@zqkos.com", "Signer identity or email")
	cmd.Flags().StringVar(&keyPath, "key", "", "Path to Ed25519 private key (optional)")
	cmd.Flags().StringVar(&pubOut, "pubkey-out", "", "Path to write public key hex (optional)")

	return cmd
}

type packValidateResult struct {
	Name           string `json:"name" yaml:"name"`
	Version        string `json:"version" yaml:"version"`
	Valid          bool   `json:"valid" yaml:"valid"`
	Sealed         bool   `json:"sealed" yaml:"sealed"`
	ContentDigest  string `json:"content_digest,omitempty" yaml:"content_digest,omitempty"`
	SignerID       string `json:"signer_id,omitempty" yaml:"signer_id,omitempty"`
	KeyTrust       string `json:"key_trust,omitempty" yaml:"key_trust,omitempty"`
	KeyFingerprint string `json:"key_fingerprint,omitempty" yaml:"key_fingerprint,omitempty"`
}

func newValidateCmd() *cobra.Command {
	var (
		keyPath string
		format  string
	)

	cmd := &cobra.Command{
		Use:   "validate [pack_dir]",
		Short: "Validate swarm package schema, SemVer, Merkle digest, and cryptographic signature",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPackValidate(cmd, args, keyPath, format)
		},
	}

	cmd.Flags().StringVar(&keyPath, "key", "", "Path to Ed25519 public key for signature verification (optional)")
	cmd.Flags().StringVarP(&format, "format", "f", "text", "Output format (text|json|yaml)")

	return cmd
}

func runPackValidate(cmd *cobra.Command, args []string, keyPath, format string) error {
	packDir := "."
	if len(args) > 0 {
		packDir = args[0]
	}

	manifestPath := filepath.Join(packDir, "swarm.yaml")
	pkg, err := pack.LoadManifestFile(manifestPath)
	if err != nil {
		return fmt.Errorf("package validation failed: %w", err)
	}

	pubKey, err := loadValidatePublicKey(keyPath)
	if err != nil {
		return err
	}

	res := packValidateResult{
		Name:    pkg.Name,
		Version: pkg.Version,
		Valid:   true,
	}
	if pkg.Integrity != nil {
		if _, err := pack.VerifyPackIntegrity(packDir, pubKey); err != nil {
			return fmt.Errorf("integrity verification failed: %w", err)
		}
		res.Sealed = true
		res.ContentDigest = pkg.Integrity.ContentDigest
		res.SignerID = pkg.Integrity.SignerID
		if len(pubKey) > 0 {
			sum := sha256.Sum256(pubKey)
			res.KeyTrust = "trusted_key"
			res.KeyFingerprint = "sha256:" + hex.EncodeToString(sum[:8])
		} else {
			res.KeyTrust = "unverified_no_trusted_key"
		}
	} else if len(pubKey) > 0 {
		return fmt.Errorf("integrity verification failed: --key was provided but pack %s is unsealed", pkg.Name)
	}

	return renderPackValidateOutput(cmd, res, format)
}

func loadValidatePublicKey(keyPath string) (ed25519.PublicKey, error) {
	if keyPath == "" {
		return nil, nil
	}
	keyData, err := fileutil.ReadFile(keyPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read public key from %s: %w", keyPath, err)
	}
	keyStr := strings.TrimSpace(string(keyData))
	decoded, err := hex.DecodeString(keyStr)
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		if len(keyData) == ed25519.PublicKeySize {
			return ed25519.PublicKey(keyData), nil
		}
		return nil, fmt.Errorf("invalid public key (must be 32 bytes or hex-encoded)")
	}
	return ed25519.PublicKey(decoded), nil
}

func renderPackValidateOutput(cmd *cobra.Command, res packValidateResult, format string) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text":
		// Fall through to text output below.
	case "json":
		raw, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), string(raw))
		return nil
	case "yaml", "yml":
		raw, err := yaml.Marshal(res)
		if err != nil {
			return err
		}
		fmt.Fprint(cmd.OutOrStdout(), string(raw))
		return nil
	default:
		return fmt.Errorf("unsupported format %q (expected text, json, or yaml)", format)
	}

	out := cmd.OutOrStdout()
	if res.Sealed {
		if res.KeyTrust == "trusted_key" {
			fmt.Fprintf(out, strutil.GlyphSuccess+" Swarm package %s v%s is valid and SEALED (%s) — signature verified with trusted key %s (signer: %s)\n", res.Name, res.Version, res.ContentDigest, res.KeyFingerprint, res.SignerID)
		} else {
			fmt.Fprintf(out, strutil.GlyphSuccess+" Swarm package %s v%s is valid and SEALED (%s) — digest verified, no external trusted --key supplied (signer: %s)\n", res.Name, res.Version, res.ContentDigest, res.SignerID)
		}
	} else {
		fmt.Fprintf(out, strutil.GlyphWarning+" Swarm package %s v%s is semantically valid but UNSEALED\n", res.Name, res.Version)
	}
	return nil
}

func newManifestCmd() *cobra.Command {
	var (
		name     string
		version  string
		desc     string
		author   string
		license  string
		cellType string
		metric   string
		target   string
		outPath  string
	)

	cmd := &cobra.Command{
		Use:     "manifest",
		Aliases: []string{"draft"},
		Short:   "Generate a draft swarm package manifest (swarm.yaml)",
		RunE: func(cmd *cobra.Command, args []string) error {
			manifestBytes, err := pack.DraftSwarmManifestYAML(pack.SwarmDraftOptions{
				Name:            name,
				Version:         version,
				Description:     desc,
				Author:          author,
				License:         license,
				CellType:        cellType,
				GoalMetric:      metric,
				GoalTarget:      target,
				GoalDescription: desc,
			})
			if err != nil {
				return err
			}

			if outPath == "" || outPath == "-" {
				fmt.Fprint(cmd.OutOrStdout(), string(manifestBytes))
				return nil
			}

			if err := fileutil.WriteFileAtomic(outPath, manifestBytes, paths.FilePerm644); err != nil {
				return fmt.Errorf("failed to write manifest to %s: %w", outPath, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), strutil.GlyphSuccess+" Successfully wrote swarm manifest to %s\n", outPath)
			return nil
		},
	}

	cmd.Flags().StringVarP(&outPath, "output", "o", "-", "Output file path, or '-' for stdout")
	cmd.Flags().StringVar(&name, "name", "custom-swarm", "Package name")
	cmd.Flags().StringVar(&version, "version", "1.0.0", "Semantic version (SemVer 2.0.0)")
	cmd.Flags().StringVar(&desc, "description", "", "Package description")
	cmd.Flags().StringVar(&author, "author", "zqk-community", "Author")
	cmd.Flags().StringVar(&license, "license", "Apache-2.0", "License")
	cmd.Flags().StringVar(&cellType, "cell-type", "", "Cellular archetype (neuron, muscle, heart, lungs)")
	cmd.Flags().StringVar(&metric, "goal-metric", "", "Goal metric")
	cmd.Flags().StringVar(&target, "goal-target", "", "Goal target")

	return cmd
}
