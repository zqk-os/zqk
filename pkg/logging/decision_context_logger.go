package logging

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// decisionContextLogger implements Logger and uses LoggingDecisionContext
// to make context-aware decisions about routing, filtering, and destinations
type decisionContextLogger struct {
	router      *LogRouter
	decisionCtx *pkgctx.LoggingDecisionContext
	loggingCtx  *pkgctx.LoggingContext
	projectRoot string
	fields      map[string]any
	ctx         context.Context
	destOwner   *decisionContextLogger

	// Cache of dynamically created destinations
	destCache map[string]*destination
	destMu    sync.RWMutex
}

func (dcl *decisionContextLogger) rootLogger() *decisionContextLogger {
	if dcl == nil {
		return nil
	}
	if dcl.destOwner != nil {
		return dcl.destOwner
	}
	return dcl
}

func (dcl *decisionContextLogger) destStore() (*sync.RWMutex, *map[string]*destination) {
	root := dcl.rootLogger()
	return &root.destMu, &root.destCache
}

func (dcl *decisionContextLogger) effectiveContext() context.Context {
	if dcl.ctx != nil {
		return dcl.ctx
	}
	if dcl.decisionCtx != nil && dcl.decisionCtx.OperationCtx != nil {
		return dcl.decisionCtx.OperationCtx
	}
	return pkgctx.NewSystemContext()
}

func extractDecisionRoutingKeys(bound map[string]any, fields []Field, decisionCtx *pkgctx.LoggingDecisionContext) (component, operation string) {
	if str, ok := bound[DecisionLogFieldKeyComponent].(string); ok {
		component = str
	}
	if str, ok := bound[DecisionLogFieldKeyOperation].(string); ok {
		operation = str
	}
	for _, field := range fields {
		if field.Key == DecisionLogFieldKeyComponent {
			if str, ok := field.Value.(string); ok {
				component = str
			}
		}
		if field.Key == DecisionLogFieldKeyOperation {
			if str, ok := field.Value.(string); ok {
				operation = str
			}
		}
	}
	if component == emptyValue && decisionCtx != nil {
		component = decisionCtx.Component
	}
	if operation == emptyValue && decisionCtx != nil {
		operation = decisionCtx.Operation
	}
	return component, operation
}

func (dcl *decisionContextLogger) log(level LogLevel, msg string, err error, fields ...Field) {
	if dcl == nil {
		return
	}
	component, operation := extractDecisionRoutingKeys(dcl.fields, fields, dcl.decisionCtx)

	// Check if we should log this entry
	if dcl.decisionCtx != nil {
		if !dcl.decisionCtx.ShouldLog(int(level), component, operation) {
			return // Filtered out by decision context
		}
	}

	// Get destinations from decision context
	var destinations map[string]*pkgctx.LogDestination
	if dcl.decisionCtx != nil {
		destinations = dcl.decisionCtx.GetDestinations(int(level), dcl.projectRoot)
	}

	// Get existing router destinations
	routerDests := dcl.router.snapshotDestinations("decision_context_logger_get_router_destinations")

	sanitizedMsg := SanitizeLogValue(msg)
	sanitizedErr := SanitizeLogError(err)
	entryFields := buildSanitizedEntryFields(dcl.fields, fields, sanitizedErr)

	entry := &LogEntry{
		Timestamp: getCurrentTime(),
		Level:     level,
		Message:   sanitizedMsg,
		Fields:    entryFields,
		Error:     sanitizedErr,
		Context:   dcl.effectiveContext(),
	}

	// Route to decision context destinations
	for name, destConfig := range destinations {
		// Get or create destination
		dest := dcl.getOrCreateDestination(name, destConfig)
		if dest == nil {
			continue
		}

		// Check level
		if level < dest.level {
			continue
		}

		// Format and write
		dcl.writeToDestination(dest, entry)
	}

	// Also route to existing router destinations (for backward compatibility)
	for _, dest := range routerDests {
		if level < dest.level {
			continue
		}

		// Apply decision context filtering
		if dcl.decisionCtx != nil {
			// Skip stdio destinations if MCP server is serving
			if dcl.decisionCtx.MCPCtx != nil && dcl.decisionCtx.MCPCtx.IsServing() {
				if isStdout(dest.writer) || isStderr(dest.writer) {
					continue
				}
			}

			// Skip debug logs to stdout if suppressed
			if level == DebugLevel && isStdout(dest.writer) {
				if dcl.loggingCtx != nil {
					if dcl.loggingCtx.ShouldSuppressDebugToStdout() {
						continue
					}
				}
			}
		}

		dcl.writeToDestination(dest, entry)
	}
}

// destinationCacheKey deduplicates open file writers: two logical destination names
// that resolve to the same FilePath share one cached *destination.
func destinationCacheKey(name string, destConfig *pkgctx.LogDestination) string {
	if destConfig != nil && destConfig.FilePath != emptyValue {
		return "file:" + filepath.Clean(destConfig.FilePath)
	}
	return name
}

func (dcl *decisionContextLogger) lookupCachedDestination(cacheKey string) (*destination, bool) {
	destMu, destCache := dcl.destStore()
	var cached *destination
	var exists bool
	recordInternalLoggingError(concurrency.WithRLockCtx(
		destMu,
		pkgctx.NewSystemContext(),
		"decision_logger_get_dest_check",
		func() error {
			cached, exists = (*destCache)[cacheKey]
			return nil
		},
	))
	return cached, exists
}

func (dcl *decisionContextLogger) cacheDestination(cacheKey string, dest *destination) (*destination, bool) {
	destMu, destCache := dcl.destStore()
	var cachedAfterCreate *destination
	var existsAfterCreate bool
	recordInternalLoggingError(concurrency.WithLockCtx(
		destMu,
		pkgctx.NewSystemContext(),
		"decision_logger_get_dest_cache",
		func() error {
			cachedAfterCreate, existsAfterCreate = (*destCache)[cacheKey]
			if !existsAfterCreate {
				if *destCache == nil {
					*destCache = make(map[string]*destination)
				}
				(*destCache)[cacheKey] = dest
			}
			return nil
		},
	))
	return cachedAfterCreate, existsAfterCreate
}

func selectDecisionFormatter(ctx context.Context, format string, defaultJSON bool) Formatter {
	switch format {
	case "json":
		return NewJSONFormatter(ctx)
	case "text":
		return NewTextFormatter(ctx)
	case "compact":
		return NewCompactFormatter(ctx)
	default:
		if defaultJSON {
			return NewJSONFormatter(ctx)
		}
		return NewTextFormatter(ctx)
	}
}

func toLoggingRollingPolicy(cfg *pkgctx.RollingPolicy) RollingPolicy {
	if cfg == nil {
		return DefaultRollingPolicy()
	}
	return RollingPolicy{
		Strategy:    cfg.Strategy,
		MaxSize:     cfg.MaxSize,
		MaxFiles:    cfg.MaxFiles,
		MaxAge:      cfg.MaxAge,
		RotateEvery: cfg.RotateEvery,
	}
}

func (dcl *decisionContextLogger) buildFileDestination(name string, destConfig *pkgctx.LogDestination) *destination {
	policy := toLoggingRollingPolicy(destConfig.RollingPolicy)
	factory := NewRollingWriterFactory()
	rollingWriter, err := factory.CreateWriter(destConfig.FilePath, policy)
	if err != nil {
		return nil
	}

	// Wrap with buffered writer to minimize I/O context switches.
	bufferedWriter := NewBufferedWriter(rollingWriter, DefaultBufferedWriterConfig())
	formatter := selectDecisionFormatter(dcl.effectiveContext(), destConfig.Formatter, true)

	return &destination{
		name:         name,
		writer:       bufferedWriter,
		buffered:     bufferedWriter,
		level:        LogLevel(destConfig.Level),
		formatter:    formatter,
		closer:       rollingWriter,
		writeMu:      sync.Mutex{},
		useBuffering: true,
	}
}

func (dcl *decisionContextLogger) buildStdioDestination(name string, destConfig *pkgctx.LogDestination) *destination {
	var writer io.Writer
	switch destConfig.Writer {
	case "stdout":
		writer = os.Stdout
	case "stderr":
		writer = os.Stderr
	default:
		return nil
	}

	formatter := selectDecisionFormatter(dcl.effectiveContext(), destConfig.Formatter, false)
	return &destination{
		name:      name,
		writer:    writer,
		level:     LogLevel(destConfig.Level),
		formatter: formatter,
	}
}

func (dcl *decisionContextLogger) buildDestination(name string, destConfig *pkgctx.LogDestination) *destination {
	if destConfig == nil {
		return nil
	}
	if destConfig.FilePath != emptyValue {
		return dcl.buildFileDestination(name, destConfig)
	}
	if destConfig.Writer != emptyValue {
		return dcl.buildStdioDestination(name, destConfig)
	}
	// No destination configured (or MCP channel destination which is handled separately).
	return nil
}

func (dcl *decisionContextLogger) getOrCreateDestination(name string, destConfig *pkgctx.LogDestination) *destination {
	cacheKey := destinationCacheKey(name, destConfig)
	if cached, exists := dcl.lookupCachedDestination(cacheKey); exists {
		return cached
	}

	// Create new destination outside lock to keep I/O non-blocking.
	dest := dcl.buildDestination(name, destConfig)
	if dest == nil {
		return nil
	}

	if cachedAfterCreate, existsAfterCreate := dcl.cacheDestination(cacheKey, dest); existsAfterCreate {
		// Another goroutine created it - close our duplicate writer if present.
		if dest.closer != nil {
			recordInternalLoggingError(dest.closer.Close())
		}
		return cachedAfterCreate
	}

	return dest
}

func (dcl *decisionContextLogger) writeToDestination(dest *destination, entry *LogEntry) {
	// Format entry
	formatted, formatErr := dest.formatter.Format(entry)
	if formatErr != nil {
		// Fallback to simple text format
		timestamp := zqktime.FormatRFC3339UTC(entry.Timestamp)
		formatted = []byte(fmt.Sprintf("[%s] %s: %s\n", timestamp, entry.Level.String(), SanitizeLogValue(entry.Message)))
	}

	// For file destinations, add newline for JSONL format (one JSON object per line)
	// unless the formatter already appended one. Stdout/stderr writes are passed through as-is.
	toWrite := formatted
	if !isStdout(dest.writer) && !isStderr(dest.writer) {
		toWrite = ensureTrailingNewline(formatted)
	}

	writeDestinationBytes(dest.buffered, dest.writer, toWrite, entry.Level)
}

func (dcl *decisionContextLogger) Debug(msg string, fields ...Field) {
	dcl.log(DebugLevel, msg, nil, fields...)
}

func (dcl *decisionContextLogger) Info(msg string, fields ...Field) {
	dcl.log(InfoLevel, msg, nil, fields...)
}

func (dcl *decisionContextLogger) Warn(msg string, fields ...Field) {
	dcl.log(WarnLevel, msg, nil, fields...)
}

func (dcl *decisionContextLogger) Error(msg string, err error, fields ...Field) {
	dcl.log(ErrorLevel, msg, err, fields...)
}

func (dcl *decisionContextLogger) Fatal(msg string, err error, fields ...Field) {
	dcl.log(FatalLevel, msg, err, fields...)
	// TRACK: [Fatal logging error]
	panic(fmt.Sprintf("FATAL: %s: %v", msg, err))
}

func (dcl *decisionContextLogger) WithFields(fields ...Field) Logger {
	if dcl == nil {
		return nil
	}
	return &decisionContextLogger{
		router:      dcl.router,
		decisionCtx: dcl.decisionCtx,
		loggingCtx:  dcl.loggingCtx,
		projectRoot: dcl.projectRoot,
		fields:      cloneFieldsWithAdditions(dcl.fields, fields...),
		ctx:         dcl.ctx,
		destOwner:   dcl.rootLogger(),
	}
}

func (dcl *decisionContextLogger) WithContext(ctx context.Context) Logger {
	if dcl == nil {
		return nil
	}
	var clonedDecisionCtx *pkgctx.LoggingDecisionContext
	if dcl.decisionCtx != nil {
		dcCopy := *dcl.decisionCtx
		dcCopy.OperationCtx = ctx
		clonedDecisionCtx = &dcCopy
	}
	return &decisionContextLogger{
		router:      dcl.router,
		decisionCtx: clonedDecisionCtx,
		loggingCtx:  dcl.loggingCtx,
		projectRoot: dcl.projectRoot,
		fields:      maps.Clone(dcl.fields),
		ctx:         ctx,
		destOwner:   dcl.rootLogger(),
	}
}

func (dcl *decisionContextLogger) WithObjectRef(kind, id string) Logger {
	if dcl == nil {
		return nil
	}
	return dcl.WithFields(ObjectRef(SanitizeLogValue(kind), SanitizeLogValue(id)))
}

// Close closes all dynamically created destinations
func (dcl *decisionContextLogger) Close() error {
	if dcl == nil {
		return nil
	}
	destMu, destCache := dcl.destStore()
	var destinationsCopy map[string]*destination
	if err := concurrency.WithLockCtx(
		destMu,
		pkgctx.NewSystemContext(),
		"decision_logger_close_copy",
		func() error {
			destinationsCopy = make(map[string]*destination, len(*destCache))
			maps.Copy(destinationsCopy, *destCache)
			return nil
		},
	); err != nil {
		return err
	}

	// Close destinations outside lock to avoid holding lock during I/O
	var errs []error
	for _, dest := range destinationsCopy {
		if dest.closer != nil {
			if err := dest.closer.Close(); err != nil {
				errs = append(errs, fmt.Errorf("failed to close destination %s: %w", dest.name, err))
			}
		}
	}

	if len(errs) > 0 {
		return errfmt.Errorf("errors closing destinations: %v", errs)
	}
	return nil
}
