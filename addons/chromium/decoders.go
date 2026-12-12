package chromium

import "github.com/4evy/tweezle/internal/providertoml"

func decodeConfig(data []byte, addons []ProviderAddon) (Config, error) {
	config, providers, err := providertoml.Decode[BrowserConfig, Config](data, "browser", addons)
	if err != nil {
		return Config{}, err
	}
	config.Providers = providers
	return config, nil
}
