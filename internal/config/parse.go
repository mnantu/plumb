package config

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/goccy/go-yaml"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Parse decodes and validates a ResiliencePolicy document.
//
// The pipeline is three ordered layers (docs/conventions.md §1):
//
//  1. yaml — the document is strict-decoded into the typed Policy. Errors
//     carry line and column (goccy located errors): syntax, unknown field,
//     duplicate key, type mismatch, bad duration. Any failure here makes
//     the policy invalid.
//
//  2. schema — the document is validated against the canonical JSON Schema
//     (what `pg-resilience schema` prints). This layer owns the
//     declarative constraints the Go types cannot express: enums,
//     required fields, and "exactly one of" selector shapes. It runs on
//     the raw document, before defaults are filled in.
//
//  3. semantic — Go cross-field checks (docs/conventions.md §1):
//     objectives reference existing scenarios, lose selectors refer to
//     known domains, rpo: 0s with a percentile statistic is a warning,
//     and credentials are never inline.
//
// A returned error means the policy is invalid (CLI exit code 3). Warnings
// do not block the run; the CLI surfaces them.
func Parse(data []byte) (policy *Policy, warnings []string, err error) {
	// Layer 1: strict decode.
	var p Policy
	if err := yaml.UnmarshalWithOptions(data, &p, yaml.DisallowUnknownField()); err != nil {
		return nil, nil, fmt.Errorf("policy is invalid (yaml): %v", err)
	}

	// Layer 2: JSON Schema over the raw document.
	if err := validateAgainstSchema(data); err != nil {
		return nil, nil, fmt.Errorf("policy is invalid (schema): %v", err)
	}

	// Defaults, so downstream stages rely on complete values.
	p.normalize()

	// Layer 3: semantic checks.
	warnings, err = checkSemantic(&p)
	if err != nil {
		return nil, nil, fmt.Errorf("policy is invalid (semantic): %v", err)
	}
	return &p, warnings, nil
}

// validateAgainstSchema converts the document to JSON and validates it
// against the canonical schema. The conversion reuses goccy's YAML-to-JSON
// semantics, so the schema sees exactly what the user wrote (durations as
// strings, on/off as strings, lose as a mapping or a list).
func validateAgainstSchema(data []byte) error {
	jsonBytes, err := yaml.YAMLToJSON(data)
	if err != nil {
		return fmt.Errorf("yaml: %v", err)
	}
	var doc any
	if err := json.Unmarshal(jsonBytes, &doc); err != nil {
		return fmt.Errorf("json: %v", err)
	}
	schema, err := compiledSchema()
	if err != nil {
		return err
	}
	return schema.Validate(doc)
}

var (
	schemaOnce sync.Once
	schema     *jsonschema.Schema
	schemaErr  error
)

// compiledSchema compiles the canonical schema exactly once. Compilation of
// a compile-time constant cannot fail; if it does, that is a bug in this
// package, so the error is surfaced rather than swallowed.
func compiledSchema() (*jsonschema.Schema, error) {
	schemaOnce.Do(func() {
		var doc any
		if err := json.Unmarshal(SchemaJSON(), &doc); err != nil {
			schemaErr = fmt.Errorf("canonical schema is not valid JSON: %v", err)
			return
		}
		c := jsonschema.NewCompiler()
		if err := c.AddResource("resilience-policy.json", doc); err != nil {
			schemaErr = fmt.Errorf("compile canonical schema: %v", err)
			return
		}
		schema = c.MustCompile("resilience-policy.json")
	})
	return schema, schemaErr
}
