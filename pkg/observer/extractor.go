package observer

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/process"
)

// Extractor parses source files and extracts structured entities (functions, types, etc.).
// Implementations are language-specific (e.g. Go via go/ast, others via tree-sitter later).
type Extractor interface {
	// Language returns the language code this extractor handles (e.g. "go").
	Language() string
	// ExtractFile parses a single file and returns entities and any parse errors.
	ExtractFile(ctx context.Context, path string, content []byte) ([]Entity, error)
	// FileSuffix returns the file suffix this extractor handles (e.g. ".go").
	FileSuffix() string
}

// ExtractFromDir walks dir (using fs.FS) and runs the appropriate extractor for each file,
// collecting all entities and errors. It uses extractors to dispatch by language.
func ExtractFromDir(ctx context.Context, fsys fs.FS, dir string, extractors []Extractor) (*ExtractResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if fsys == nil {
		fsys = os.DirFS(dir)
		dir = "."
	}

	suffixToExtractor := make(map[string]Extractor, len(extractors))
	for _, ex := range extractors {
		suffixToExtractor[ex.FileSuffix()] = ex
	}

	files, err := collectSourceFiles(ctx, fsys, dir, suffixToExtractor)
	if err != nil {
		return nil, err
	}

	entitiesResults := make([][]Entity, len(files))
	errorsResults := make([][]ExtractError, len(files))

	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var processErr error
	var errOnce sync.Once
	onErr := func(err error) {
		if err != nil {
			errOnce.Do(func() {
				processErr = err
				cancel()
			})
		}
	}

	wg := spawnExtractWorkers(execCtx, fsys, files, suffixToExtractor, entitiesResults, errorsResults, onErr)
	if err := waitForExtraction(ctx, wg); err != nil {
		return nil, err
	}
	if processErr != nil {
		return nil, processErr
	}

	return aggregateExtractResults(entitiesResults, errorsResults), nil
}

func collectSourceFiles(ctx context.Context, fsys fs.FS, dir string, suffixToExtractor map[string]Extractor) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	process.TouchMeaningfulActivity()
	var files []string
	err := fs.WalkDir(fsys, dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if d.IsDir() {
			name := d.Name()
			if path != "." && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "to-investigate" || name == "bin" || name == "obj") {
				return fs.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		if _, ok := suffixToExtractor[ext]; ok {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return files, nil
}

func extractFileWorker(ctx context.Context, fsys fs.FS, path string, ex Extractor) ([]Entity, []ExtractError) {
	content, readErr := fs.ReadFile(fsys, path)
	if readErr != nil {
		return nil, []ExtractError{{File: path, Msg: readErr.Error()}}
	}
	fileEntities, parseErr := ex.ExtractFile(ctx, path, content)
	if parseErr != nil {
		return nil, []ExtractError{{File: path, Msg: parseErr.Error()}}
	}
	return fileEntities, nil
}

func spawnExtractWorkers(
	execCtx context.Context,
	fsys fs.FS,
	files []string,
	suffixToExtractor map[string]Extractor,
	entitiesResults [][]Entity,
	errorsResults [][]ExtractError,
	onErr func(error),
) *sync.WaitGroup {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 10) // 10 concurrent extractors
	var processed int32
	total := int32(len(files)) //nolint:gosec // G115: workspace file count fits int32 progress counter

	for i, path := range files {
		i, path := i, path
		select {
		case <-execCtx.Done():
		default:
		}

		sem <- struct{}{}
		goroutinelabels.NewGoroutine("extractor", "parsing AST").
			WithContext(execCtx).
			WithWaitGroup(&wg).
			WithPreCleanup(func() { <-sem }).
			WithErrorHandler(onErr).
			WithPanicHandler(func(r interface{}) {
				onErr(fmt.Errorf("panic: %v", r))
			}).
			StartWithContext(execCtx, func(ctx context.Context) error {
				entities, errs := extractFileWorker(ctx, fsys, path, suffixToExtractor[filepath.Ext(path)])
				entitiesResults[i] = entities
				errorsResults[i] = errs

				p := atomic.AddInt32(&processed, 1)
				process.TouchMeaningfulActivity()
				if p%50 == 0 || p == total {
					logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info(fmt.Sprintf("Extracting AST: %d/%d files", p, total)).Log()
				}
				return nil
			})
	}
	return &wg
}

func waitForExtraction(ctx context.Context, wg *sync.WaitGroup) error {
	waitDone := make(chan struct{})
	goroutinelabels.NewGoroutine("wait_group", "waiting for extractors").
		WithCleanup(func() { close(waitDone) }).
		WithPanicHandler(func(r interface{}) {}).
		StartSimple(func() { wg.Wait() })

	pulseTicker := time.NewTicker(2 * time.Second)
	defer pulseTicker.Stop()

	extractTimer := time.NewTimer(15 * time.Minute)
	defer extractTimer.Stop()

	for {
		select {
		case <-waitDone:
			if err := ctx.Err(); err != nil {
				return err
			}
			return nil
		case <-pulseTicker.C:
			process.TouchMeaningfulActivity()
		case <-extractTimer.C:
			return fmt.Errorf("AST extraction timeout")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func aggregateExtractResults(entitiesResults [][]Entity, errorsResults [][]ExtractError) *ExtractResult {
	out := &ExtractResult{}
	for _, entities := range entitiesResults {
		if len(entities) > 0 {
			out.Entities = append(out.Entities, entities...)
		}
	}
	for _, errs := range errorsResults {
		if len(errs) > 0 {
			out.Errors = append(out.Errors, errs...)
		}
	}
	return out
}
