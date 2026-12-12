package firefox

import (
	"cmp"
	_ "embed"
	"fmt"
	"slices"

	jsonutil "github.com/4evy/tweezle/internal/json"
)

type variant struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	LinuxLauncher string `json:"linux_launcher"`
	MacApp        string `json:"mac_app"`
	MacLauncher   string `json:"mac_launcher"`
}

// variants.json defines bundled identities in the public Variants order
//
//go:embed variants.json
var embeddedVariants []byte

// Presets provide executable identities only. Profile paths remain explicit
// because Firefox uses random profile names and forks can change their roots
// Unknown variants use the same engine with explicitly configured app paths
var variants, variantNames = loadVariants()

func loadVariants() (map[string]variant, []string) {
	catalog, err := jsonutil.Strict.Unmarshal[[]variant](embeddedVariants)
	if err != nil {
		panic(fmt.Errorf("decode Firefox variants: %w", err))
	}
	presets := make(map[string]variant, len(catalog))
	names := make([]string, len(catalog))
	for index, preset := range catalog {
		presets[preset.ID] = preset
		names[index] = preset.ID
	}
	return presets, names
}

func (config Config) defaults() Config {
	if config.Variant == "" && len(config.Providers) == 1 {
		config.Variant = config.Providers[0].Variant()
	}
	config.Variant = cmp.Or(config.Variant, "firefox")
	preset, known := variants[config.Variant]
	config.Name = cmp.Or(config.Name, preset.Name, config.Variant)
	config.ExecutableName = cmp.Or(config.ExecutableName, config.Variant+"-configured")
	config.Linux.LauncherName = cmp.Or(config.Linux.LauncherName, preset.LinuxLauncher)
	if known {
		config.MacOS.AppDir = cmp.Or(config.MacOS.AppDir, "/Applications/"+preset.MacApp+".app")
		config.MacOS.LauncherPath = cmp.Or(config.MacOS.LauncherPath, "Contents/MacOS/"+preset.MacLauncher)
	}
	return config
}

// Variants lists the bundled identity presets. Explicit paths also support
// unlisted Gecko forks without requiring a new provider or engine
func Variants() []string {
	return slices.Clone(variantNames)
}
