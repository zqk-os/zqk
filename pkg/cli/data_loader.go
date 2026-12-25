package cli

import (
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const maxDataLoaderStdinBytes = 16 << 20 // 16 MiB bound on piped stdin payloads

// Logger interface for data loading operations
type DataLoaderLogger interface {
	LogDebug(msg string, fields ...logging.Field)
	LogError(msg string, err error, fields ...logging.Field)
	LogWarning(msg string, fields ...logging.Field)
}

func logDataLoaderDebug(logger DataLoaderLogger, msg string, fields ...logging.Field) {
	if logger != nil {
		logger.LogDebug(msg, fields...)
	}
}

func logDataLoaderError(logger DataLoaderLogger, msg string, err error, fields ...logging.Field) {
	if logger != nil {
		logger.LogError(msg, err, fields...)
	}
}

func logDataLoaderWarning(logger DataLoaderLogger, msg string, fields ...logging.Field) {
	if logger != nil {
		logger.LogWarning(msg, fields...)
	}
}

// ApplyFieldUpdates merges fieldUpdates into target, allocating target if nil.
func ApplyFieldUpdates(target map[string]any, fieldUpdates map[string]any) map[string]any {
	if len(fieldUpdates) == 0 {
		return target
	}
	if target == nil {
		target = make(map[string]any, len(fieldUpdates))
	}
	for k, v := range fieldUpdates {
		target[k] = v
	}
	return target
}

// ParseFieldStrings parses slice of "key=value" strings into map.
func ParseFieldStrings(fields []string) map[string]any {
	if len(fields) == 0 {
		return nil
	}
	fieldUpdates := make(map[string]any, len(fields))
	for _, fieldStr := range fields {
		parts := strings.SplitN(fieldStr, "=", 2)
		if len(parts) == 2 {
			key := strings.TrimSpace(parts[0])
			if key == emptyValue {
				continue
			}
			fieldUpdates[key] = ParseFieldValue(parts[1])
		}
	}
	return fieldUpdates
}

func loadBaseObjectData(filePath, dataStr string, hasFields bool, logger DataLoaderLogger) (map[string]any, string, error) {
	if filePath != emptyValue {
		return LoadObjectDataFromFile(filePath, logger)
	}
	if dataStr != emptyValue {
		return LoadObjectDataFromString(dataStr, logger)
	}
	if !hasFields {
		return LoadObjectDataFromStdin(logger)
	}
	return make(map[string]any), "", nil
}

func LoadObjectData(cmd *cobra.Command, logger DataLoaderLogger) (objData map[string]any, filePath string, err error) {
	var flagsBag FlagBag
	filePath, dataStr, fields := flagsBag.ReadDataInputFlags(cmd)
	if err := flagsBag.Err(); err != nil {
		return nil, "", err
	}

	fieldUpdates := ParseFieldStrings(fields)
	objData, filePath, err = loadBaseObjectData(filePath, dataStr, len(fields) > 0, logger)

	if err == nil {
		objData = ApplyFieldUpdates(objData, fieldUpdates)
	}

	if len(objData) == 0 && err == nil {
		return nil, "", errfmt.Errorf("no data provided (use --file, --data, --field, or pipe from stdin)")
	}

	return objData, filePath, err
}

// LoadObjectDataFromFile loads object data from a file
func LoadObjectDataFromFile(filePath string, logger DataLoaderLogger) (objData map[string]any, filePathOut string, err error) {
	if r, ok := logging.TryFluentEvent(logger); ok {
		r.Debug("Reading object data from file").File(filePath).Log()
	} else {
		logDataLoaderDebug(logger, "Reading object data from file", logging.String("file", filePath))
	}
	data, err := fileutil.ReadFile(filePath)
	if err != nil {
		if r, ok := logging.TryFluentEvent(logger); ok {
			r.Error("Failed to read file", err).File(filePath).Log()
		} else {
			logDataLoaderError(logger, "Failed to read file", err, logging.String("file", filePath))
		}
		return nil, filePath, errfmt.Newf("failed to read file").Wrap(err)
	}
	objData = make(map[string]any)
	if err := yaml.Unmarshal(data, &objData); err != nil {
		if r, ok := logging.TryFluentEvent(logger); ok {
			r.Error("Failed to parse YAML from file", err).File(filePath).Log()
		} else {
			logDataLoaderError(logger, "Failed to parse YAML from file", err, logging.String("file", filePath))
		}
		return nil, filePath, errfmt.Newf("failed to parse YAML").Wrap(err)
	}
	return objData, filePath, nil
}

// LoadObjectDataFromString loads object data from inline string
func LoadObjectDataFromString(dataStr string, logger DataLoaderLogger) (objData map[string]any, filePath string, err error) {
	logDataLoaderDebug(logger, "Parsing inline object data")
	objData = make(map[string]any)
	if err := yaml.Unmarshal([]byte(dataStr), &objData); err != nil {
		logDataLoaderError(logger, "Failed to parse inline YAML", err)
		return nil, "", errfmt.Newf("failed to parse YAML").Wrap(err)
	}
	return objData, "", nil
}

// LoadObjectDataFromStdin loads object data from stdin
func LoadObjectDataFromStdin(logger DataLoaderLogger) (objData map[string]any, filePath string, err error) {
	logDataLoaderDebug(logger, "Reading object data from stdin")

	if os.Stdin == nil {
		logDataLoaderWarning(logger, "No data provided for object creation (stdin is nil)")
		return nil, "", errfmt.Errorf("no data provided (use --file, --data, or pipe from stdin)")
	}

	// Prevent hang if stdin is a terminal and no data was piped
	stat, statErr := os.Stdin.Stat()
	if statErr == nil && stat != nil && (stat.Mode()&fileutil.ModeCharDevice) != 0 {
		logDataLoaderWarning(logger, "No data provided for object creation (stdin is terminal)")
		return nil, "", errfmt.Errorf("no data provided (use --file, --data, or pipe from stdin)")
	}

	var stdinData strings.Builder
	buf := make([]byte, 1024)

	// Structurally address CLI hangs on empty pipes (deadlocks from agent subprocess.PIPE).
	ch := make(chan struct {
		n   int
		err error
	}, 1)

	goroutinelabels.NewGoroutine("stdin_reader", "Read stdin data asynchronously").StartSimple(func() {
		n, readErr := os.Stdin.Read(buf)
		ch <- struct {
			n   int
			err error
		}{n, readErr}
	})

	stdinTimer := time.NewTimer(2 * time.Second)
	defer stdinTimer.Stop()
	select {
	case res := <-ch:
		if res.n > 0 {
			stdinData.Write(buf[:res.n])
		}
		if res.err != nil {
			if res.err != io.EOF {
				logDataLoaderError(logger, "Failed to read stdin", res.err)
				return nil, "", errfmt.Newf("failed to read stdin").Wrap(res.err)
			}
		} else {
			// Read the rest bounded to maxDataLoaderStdinBytes since we got the first chunk
			for {
				n, readErr := os.Stdin.Read(buf)
				if n > 0 {
					if stdinData.Len()+n > maxDataLoaderStdinBytes {
						return nil, "", errfmt.Errorf("stdin payload exceeds maximum size (%d bytes)", maxDataLoaderStdinBytes)
					}
					stdinData.Write(buf[:n])
				}
				if readErr != nil {
					if readErr != io.EOF {
						logDataLoaderError(logger, "Failed to read stdin", readErr)
						return nil, "", errfmt.Newf("failed to read stdin").Wrap(readErr)
					}
					break
				}
			}
		}
	case <-stdinTimer.C:
		return nil, "", errfmt.Errorf("stdin read timeout: possible deadlock from empty pipe without args (use --file, --data, or close pipe)")
	}

	if stdinData.Len() == 0 {
		logDataLoaderWarning(logger, "No data provided for object creation")
		return nil, "", errfmt.Errorf("no data provided (use --file, --data, or pipe from stdin)")
	}
	objData = make(map[string]any)
	if err := yaml.Unmarshal([]byte(stdinData.String()), &objData); err != nil {
		logDataLoaderError(logger, "Failed to parse YAML from stdin", err)
		return nil, "", errfmt.Newf("failed to parse YAML from stdin").Wrap(err)
	}
	return objData, "", nil
}
