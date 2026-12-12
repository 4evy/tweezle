package metadata

import (
	"errors"
	"reflect"

	"github.com/4evy/tweezle/addons/foundation/chrome/profile"
	"github.com/4evy/tweezle/internal/reflectutil"
)

// PreferenceValues joins TOML field names to the catalog and choice tables
// Pointer fields include explicit zero values; empty enum strings are omitted
func (metadata Product) PreferenceValues(
	catalog Catalog,
	config any,
) []profile.Value {
	values := profile.NewBuilder(nil, len(catalog))
	metadata.AppendPreferences(&values, catalog, config)
	return values.Values()
}

// AppendPreferences adds configured catalog values after any preset defaults
func (metadata Product) AppendPreferences(values *profile.Builder, catalog Catalog, config any) {
	for name, option := range reflectutil.TOMLFields(config) {
		path, exists := catalog[name]
		if !exists {
			continue
		}
		if option.Kind() == reflect.Pointer {
			if option.IsNil() {
				continue
			}
			option = option.Elem()
		}
		if choice, exists := metadata.Choices[name]; exists {
			if value, configured := choice.Value(option.String()); configured {
				values.AddPath(path, value)
			}
		} else {
			values.AddPath(path, option.Interface())
		}
	}
}

// ValidateChoices checks all enum settings against the metadata tables
func (metadata Product) ValidateChoices(config any) error {
	var errs []error
	for name, option := range reflectutil.TOMLFields(config) {
		if choice, exists := metadata.Choices[name]; exists {
			errs = append(errs, choice.Validate(option.String()))
		}
	}
	return errors.Join(errs...)
}

// BoolOptions retains the optional switches under their TOML field names
func BoolOptions(config any) map[string]*bool {
	options := map[string]*bool{}
	for name, option := range reflectutil.TOMLFields(config) {
		options[name] = option.Interface().(*bool)
	}
	return options
}
