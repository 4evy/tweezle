package firefox

import (
	"fmt"

	"github.com/4evy/tweezle"
	foundation "github.com/4evy/tweezle/addons/foundation/firefox"
	"github.com/4evy/tweezle/internal/providertoml"
	"github.com/4evy/tweezle/internal/reflectutil"
)

// Provider prepares fork-specific preferences and native files while the engine
// holds the profile lock. Preparation must not write files or mutate config
// The engine validates every contribution before writing any of them
type Provider interface {
	Variant() string
	Validate() error
	Prepare(Profile) (Contribution, error)
}

type Profile = foundation.Profile
type Contribution = foundation.Contribution
type ProfileFile = foundation.ProfileFile

type ProviderAddon struct {
	Name   string
	Decode func([]byte, tweezle.Source) (Provider, error)
}

func NewProviderAddon[T Provider](name string) ProviderAddon {
	return ProviderAddon{Name: name, Decode: func(data []byte, source tweezle.Source) (Provider, error) {
		config, err := tweezle.DecodeTOML[T](data)
		if err != nil {
			return nil, err
		}
		if resolver, ok := any(&config).(interface{ ResolvePaths(string) }); ok {
			resolver.ResolvePaths(source.Directory)
		}
		return config, nil
	}}
}

func (config Config) validateProviders() error {
	if len(config.Providers) > 1 {
		return fmt.Errorf("firefox accepts one fork provider per configuration")
	}
	for _, provider := range config.Providers {
		if reflectutil.IsNil(provider) {
			return fmt.Errorf("firefox provider is nil")
		}
		if config.Variant != "" && config.Variant != provider.Variant() {
			return fmt.Errorf("firefox variant %q conflicts with %s provider", config.Variant, provider.Variant())
		}
		if err := provider.Validate(); err != nil {
			return fmt.Errorf("firefox.%s: %w", provider.Variant(), err)
		}
	}
	return nil
}

func decodeConfig(data []byte, source tweezle.Source, addons []ProviderAddon) (Config, error) {
	type document struct {
		Firefox Config `toml:"firefox"`
	}
	tables := make([]providertoml.Addon[Provider], len(addons))
	for i, addon := range addons {
		tables[i].Name = addon.Name
		if addon.Decode != nil {
			tables[i].Decode = func(table []byte) (Provider, error) { return addon.Decode(table, source) }
		}
	}
	decoded, providers, err := providertoml.Decode[Config, document](data, "firefox", tables)
	if err != nil {
		return Config{}, err
	}
	decoded.Firefox.Providers = providers
	return decoded.Firefox, nil
}
