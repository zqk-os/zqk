package paths

import (
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// MCPServeArgs is the product CLI subcommand that starts stdio MCP.
// There is no separate brand-mcp sidecar in the community kernel.
var MCPServeArgs = []string{"mcp", "serve"}

// ResolveProductCLI locates the branded product executable.
//
// Precedence:
//  1. BIN env (operator override) when the path exists
//  2. STABLE_BINARY_PATH env when the path exists
//  3. cli.binary_path from brand settings when it exists
//  4. running executable when it is not a test/go-build binary
//  5. project-local bin/<executable> and stable images
//  6. PATH lookup of brand.ExecutableName()
//  7. brand.ExecutableName() as a PATH name (not a cwd-relative ./bin guess)
var productCLIs stampmemo.Table[string] // keyed by projectRoot + BIN/STABLE env (closed per process)

func ResolveProductCLI(projectRoot string) string {
	root := strings.TrimSpace(projectRoot)
	key := root + "\x00" + strings.TrimSpace(zqkenv.Bin().Get()) + "\x00" + strings.TrimSpace(zqkenv.StableBinaryPath().Get())
	path, err := productCLIs.Load(key, stampmemo.OfAll(ProductCLICandidates(root)...), func() (string, error) {
		return resolveProductCLI(root), nil
	})
	if err != nil {
		fileutil.ObserveSwallowedError(err)
		return resolveProductCLI(root)
	}
	return path
}

func resolveProductCLI(projectRoot string) string {
	if bin := strings.TrimSpace(zqkenv.Bin().Get()); bin != emptyValue && existingFile(bin) {
		return bin
	}
	if stable := strings.TrimSpace(zqkenv.StableBinaryPath().Get()); stable != emptyValue && existingFile(stable) {
		return stable
	}

	root := strings.TrimSpace(projectRoot)
	if root == emptyValue {
		root = ResolveProjectRoot(".")
	}
	if root != emptyValue {
		if configured := strings.TrimSpace(LoadBrandCLIBinaryPath(root)); configured != emptyValue {
			candidate := configured
			if !filepath.IsAbs(configured) {
				candidate = filepath.Join(root, configured)
			}
			if existingFile(candidate) {
				return candidate
			}
		}
	}

	if !zqkenv.IsInTest() {
		if self, err := fileutil.Executable(); err == nil && strings.TrimSpace(self) != emptyValue && !isUnsafeProductCLI(self) {
			return self
		}
	}

	if root != emptyValue {
		for _, candidate := range ProductCLICandidates(root) {
			if IsHostCompatibleBinary(candidate) {
				return candidate
			}
		}
	}

	exe := brand.ExecutableName()
	if p, err := exec.LookPath(exe); err == nil {
		return p
	}
	return exe
}

// ProductCLICandidates returns on-disk locations for the branded CLI under projectRoot.
// Does not include cwd-relative guesses or a separate *-mcp sidecar.
func ProductCLICandidates(projectRoot string) []string {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil
	}
	exe := brand.ExecutableName()
	stable := StableBinaryName()
	seen := make(map[string]struct{}, 6)
	add := func(cands []string, p string) []string {
		if p == emptyValue {
			return cands
		}
		if _, ok := seen[p]; ok {
			return cands
		}
		seen[p] = struct{}{}
		return append(cands, p)
	}
	var out []string
	out = add(out, RepoBinPath(projectRoot))
	out = add(out, StableBinaryPath(projectRoot))
	out = add(out, RepoStableBinaryPath(projectRoot))
	out = add(out, filepath.Join(projectRoot, RepoBinDir, exe))
	out = add(out, filepath.Join(projectRoot, exe))
	if stable != exe {
		out = add(out, filepath.Join(projectRoot, RepoBinDir, stable))
	}
	return out
}

// MCPServeArgv returns argv for a stdio MCP server.
// override, when set, is a command line (binary plus optional args) from the caller.
func MCPServeArgv(override, projectRoot string) (string, []string) {
	if parts := strings.Fields(strings.TrimSpace(override)); len(parts) > 0 {
		return parts[0], parts[1:]
	}
	return ResolveProductCLI(projectRoot), append([]string(nil), MCPServeArgs...)
}

// MCPServeCommandLine joins MCPServeArgv for callers that still pass a single string
// into a Fields-splitting executor.
func MCPServeCommandLine(override, projectRoot string) string {
	name, args := MCPServeArgv(override, projectRoot)
	if len(args) == 0 {
		return name
	}
	return strings.Join(append([]string{name}, args...), " ")
}

func existingFile(path string) bool {
	if strings.TrimSpace(path) == emptyValue {
		return false
	}
	info, err := fileutil.Stat(path)
	return err == nil && !info.IsDir()
}

// IsHostCompatibleBinary reports whether path exists as a non-directory file
// and does not carry a foreign-OS executable magic header (e.g. Mach-O on Linux
// or ELF on macOS/Windows), so shared host/container checkouts fall back cleanly.
func IsHostCompatibleBinary(path string) bool {
	if !existingFile(path) {
		return false
	}
	f, err := fileutil.Open(path)
	if err != nil {
		return false
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			fileutil.ObserveSwallowedError(closeErr)
		}
	}()

	var hdr [4]byte
	n, readErr := io.ReadFull(f, hdr[:])
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		return false
	}
	if n >= 4 {
		// ELF executable: foreign on macOS and Windows.
		if hdr[0] == 0x7f && hdr[1] == 'E' && hdr[2] == 'L' && hdr[3] == 'F' {
			return runtime.GOOS != "darwin" && runtime.GOOS != "windows"
		}
		// Mach-O 32/64-bit or fat/universal binary: foreign outside macOS.
		if (hdr[0] == 0xfe && hdr[1] == 0xed && hdr[2] == 0xfa && (hdr[3] == 0xce || hdr[3] == 0xcf)) ||
			((hdr[0] == 0xce || hdr[0] == 0xcf) && hdr[1] == 0xfa && hdr[2] == 0xed && hdr[3] == 0xfe) ||
			(hdr[0] == 0xca && hdr[1] == 0xfe && hdr[2] == 0xba && hdr[3] == 0xbe) {
			return runtime.GOOS == "darwin"
		}
	}
	if n >= 2 && hdr[0] == 'M' && hdr[1] == 'Z' {
		return runtime.GOOS == "windows"
	}
	return true
}

func isUnsafeProductCLI(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return strings.HasSuffix(base, ".test") ||
		base == "main" ||
		base == "main.exe" ||
		strings.Contains(path, "go-build") ||
		strings.Contains(path, "___go_build")
}
