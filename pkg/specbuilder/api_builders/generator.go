package api_builders

import (
	"context"

	"golang.org/x/sync/errgroup"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/safepath"
	sbcore "github.com/zqk-os/zqk/pkg/specbuilder/core"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// APIGenerator generates api files from versioned builders
type APIGenerator struct {
	registry  *VersionedAPISpecGenBuilderRegistry
	outputDir string
}

// NewAPIGenerator creates a new api generator
func NewAPIGenerator(outputDir string) *APIGenerator {
	return &APIGenerator{
		registry:  GetGlobalRegistry(),
		outputDir: outputDir,
	}
}

// EnsureOutputDir ensures the output directory exists
func (cg *APIGenerator) EnsureOutputDir() error {
	if cg == nil {
		return errfmt.Errorf("api generator is nil")
	}
	if err := strutil.ErrorOnBlank(cg.outputDir, "output directory"); err != nil {
		return err
	}
	return fileutil.MkdirAll(cg.outputDir, sbcore.OutputDirectoryPerm)
}

// GenerateAPI generates a api file for a specific file name and version
func (cg *APIGenerator) GenerateAPI(fileName, version string) error {
	if cg == nil {
		return errfmt.Errorf("api generator is nil")
	}
	if cg.registry == nil {
		return errfmt.Errorf("api generator registry is nil")
	}
	if err := strutil.ErrorOnBlank(cg.outputDir, "output directory"); err != nil {
		return err
	}
	if err := strutil.ErrorOnBlank(fileName, "file name"); err != nil {
		return err
	}
	builder, err := cg.registry.GetBuilder(fileName, version)
	if err != nil {
		return errfmt.Errorf("failed to get builder for %s@%s: %w", fileName, version, err)
	}

	yamlData, err := builder.Build()
	if err != nil {
		return errfmt.Newf("failed to build api").Wrap(err)
	}

	filename := fileName + sbcore.FileExtYAML
	filePath, err := safepath.JoinUnderRoot(cg.outputDir, filename)
	if err != nil {
		return errfmt.Newf("invalid output path for %q", fileName).Wrap(err)
	}

	if err := fileutil.WriteFileAtomic(filePath, yamlData, sbcore.OutputFilePerm); err != nil {
		return errfmt.Newf("failed to write api file").Wrap(err)
	}

	return nil
}

// GenerateLatestAPI generates the latest version of a api
func (cg *APIGenerator) GenerateLatestAPI(fileName string) error {
	if cg == nil {
		return errfmt.Errorf("api generator is nil")
	}
	if cg.registry == nil {
		return errfmt.Errorf("api generator registry is nil")
	}
	version, err := cg.registry.GetLatestVersion(fileName)
	if err != nil {
		return errfmt.Errorf("failed to get latest version for %s: %w", fileName, err)
	}

	return cg.GenerateAPI(fileName, version)
}

// GenerateAllAPIs generates all apis from all registered builders (latest version only)
func (cg *APIGenerator) GenerateAllAPIs() error {
	if cg == nil {
		return errfmt.Errorf("api generator is nil")
	}
	if cg.registry == nil {
		return errfmt.Errorf("api generator registry is nil")
	}
	if err := cg.EnsureOutputDir(); err != nil {
		return errfmt.Errorf("failed to ensure output directory: %w", err)
	}

	fileNames := cg.registry.GetAllFileNames()

	g, _ := errgroup.WithContext(context.Background())
	g.SetLimit(8)

	for _, fileName := range fileNames {
		fileName := fileName
		g.Go(func() error {
			if err := cg.GenerateLatestAPI(fileName); err != nil {
				return errfmt.Errorf("failed to generate api for %s: %w", fileName, err)
			}
			return nil
		})
	}

	return g.Wait()
}
