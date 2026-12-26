package mcp

import (
	"context"
	"fmt"
	"maps"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/interactive"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	instancebuilders "github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type interactiveSessionStore interface {
	GenerateSessionID() string
	GetSession(sessionID string) (*interactive.InteractiveSessionState, bool)
	CreateSession(kind string, loopState *interactive.LoopState) string
	CreateSessionWithBuilder(kind string, loopState *interactive.LoopState, builder any, schemaVersion string) string
	UpdateSession(sessionID string, loopState *interactive.LoopState) error
	DeleteSession(sessionID string)
}

// HandleCreateObjectInteractive handles the create_object_interactive built-in tool
func HandleCreateObjectInteractive(ctx context.Context, server *Server, args map[string]any) (any, error) {
	kind := objects.GetString(args, objects.FieldKeyKind)
	if kind == emptyValue {
		return nil, NewElicitationErrorForMissingParams([]string{"kind"}, GetToolName("create_object_interactive"))
	}

	sessionID := objects.GetString(args, objects.FieldKeySessionID)
	sessionManager := interactive.GetGlobalInteractiveSessionManager()
	fieldRegistry := objects.GetGlobalFieldRegistry()
	generator := interactive.NewTemplateGenerator(fieldRegistry)
	loop := interactive.NewTemplateLoop(generator)
	schemaVersion := generator.GetSchemaVersion(kind)

	sessionID, loopState, builder, err := resolveInteractiveSession(sessionManager, sessionID, kind, schemaVersion)
	if err != nil {
		return nil, err
	}

	providedValues := extractInteractiveProvidedValues(args)
	if builder == nil {
		builder = instancebuilders.NewForKind(kind, schemaVersion)
	}

	sessionID, loopState, err = advanceInteractiveLoop(ctx, sessionManager, loop, sessionID, kind, schemaVersion, loopState, builder, providedValues)
	if err != nil {
		return nil, err
	}

	if builder != nil {
		for fieldName, value := range providedValues {
			builder.SetField(fieldName, value)
		}
	}

	if loopState.IsComplete {
		if builder != nil {
			return createInteractiveObjectViaBuilder(ctx, server, sessionManager, sessionID, kind, builder)
		}
		return createInteractiveObjectViaTemplate(ctx, server, sessionManager, sessionID, kind, loopState)
	}

	fieldsToElicit := loop.GetFieldsToElicit(loopState)
	elicitationParams := ConvertFieldTokenInfosToElicitationParams(fieldsToElicit)
	return nil, NewElicitationErrorWithData(
		fmt.Sprintf("Missing required fields for %s object. Please provide the following fields:", kind),
		elicitationParams,
		map[string]any{
			objects.FieldKeySessionID: sessionID,
			objects.FieldKeyKind:      kind,
		},
	)
}

func resolveInteractiveSession(sessionManager interactiveSessionStore, sessionID, kind, schemaVersion string) (string, *interactive.LoopState, instancebuilders.InstanceBuilder, error) {
	if sessionID == emptyValue {
		return sessionManager.GenerateSessionID(), nil, nil, nil
	}
	session, exists := sessionManager.GetSession(sessionID)
	if !exists {
		return "", nil, nil, errfmt.Errorf("session not found or expired: %s", sessionID)
	}
	var builder instancebuilders.InstanceBuilder
	if session.Builder != nil {
		if b, ok := session.Builder.(instancebuilders.InstanceBuilder); ok {
			builder = b
		}
	}
	return sessionID, session.LoopState, builder, nil
}

func extractInteractiveProvidedValues(args map[string]any) map[string]any {
	providedValues := make(map[string]any)
	for key, value := range args {
		if key != objects.FieldKeyKind && key != "session_id" {
			providedValues[key] = value
		}
	}
	return providedValues
}

func advanceInteractiveLoop(
	ctx context.Context,
	sessionManager interactiveSessionStore,
	loop *interactive.TemplateLoop,
	sessionID, kind, schemaVersion string,
	loopState *interactive.LoopState,
	builder instancebuilders.InstanceBuilder,
	providedValues map[string]any,
) (string, *interactive.LoopState, error) {
	if loopState == nil {
		nextState, err := applyWithContext(ctx, providedValues, func(vals map[string]any) (*interactive.LoopState, error) {
			return loop.ProcessLoop(kind, vals)
		}, "interactive_process_loop")
		if err != nil {
			return "", nil, errfmt.Newf("failed to process loop").Wrap(err)
		}
		if builder != nil {
			return sessionManager.CreateSessionWithBuilder(kind, nextState, builder, schemaVersion), nextState, nil
		}
		return sessionManager.CreateSession(kind, nextState), nextState, nil
	}

	mergedValues := make(map[string]any)
	maps.Copy(mergedValues, loopState.ProvidedValues)
	for k, v := range providedValues {
		mergedValues[k] = v
	}
	nextState, err := applyWithContext(ctx, mergedValues, func(vals map[string]any) (*interactive.LoopState, error) {
		return loop.ProcessLoop(kind, vals)
	}, "interactive_process_loop")
	if err != nil {
		return "", nil, errfmt.Newf("failed to process loop").Wrap(err)
	}
	if err := doWithContext(ctx, nextState, func(state *interactive.LoopState) error {
		return sessionManager.UpdateSession(sessionID, state)
	}, "interactive_update_session"); err != nil {
		return "", nil, errfmt.Newf("failed to update session").Wrap(err)
	}
	return sessionID, nextState, nil
}

func createInteractiveObjectViaBuilder(
	ctx context.Context,
	server *Server,
	sessionManager interactiveSessionStore,
	sessionID, kind string,
	builder instancebuilders.InstanceBuilder,
) (any, error) {
	instance, err := applyWithContext(ctx, builder, func(b instancebuilders.InstanceBuilder) (any, error) {
		return b.Build()
	}, "interactive_build_instance")
	if err != nil {
		return nil, errfmt.Newf("failed to build instance").Wrap(err)
	}

	instanceMap, ok := instance.(map[string]any)
	if !ok {
		return nil, errfmt.Errorf("instance is not a map[string]any")
	}

	if server.storageProvider != nil {
		secCtx := server.effectiveSecurityContext(ctx)
		if secCtx == nil {
			return nil, NewPermissionDeniedError("create_object_interactive", "security context is required")
		}
		if !hasAnyWritePermission(secCtx) {
			return nil, NewPermissionDeniedError("create_object_interactive", "write operation requires write permissions (write:* or write:<kind>)")
		}
		if err := server.storageProvider.Create(ctx, secCtx, instanceMap); err != nil {
			return nil, errfmt.Newf("failed to create object").Wrap(err)
		}
		sessionManager.DeleteSession(sessionID)
		return map[string]any{
			"success":                 true,
			objects.FieldKeySessionID: sessionID,
			"result": map[string]any{
				objects.FieldKeyID:   instanceMap[objects.FieldKeyID],
				objects.FieldKeyKind: kind,
			},
		}, nil
	}

	tmpFilePath, err := getWithContext(ctx, func() (string, error) {
		tmpFile, err := fileutil.CreateTemp("", "zqk-interactive-*.yaml")
		if err != nil {
			return "", err
		}
		return tmpFile.Name(), tmpFile.Close()
	}, "interactive_create_temp_file")
	if err != nil {
		return nil, errfmt.Newf("failed to create temporary file").Wrap(err)
	}
	defer fileutil.Remove(tmpFilePath)

	if err := doWithContext(ctx, tmpFilePath, func(path string) error {
		return builder.WriteToYAML(instanceMap, path)
	}, "interactive_write_yaml"); err != nil {
		return nil, errfmt.Newf("failed to write instance to temp file").Wrap(err)
	}

	return completeInteractiveCLICreation(ctx, server, sessionManager, sessionID, kind, tmpFilePath, "")
}

func createInteractiveObjectViaTemplate(
	ctx context.Context,
	server *Server,
	sessionManager interactiveSessionStore,
	sessionID, kind string,
	loopState *interactive.LoopState,
) (any, error) {
	execName := GetBrandPrefix()
	tmpFilePath, err := getWithContext(ctx, func() (string, error) {
		tmpFile, err := fileutil.CreateTemp("", execName+"-interactive-*.yaml")
		if err != nil {
			return "", err
		}
		path := tmpFile.Name()
		if _, err := tmpFile.WriteString(loopState.FilledTemplate); err != nil {
			logging.LogSwallowedError(tmpFile.Close())
			return "", err
		}
		if err := tmpFile.Close(); err != nil {
			return "", err
		}
		return path, nil
	}, "interactive_create_template_file")
	if err != nil {
		return nil, errfmt.Newf("failed to create temporary file").Wrap(err)
	}
	defer fileutil.Remove(tmpFilePath)

	return completeInteractiveCLICreation(ctx, server, sessionManager, sessionID, kind, tmpFilePath, loopState.FilledTemplate)
}

func completeInteractiveCLICreation(
	ctx context.Context,
	server *Server,
	sessionManager interactiveSessionStore,
	sessionID, kind, filePath, filledTemplate string,
) (any, error) {
	result, err := executeInteractiveObjectCreateCLI(ctx, server, kind, filePath)
	if err != nil {
		return nil, err
	}

	sessionManager.DeleteSession(sessionID)
	resp := map[string]any{
		"success":                 true,
		objects.FieldKeySessionID: sessionID,
		"result":                  result,
	}
	if filledTemplate != "" {
		resp["filled_template"] = filledTemplate
	}
	return resp, nil
}

func executeInteractiveObjectCreateCLI(ctx context.Context, server *Server, kind, filePath string) (any, error) {
	initCtx := &pkgctx.CliInitializationContext{
		ProjectRoot: server.GetProjectRoot(),
	}
	return applyWithContext(ctx, map[string]any{
		"_command_path":      "object create",
		objects.FieldKeyKind: kind,
		"file":               filePath,
	}, func(args map[string]any) (any, error) {
		return ExecuteCLICommandViaMCPWithContext(
			ctx,
			args,
			server.effectiveSecurityContext(ctx),
			initCtx,
		)
	}, "interactive_create_object")
}

// applyWithContext applies a function with context, following the functional API pattern
// This avoids import cycles by providing a local implementation
func applyWithContext[T, U any](ctx context.Context, target T, fn func(T) (U, error), operationType string) (U, error) {
	_ = ctx
	_ = operationType
	return fn(target)
}

// doWithContext executes an operation that returns only an error, following the functional API pattern
func doWithContext[T any](ctx context.Context, target T, fn func(T) error, operationType string) error {
	_, err := applyWithContext(ctx, target, func(t T) (struct{}, error) {
		return struct{}{}, fn(t)
	}, operationType)
	return err
}

// getWithContext retrieves a value, following the functional API pattern
func getWithContext[T any](ctx context.Context, fn func() (T, error), operationType string) (T, error) {
	// Context is available for cancellation/timeout
	_ = ctx
	_ = operationType // Operation type available for future metrics integration
	return fn()
}
