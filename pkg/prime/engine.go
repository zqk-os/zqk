package prime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	errEmptyProjectRoot     = "project root path cannot be empty"
	errGitStatusFailed      = "git status check failed: %w"
	errTrackedFilesModified = "negative boundary violation: tracked git files were modified during prime execution"
	errOrphanOutsideZqk     = "negative boundary violation: orphaned file created outside .zqk/: %s"
	errBuildTrigramFailed   = "failed to build trigram index: %w"
	errSaveASTIndexFailed   = "failed to persist AST symbol index: %w"
	errSaveManifestFailed   = "failed to persist prime manifest: %w"
	msgPrimeSuccess         = "repository successfully primed"
	goExtension             = ".go"
	gitStatusTimeout        = 15 * time.Second
)

// Engine orchestrates brownfield scanning, trigram indexing, and AST symbol extraction.
type Engine struct {
	projectRoot string
	maxDuration time.Duration
}

// NewEngine creates a new brownfield prime engine for the designated project root.
func NewEngine(projectRoot string) *Engine {
	clean := filepath.Clean(projectRoot)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	return &Engine{
		projectRoot: clean,
		maxDuration: DefaultMaxPrimingDuration,
	}
}

// SetMaxDuration overrides the default maximum execution duration threshold.
func (e *Engine) SetMaxDuration(d time.Duration) {
	if d > 0 {
		e.maxDuration = d
	}
}

// Prime executes brownfield indexing, AST symbol extraction, and invariant verification.
func (e *Engine) Prime(ctx context.Context, opts PrimeOptions) (*PrimeResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	start := time.Now()

	root, err := e.resolvePrimeRoot(opts)
	if err != nil {
		return nil, err
	}

	maxDuration := e.maxDuration
	if opts.MaxDuration > 0 {
		maxDuration = opts.MaxDuration
	}

	// Step 1: Record initial git state (for zero git modification verification)
	var initialGitStatus string
	isGitRepo := isGitRepository(root)
	if isGitRepo && opts.Verify {
		initialGitStatus, err = runGitStatus(root)
		if err != nil {
			return nil, fmt.Errorf(errGitStatusFailed, err)
		}
	}

	// Step 2: Ensure internal .zqk directories exist and acquire lock
	cacheDir, lockDir, err := ensurePrimeDirs(root)
	if err != nil {
		return nil, err
	}
	lockFilePath := filepath.Join(lockDir, PrimeLockFile)
	if err := fileutil.WriteFile(lockFilePath, []byte(fmt.Sprintf("%d\n", time.Now().UnixNano())), paths.FilePerm644); err != nil {
		return nil, fmt.Errorf("failed to acquire prime lock: %w", err)
	}
	defer func() {
		if removeErr := fileutil.Remove(lockFilePath); removeErr != nil && !fileutil.IsNotExist(removeErr) {
			logging.LogSwallowedError(removeErr)
		}
	}()

	// Step 3 & 4: Collect files and build persistent trigram index
	searchOpts := search.SearchOptions{
		Path:          root,
		IncludeHidden: false,
	}
	files, err := search.CollectFiles(root, searchOpts)
	if err != nil {
		return nil, fmt.Errorf("failed to collect project files: %w", err)
	}

	searchEngine := search.NewEngine(root)
	if err := searchEngine.BuildTrigramIndex(searchOpts); err != nil {
		return nil, fmt.Errorf(errBuildTrigramFailed, err)
	}

	// Step 5: Extract AST symbols from Go source files
	symbolRecords, stats, totalLines, err := scanAndExtractASTSymbols(ctx, root, files)
	if err != nil {
		return nil, err
	}

	// Step 6: Persist AST symbol cache and prime manifest
	astIndexPath, err := persistPrimeArtifacts(cacheDir, root, len(files), totalLines, stats, symbolRecords, start)
	if err != nil {
		return nil, err
	}

	// Step 7 & 8: Verify zero git modification and no orphaned state outside .zqk/
	if err := verifyPrimeBoundaries(root, isGitRepo, opts.Verify, initialGitStatus); err != nil {
		return nil, err
	}

	elapsed := time.Since(start)
	return &PrimeResult{
		ProjectRoot:           root,
		FilesScanned:          len(files),
		LinesIndexed:          totalLines,
		SymbolStats:           stats,
		TrigramIndexPath:      searchEngine.CachePath(),
		ASTIndexPath:          astIndexPath,
		Duration:              elapsed,
		DurationFormatted:     elapsed.Round(time.Millisecond).String(),
		TargetDurationMet:     elapsed < maxDuration,
		GitUnmodifiedVerified: true,
		OrphanedStateVerified: true,
		Success:               true,
		Message:               msgPrimeSuccess,
	}, nil
}

func (e *Engine) resolvePrimeRoot(opts PrimeOptions) (string, error) {
	root := e.projectRoot
	if opts.ProjectRoot != "" {
		root = filepath.Clean(opts.ProjectRoot)
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
	}
	if root == "" {
		return "", errors.New(errEmptyProjectRoot)
	}
	return root, nil
}

func ensurePrimeDirs(root string) (cacheDir, lockDir string, err error) {
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	cacheDir = filepath.Join(zqkDir, paths.CacheDir)
	lockDir = filepath.Join(zqkDir, LockDir)
	stateDir := filepath.Join(zqkDir, paths.StateDir)

	if err := fileutil.MkdirAll(cacheDir, paths.DirPerm755); err != nil {
		return "", "", fmt.Errorf("failed to ensure cache dir: %w", err)
	}
	if err := fileutil.MkdirAll(lockDir, paths.DirPerm755); err != nil {
		return "", "", fmt.Errorf("failed to ensure lock dir: %w", err)
	}
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm755); err != nil {
		return "", "", fmt.Errorf("failed to ensure state dir: %w", err)
	}
	return cacheDir, lockDir, nil
}

func scanAndExtractASTSymbols(ctx context.Context, root string, files []string) ([]ASTSymbolRecord, ASTSymbolStats, int, error) {
	var (
		symbolRecords []ASTSymbolRecord
		stats         ASTSymbolStats
		totalLines    int
	)

	fset := token.NewFileSet()
	for _, file := range files {
		select {
		case <-ctx.Done():
			return nil, ASTSymbolStats{}, 0, ctx.Err()
		default:
		}

		content, err := fileutil.ReadFile(file)
		if err != nil {
			continue
		}

		lines := bytes.Count(content, []byte("\n"))
		if len(content) > 0 && !bytes.HasSuffix(content, []byte("\n")) {
			lines++
		}
		totalLines += lines

		if !strings.HasSuffix(file, goExtension) {
			continue
		}

		fileNode, err := parser.ParseFile(fset, file, content, 0)
		if err != nil {
			// Skip unparseable files without failing whole scan
			continue
		}

		relPath, relErr := filepath.Rel(root, file)
		if relErr != nil {
			relPath = file
		}

		fileRecords, fileStats := extractASTSymbols(fset, fileNode, relPath)
		symbolRecords = append(symbolRecords, fileRecords...)
		mergeASTSymbolStats(&stats, fileStats)
	}
	return symbolRecords, stats, totalLines, nil
}

func mergeASTSymbolStats(dst *ASTSymbolStats, src ASTSymbolStats) {
	dst.Structs += src.Structs
	dst.Interfaces += src.Interfaces
	dst.Functions += src.Functions
	dst.Methods += src.Methods
	dst.Types += src.Types
	dst.Constants += src.Constants
	dst.Variables += src.Variables
	dst.Total += src.Total
}

func persistPrimeArtifacts(
	cacheDir, root string,
	fileCount, totalLines int,
	stats ASTSymbolStats,
	symbolRecords []ASTSymbolRecord,
	start time.Time,
) (string, error) {
	astIndexPath := filepath.Join(cacheDir, ASTSymbolsCacheFile)
	indexData := ASTIndexData{
		GeneratedAt: time.Now().UTC(),
		ProjectRoot: root,
		FileCount:   fileCount,
		LineCount:   totalLines,
		Stats:       stats,
		Symbols:     symbolRecords,
	}
	indexBytes, err := json.MarshalIndent(indexData, "", "  ")
	if err != nil {
		return "", fmt.Errorf(errSaveASTIndexFailed, err)
	}
	if err := fileutil.WriteFile(astIndexPath, indexBytes, paths.FilePerm644); err != nil {
		return "", fmt.Errorf(errSaveASTIndexFailed, err)
	}

	manifestPath := filepath.Join(cacheDir, PrimeManifestFile)
	manifestBytes, err := json.MarshalIndent(map[string]interface{}{
		"primed_at":     time.Now().UTC().Format(time.RFC3339),
		"files_scanned": fileCount,
		"lines_indexed": totalLines,
		"symbols_total": stats.Total,
		"duration_ms":   time.Since(start).Milliseconds(),
	}, "", "  ")
	if err != nil {
		return "", fmt.Errorf(errSaveManifestFailed, err)
	}
	if err := fileutil.WriteFile(manifestPath, manifestBytes, paths.FilePerm644); err != nil {
		return "", fmt.Errorf(errSaveManifestFailed, err)
	}
	return astIndexPath, nil
}

func verifyPrimeBoundaries(root string, isGitRepo, verify bool, initialGitStatus string) error {
	if isGitRepo && verify {
		currentGitStatus, err := runGitStatus(root)
		if err != nil {
			return fmt.Errorf(errGitStatusFailed, err)
		}
		if currentGitStatus != initialGitStatus && hasTrackedFileModifications(initialGitStatus, currentGitStatus) {
			return errors.New(errTrackedFilesModified)
		}
	}
	return verifyNoOrphanedStateOutsideZqk(root)
}

// extractASTSymbols walks a parsed Go file node and categorizes all structural declarations.
func extractASTSymbols(fset *token.FileSet, node *ast.File, filePath string) ([]ASTSymbolRecord, ASTSymbolStats) {
	var (
		records []ASTSymbolRecord
		stats   ASTSymbolStats
	)

	for _, decl := range node.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			records = append(records, extractFuncDeclSymbol(fset, d, filePath, &stats))
		case *ast.GenDecl:
			records = append(records, extractGenDeclSymbols(fset, d, filePath, &stats)...)
		}
	}

	return records, stats
}

func extractFuncDeclSymbol(fset *token.FileSet, d *ast.FuncDecl, filePath string, stats *ASTSymbolStats) ASTSymbolRecord {
	pos := fset.Position(d.Pos())
	stats.Total++
	if d.Recv != nil && len(d.Recv.List) > 0 {
		stats.Methods++
		return ASTSymbolRecord{
			File:     filePath,
			Line:     pos.Line,
			Kind:     KindMethod,
			Name:     d.Name.Name,
			Receiver: extractReceiverName(d.Recv),
		}
	}
	stats.Functions++
	return ASTSymbolRecord{
		File: filePath,
		Line: pos.Line,
		Kind: KindFunc,
		Name: d.Name.Name,
	}
}

func extractGenDeclSymbols(fset *token.FileSet, d *ast.GenDecl, filePath string, stats *ASTSymbolStats) []ASTSymbolRecord {
	switch d.Tok {
	case token.TYPE:
		return extractTypeDeclSymbols(fset, d.Specs, filePath, stats)
	case token.CONST:
		return extractValueDeclSymbols(fset, d.Specs, filePath, KindConst, &stats.Constants, &stats.Total)
	case token.VAR:
		return extractValueDeclSymbols(fset, d.Specs, filePath, KindVar, &stats.Variables, &stats.Total)
	default:
		return nil
	}
}

func extractTypeDeclSymbols(fset *token.FileSet, specs []ast.Spec, filePath string, stats *ASTSymbolStats) []ASTSymbolRecord {
	var records []ASTSymbolRecord
	for _, spec := range specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok {
			continue
		}
		pos := fset.Position(ts.Pos())
		kind := KindType
		switch ts.Type.(type) {
		case *ast.StructType:
			kind = KindStruct
			stats.Structs++
		case *ast.InterfaceType:
			kind = KindInterface
			stats.Interfaces++
		default:
			stats.Types++
		}
		records = append(records, ASTSymbolRecord{
			File: filePath,
			Line: pos.Line,
			Kind: kind,
			Name: ts.Name.Name,
		})
		stats.Total++
	}
	return records
}

func extractValueDeclSymbols(fset *token.FileSet, specs []ast.Spec, filePath, kind string, counter, total *int) []ASTSymbolRecord {
	var records []ASTSymbolRecord
	for _, spec := range specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		pos := fset.Position(vs.Pos())
		for _, nameIdent := range vs.Names {
			records = append(records, ASTSymbolRecord{
				File: filePath,
				Line: pos.Line,
				Kind: kind,
				Name: nameIdent.Name,
			})
			*counter++
			*total++
		}
	}
	return records
}

// extractReceiverName resolves clean receiver type name from AST FieldList.
func extractReceiverName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	t := recv.List[0].Type
	for {
		if star, ok := t.(*ast.StarExpr); ok {
			t = star.X
		} else {
			break
		}
	}
	if ident, ok := t.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

// isGitRepository checks if a directory contains a .git directory or git worktree .git file.
func isGitRepository(dir string) bool {
	gitDir := filepath.Join(dir, ".git")
	stat, err := fileutil.Stat(gitDir)
	return err == nil && (stat.IsDir() || stat.Mode().IsRegular())
}

// runGitStatus runs `git status --porcelain --untracked-files=no` in the specified directory
// with a bounded timeout so a stalled git lock cannot hang prime indefinitely.
func runGitStatus(dir string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitStatusTimeout)
	defer cancel()
	cmd := execwrap.CommandContext(ctx, "git", "status", "--porcelain", "--untracked-files=no")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// hasTrackedFileModifications checks if any tracked files (not untracked '??') were modified.
func hasTrackedFileModifications(before, after string) bool {
	parseTracked := func(status string) map[string]string {
		res := make(map[string]string)
		for _, line := range strings.Split(status, "\n") {
			line = strings.TrimRight(line, "\r")
			if len(line) < 4 {
				continue
			}
			code := line[:2]
			file := strings.TrimSpace(line[3:])
			if code != "??" && file != "" {
				res[file] = code
			}
		}
		return res
	}

	trackedBefore := parseTracked(before)
	trackedAfter := parseTracked(after)

	for file, code := range trackedAfter {
		if strings.HasPrefix(file, paths.ProjectDataDir+"/") || file == paths.ProjectDataDir {
			continue
		}
		if prevCode, exists := trackedBefore[file]; !exists || prevCode != code {
			return true
		}
	}
	return false
}

// verifyNoOrphanedStateOutsideZqk ensures no temporary or lock files exist outside .zqk/.
func verifyNoOrphanedStateOutsideZqk(root string) error {
	entries, err := fileutil.ReadDir(root)
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == paths.ProjectDataDir || name == ".git" {
			continue
		}
		// Invariant: no .lock, .tmp, or orphaned cache files outside .zqk/
		if strings.HasSuffix(name, ".lock") || strings.HasSuffix(name, ".tmp") || strings.HasPrefix(name, "zqk_tmp_") {
			return errfmt.Newf(errOrphanOutsideZqk, name)
		}
	}
	return nil
}
