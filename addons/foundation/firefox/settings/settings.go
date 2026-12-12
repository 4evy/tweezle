// Package settings validates source-backed fork preference catalogs
package settings

import (
	jsonv1 "encoding/json"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/4evy/tweezle/addons/foundation/firefox"
	jsonutil "github.com/4evy/tweezle/internal/json"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Definition records a native preference type and its source location
// JSON preferences use Schema to validate partial declarative patches
type Definition struct {
	Type    string  `json:"type"`
	Source  string  `json:"source"`
	Schema  *Schema `json:"schema,omitempty"`
	Default any     `json:"default,omitempty"`
	Locked  bool    `json:"locked,omitempty"`
}

type Catalog struct {
	Revision    string                `json:"revision"`
	Repository  string                `json:"repository"`
	Preferences map[string]Definition `json:"preferences"`
}

// Schema is a JSON Schema document for partial preference patches
type Schema map[string]any

// CompiledSchema validates values against an immutable compiled schema
type CompiledSchema struct {
	schema *jsonschema.Schema
}

// CompiledCatalog holds decoded definitions and reusable validators without
// exposing its mutable metadata
type CompiledCatalog struct {
	definitions Catalog
	schemas     map[string]*CompiledSchema
}

func Load(data []byte) Catalog {
	var catalog Catalog
	if err := json.Unmarshal(data, &catalog); err != nil {
		panic(fmt.Errorf("decode embedded fork metadata: %w", err))
	}
	return catalog
}

// LoadCompiled loads immutable embedded metadata and compiles its schemas once
// Invalid embedded metadata is a programming error, as with Load
func LoadCompiled(data []byte) *CompiledCatalog {
	definitions := Load(data)
	schemas := make(map[string]*CompiledSchema, len(definitions.Preferences))
	// Scalar preferences share a validator. Custom schemas belong to one name
	byType := map[string]*CompiledSchema{}
	for name, definition := range definitions.Preferences {
		if cached := byType[definition.Type]; definition.Schema == nil && cached != nil {
			schemas[name] = cached
			continue
		}
		compiled, err := definition.schema().Compile()
		if err != nil {
			panic(fmt.Errorf("compile embedded fork preference %s schema: %w", name, err))
		}
		schemas[name] = compiled
		if definition.Schema == nil {
			byType[definition.Type] = compiled
		}
	}
	return &CompiledCatalog{definitions: definitions, schemas: schemas}
}

// Lookup reports whether the named preference is locked and present
func (catalog *CompiledCatalog) Lookup(name string) (locked, present bool) {
	definition, present := catalog.definitions.Preferences[name]
	return definition.Locked, present
}

func (catalog *CompiledCatalog) Validate(values map[string]any) error {
	_, err := catalog.Values(firefox.Profile{}, values)
	return err
}

func (catalog *CompiledCatalog) Values(profile firefox.Profile, values map[string]any) (map[string]any, error) {
	return catalog.definitions.values(profile, values, catalog.schemas)
}

func (definition Definition) schema() Schema {
	if definition.Schema != nil {
		return *definition.Schema
	}
	typ := definition.Type
	if typ == "decimal" {
		typ = "number"
	}
	schema := Schema{}
	if typ != "any" {
		schema["type"] = typ
	}
	if typ == "integer" {
		schema["minimum"], schema["maximum"] = math.MinInt32, math.MaxInt32
	}
	return schema
}

func (catalog Catalog) Validate(values map[string]any) error {
	_, err := catalog.Values(firefox.Profile{}, values)
	return err
}

func (catalog Catalog) Values(profile firefox.Profile, values map[string]any) (map[string]any, error) {
	return catalog.values(profile, values, nil)
}

func (catalog Catalog) values(profile firefox.Profile, values map[string]any, schemas map[string]*CompiledSchema) (map[string]any, error) {
	result := make(map[string]any, len(values))
	var errs []error
	for name, value := range values {
		definition, ok := catalog.Preferences[name]
		if !ok {
			errs = append(errs, fmt.Errorf("unknown fork preference %q; use firefox.preferences for uncatalogued preferences", name))
			continue
		}
		schema := schemas[name]
		if schema == nil {
			var err error
			schema, err = definition.schema().Compile()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s schema: %w", name, err))
				continue
			}
		}
		stored, err := definition.storedValue(profile, name, value, schema)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		result[name] = stored
	}
	return result, errors.Join(errs...)
}

func (definition Definition) storedValue(profile firefox.Profile, name string, value any, schema *CompiledSchema) (any, error) {
	normalized, err := schema.validatedValue(value, name)
	if err != nil {
		return nil, err
	}
	switch definition.Type {
	case "json":
		if _, present := profile.Preferences[name]; !present && definition.Default != nil {
			encoded, err := json.Marshal(definition.Default)
			if err != nil {
				return nil, err
			}
			// Only this preference is read when merging the patch
			profile.Preferences = map[string]any{name: string(encoded)}
		}
		return firefox.MergeJSONPreference(profile, name, normalized)
	case "decimal":
		number, ok := normalized.(jsonv1.Number)
		if !ok {
			return nil, fmt.Errorf("%s: expected a decimal number", name)
		}
		decimal, err := number.Float64()
		if err != nil {
			return nil, err
		}
		return strconv.FormatFloat(decimal, 'f', -1, 64), nil
	default:
		return value, nil
	}
}

// Compile prepares a schema for repeated validation
func (schema Schema) Compile() (*CompiledSchema, error) {
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	const resource = "urn:browser:fork-preference"
	document, err := jsonutil.Normalize[any](schema)
	if err != nil {
		return nil, err
	}
	if err := compiler.AddResource(resource, document); err != nil {
		return nil, err
	}
	compiled, err := compiler.Compile(resource)
	if err != nil {
		return nil, err
	}
	return &CompiledSchema{schema: compiled}, nil
}

func (schema Schema) Validate(value any, path string) error {
	compiled, err := schema.Compile()
	if err != nil {
		return fmt.Errorf("%s schema: %w", path, err)
	}
	return compiled.Validate(value, path)
}

func (schema *CompiledSchema) Validate(value any, path string) error {
	_, err := schema.validatedValue(value, path)
	return err
}

func (schema *CompiledSchema) validatedValue(value any, path string) (any, error) {
	value, err := jsonutil.Normalize[any](value)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := schema.schema.Validate(value); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return value, nil
}
