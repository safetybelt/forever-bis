package results

import (
	"bytes"
	"embed"
	"fmt"
	"path"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed schemas/*.schema.json
var schemaFiles embed.FS

var loadSchemas = sync.OnceValues(func() (map[string]*jsonschema.Schema, error) {
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	files, err := schemaFiles.ReadDir("schemas")
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		name := "schemas/" + file.Name()
		data, err := schemaFiles.ReadFile(name)
		if err != nil {
			return nil, err
		}
		schema, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if err := compiler.AddResource(schemaURL+file.Name(), schema); err != nil {
			return nil, err
		}
	}
	schemas := make(map[string]*jsonschema.Schema, len(files))
	for _, file := range files {
		schema, err := compiler.Compile(schemaURL + file.Name())
		if err != nil {
			return nil, err
		}
		schemas[file.Name()] = schema
	}
	return schemas, nil
})

const schemaURL = "https://bis.safetybelt.dev/schemas/"

// Validate checks a published JSON document against the schema for its filename.
func Validate(name string, data []byte) error {
	schemas, err := loadSchemas()
	if err != nil {
		return err
	}
	schema := schemas[strings.TrimSuffix(path.Base(name), ".json")+".schema.json"]
	if schema == nil {
		return fmt.Errorf("no output schema for %s", name)
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err == nil {
		err = schema.Validate(value)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}
