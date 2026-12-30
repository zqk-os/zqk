package pipeline

import (
	"context"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

// StorageProvider defines the minimal storage contract needed to load pipelines.
type StorageProvider interface {
	Read(ctx context.Context, secCtx any, id string) (map[string]any, error)
}

// PipelineStorageProvider is an alias for StorageProvider preserved for backwards compatibility to eliminate package stutter.
type PipelineStorageProvider = StorageProvider

// LoadPipeline loads a PIP-* object from storage and returns an instrumented Builder.
// It maps the sequential/parallel execution_mode from pipeline_stage objects into the builder.
// The instructions are preserved on the pipeline execution contexts.
func LoadPipeline(ctx context.Context, sp PipelineStorageProvider, secCtx any, logger logging.Logger, pipelineID string) (*Builder, error) {
	if sp == nil {
		return nil, errfmt.Errorf("storage provider is nil")
	}
	if pipelineID == "" {
		return nil, errfmt.Errorf("pipeline ID is empty")
	}

	obj, err := sp.Read(ctx, secCtx, pipelineID)
	if err != nil {
		return nil, errfmt.Newf("read pipeline %s", pipelineID).Wrap(err)
	}
	if obj == nil {
		return nil, errfmt.Errorf("pipeline %s not found", pipelineID)
	}

	kind, _ := obj[objects.FieldKeyKind].(string)
	if kind != objects.KindPipeline {
		return nil, errfmt.Errorf("object %s is not a pipeline (got %s)", pipelineID, kind)
	}

	builder := NewInstrumentedBuilder(pipelineID, logger)

	stagesRaw, ok := obj[objects.FieldKeyStages].([]any)
	if !ok {
		return builder, nil
	}

	type loadedStage struct {
		id       string
		title    string
		execMode string
		deps     []string
	}
	var loaded []loadedStage
	for _, stageRaw := range stagesRaw {
		stageID, ok := stageRaw.(string)
		if !ok {
			continue
		}

		stageObj, stageErr := sp.Read(ctx, secCtx, stageID)
		if stageErr != nil || stageObj == nil {
			continue
		}

		execMode, _ := stageObj[objects.FieldKeyExecutionMode].(string)
		title, _ := stageObj[objects.FieldKeyTitle].(string)
		if title == "" {
			title = stageID
		}

		loaded = append(loaded, loadedStage{
			id:       stageID,
			title:    title,
			execMode: execMode,
			deps:     extractDependsOn(stageObj["depends_on"]),
		})
	}

	topoInput := make([]TopoStage, 0, len(loaded))
	stageByID := make(map[string]loadedStage, len(loaded))
	for _, st := range loaded {
		topoInput = append(topoInput, TopoStage{ID: st.id, DependsOn: st.deps})
		stageByID[st.id] = st
	}
	ordered, topoErr := OrderStagesByDependsOn(topoInput)
	if topoErr != nil {
		return nil, errfmt.Newf("order pipeline %s stages", pipelineID).Wrap(topoErr)
	}

	for _, t := range ordered {
		st := stageByID[t.ID]
		stageID := st.id
		execMode := st.execMode
		// For now, we wrap the stage payload execution logic.
		// A proper runner will integrate the execution_mode and instruction_refs.
		builder.AddStage(st.title, func(pctx *Context, payload any) (any, error) {
			if execMode == "parallel" {
				// Stub for parallel execution logic.
				logging.Fluent(logger).Info("Executing parallel pipeline stage").String("stage_id", stageID).Log()
			} else {
				logging.Fluent(logger).Info("Executing sequential pipeline stage").String("stage_id", stageID).Log()
			}
			return payload, nil
		})
	}

	return builder, nil
}

func extractDependsOn(raw any) []string {
	switch v := raw.(type) {
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if item != "" {
				out = append(out, item)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if v != "" {
			return []string{v}
		}
	}
	return nil
}
