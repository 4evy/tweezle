// Package providertoml separates registered provider tables from engine settings
package providertoml

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/4evy/tweezle"
	"github.com/4evy/tweezle/internal/reflectutil"
	"github.com/pelletier/go-toml/v2"
)

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func ValidName(name string) bool { return namePattern.MatchString(name) }

type Addon[P any] struct {
	Name   string
	Decode func([]byte) (P, error)
}

// Decode reserves the engine's fields and consumes provider tables in
// registration order. Unregistered tables reach the strict engine decoder
func Decode[Shared, Document, P any](data []byte, section string, addons []Addon[P]) (Document, []P, error) {
	var zero Document
	if len(addons) == 0 {
		doc, err := tweezle.DecodeTOML[Document](data)
		return doc, nil, err
	}
	reserved := map[string]bool{}
	for field := range reflect.TypeFor[Shared]().Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("toml"), ",")
		reserved[name] = true
	}
	for _, a := range addons {
		if !ValidName(a.Name) || reserved[a.Name] || a.Decode == nil {
			return zero, nil, fmt.Errorf("invalid, reserved or duplicate %s provider registration %q", section, a.Name)
		}
		reserved[a.Name] = true
	}

	var document map[string]any
	if err := toml.Unmarshal(data, &document); err != nil {
		return zero, nil, err
	}
	engine, _ := document[section].(map[string]any)
	var providers []P
	for _, a := range addons {
		value, present := engine[a.Name]
		if !present {
			continue
		}
		table, ok := value.(map[string]any)
		if !ok {
			return zero, nil, fmt.Errorf("%s.%s must be a table", section, a.Name)
		}
		encoded, err := toml.Marshal(table)
		if err != nil {
			return zero, nil, fmt.Errorf("encode %s.%s: %w", section, a.Name, err)
		}
		provider, err := a.Decode(encoded)
		if err != nil {
			return zero, nil, fmt.Errorf("%s.%s: %w", section, a.Name, err)
		}
		if reflectutil.IsNil(provider) {
			return zero, nil, fmt.Errorf("%s.%s addon returned no provider", section, a.Name)
		}
		providers = append(providers, provider)
		delete(engine, a.Name)
	}
	if len(providers) > 0 {
		encoded, err := toml.Marshal(document)
		if err != nil {
			return zero, nil, err
		}
		data = encoded
	}
	doc, err := tweezle.DecodeTOML[Document](data)
	return doc, providers, err
}
