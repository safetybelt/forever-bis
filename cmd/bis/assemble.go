package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/results"
)

func assembleRun(files fs.FS, catalog *config.Catalog, upstream adapter.Presets, metadataFile, output, previous string, inputs []string) error {
	data, err := os.ReadFile(metadataFile)
	if err != nil {
		return err
	}
	if err := results.Validate("metadata.json", data); err != nil {
		return fmt.Errorf("%s: %w", metadataFile, err)
	}
	var metadata results.Metadata
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&metadata); err != nil {
		return fmt.Errorf("%s: %w", metadataFile, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: unexpected content after metadata", metadataFile)
	}
	if metadata.UpstreamCommit != "" && metadata.UpstreamCommit != upstream.Commit {
		return fmt.Errorf("%s: upstream_commit differs from the pinned checkout", metadataFile)
	}
	metadata.UpstreamCommit = upstream.Commit
	boundaries, err := config.LoadTierBoundaries(files)
	if err != nil {
		return err
	}
	issues, err := config.UpstreamKnownIssues(upstream)
	if err != nil {
		return err
	}
	return results.Assemble(results.Assembly{
		Metadata: metadata, Catalog: catalog, Boundaries: boundaries, KnownIssues: issues,
		Inputs: inputs, Previous: previous, Output: output,
	})
}
