// Package waterfox implements Waterfox tree tabs, grouping, private tabs,
// feed-reader preferences, and appearance options
package waterfox

import (
	_ "embed"
	"fmt"
	"maps"

	"github.com/4evy/tweezle/addons/firefox"
	"github.com/4evy/tweezle/addons/foundation/firefox/settings"
	jsonutil "github.com/4evy/tweezle/internal/json"
)

//go:embed metadata.json
var embeddedMetadata []byte
var catalog = settings.LoadCompiled(embeddedMetadata)

//go:embed appearance.json
var embeddedAppearance []byte

type appearanceCatalog map[string]map[string]map[string]bool

var appearance = loadAppearance()

type Config struct {
	Preferences map[string]any    `toml:"preferences"`
	Appearance  map[string]string `toml:"appearance"`
}

func Addon() firefox.ProviderAddon { return firefox.NewProviderAddon[Config]("waterfox") }
func (Config) Variant() string     { return "waterfox" }
func Metadata() settings.Catalog   { return settings.Load(embeddedMetadata) }
func loadAppearance() appearanceCatalog {
	result, err := jsonutil.Strict.Unmarshal[appearanceCatalog](embeddedAppearance)
	if err != nil {
		panic(fmt.Errorf("decode Waterfox appearance: %w", err))
	}
	return result
}
func (config Config) values() (map[string]any, error) {
	values := make(map[string]any, len(config.Preferences))
	maps.Copy(values, config.Preferences)
	for group, choice := range config.Appearance {
		choices, ok := appearance[group]
		if !ok {
			return nil, fmt.Errorf("unknown Waterfox appearance group %q", group)
		}
		chosen, ok := choices[choice]
		if !ok {
			return nil, fmt.Errorf("unknown %s choice %q", group, choice)
		}
		for _, preferences := range choices {
			for name := range preferences {
				if _, present := config.Preferences[name]; present {
					return nil, fmt.Errorf("%s conflicts with appearance.%s", name, group)
				}
				values[name] = chosen[name]
			}
		}
	}
	return values, nil
}
func (config Config) Validate() error {
	values, err := config.values()
	if err != nil {
		return err
	}
	return catalog.Validate(values)
}
func (config Config) Prepare(profile firefox.Profile) (firefox.Contribution, error) {
	values, err := config.values()
	if err != nil {
		return firefox.Contribution{}, err
	}
	preferences, err := catalog.Values(profile, values)
	return firefox.Contribution{Preferences: preferences}, err
}
