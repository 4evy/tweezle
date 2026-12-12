package chromium

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/4evy/tweezle/addons/foundation/chrome/ublock"
)

// useBundledUBlock selects a provider's component before validating or adding
// downloads. Copy the user configuration so resolving defaults cannot mutate it
func (config *resolvedConfig) useBundledUBlock() error {
	if config.UBlock.Origin == nil {
		return nil
	}
	for _, provider := range config.contributions {
		id := provider.defaults.BundledUBlockOriginID
		if id == "" {
			continue
		}
		origin := *config.UBlock.Origin
		if origin.Install != nil && *origin.Install {
			return errors.New("this browser bundles uBlock Origin; omit ublock.origin.install or set it to false to configure the bundled copy")
		}
		if origin.ExtensionDir != "" || (origin.ID != "" && origin.ID != id) {
			return errors.New("this browser's uBlock Origin settings must target its bundled component; omit extension_dir and id")
		}
		origin.Install = new(false)
		origin.Builtin = true
		origin.ID = id
		config.UBlock.Origin = &origin
	}
	return nil
}

func (config *Config) resolveUBlockPaths(directory string) {
	resolve := func(installation *ublock.Installation) {
		installation.SettingsFile = resolveConfigPath(directory, installation.SettingsFile)
		installation.ExtensionDir = resolveConfigPath(directory, installation.ExtensionDir)
	}
	if config.UBlock.Origin != nil {
		resolve(&config.UBlock.Origin.Installation)
	}
	if config.UBlock.Lite != nil {
		resolve(&config.UBlock.Lite.Installation)
	}
}

func (browser *Browser) configureUBlock() error {
	if origin := browser.UBlock.Origin; origin != nil {
		if browser.Config.SupportsManifestV2 != nil && !*browser.Config.SupportsManifestV2 {
			return browser.manifestV2Error()
		}
		script, err := origin.Script()
		if err != nil {
			return err
		}
		if script != "" {
			browser.ExtensionRuntime = append(browser.ExtensionRuntime, ExtensionRuntimeConfig{
				ID: origin.InstalledID(), Page: "dashboard.html", Script: "builtin:ublock.origin",
				ExtensionDir: origin.ExtensionDir, scriptBody: script, builtin: origin.Builtin, native: true, nativeIDExplicit: origin.ID != "",
			})
		}
	}
	policies, err := mergeUBlockPolicies(browser.ManagedPolicies, browser.UBlock.ManagedPolicies(browser.Config.ExtensionIDAliases, browser.Extensions.ChromeStoreUpdateURL))
	if err != nil {
		return err
	}
	browser.ManagedPolicies = policies
	return nil
}

func (browser Browser) uBlockStorageSources(options ApplyOptions) ([]SettingsSource, error) {
	if browser.UBlock.Lite == nil {
		return nil, nil
	}
	if err := browser.ensureProfileNotRunning(options.ProfileDir); err != nil {
		return nil, err
	}
	id := browser.UBlock.Lite.InstalledID()
	if alias := options.ExtensionIDAliases[id]; alias != "" {
		id = alias
	}
	source, err := browser.UBlock.Lite.ProfileStorageSource(options.ProfileDir, id)
	if err != nil {
		return nil, err
	}
	if source.Data == nil {
		return nil, nil
	}
	return []SettingsSource{source}, nil
}

func (browser Browser) manifestV2Error() error {
	return fmt.Errorf("%s does not support Manifest V2 required by uBlock Origin; use [ublock.lite] (Manifest V3) instead", browser.Config.Name)
}

// Version overrides for downloads cannot establish runtime support. Query the
// executable unless a product provider or the user declares its capability
func (browser Browser) checkUBlockCapability(ctx context.Context, executable string) error {
	if browser.UBlock.Origin == nil {
		return nil
	}
	if supported := browser.Config.SupportsManifestV2; supported != nil {
		if !*supported {
			return browser.manifestV2Error()
		}
		return nil
	}
	if executable == "" {
		if runtime.GOOS == "darwin" {
			executable = filepath.Join(expandPathTemplate(browser.Config.MacOS.AppDir), browser.Config.MacOS.LauncherPath)
		} else {
			executable = filepath.Join(browser.linuxAppDir(&InstallOptions{}), browser.Config.Linux.LauncherName)
		}
	}
	identity, err := browser.readIdentity(ctx, executable)
	if err != nil {
		return fmt.Errorf("cannot determine Manifest V2 support: %w; set browser.supports_manifest_v2 explicitly for this browser", err)
	}
	_, version, _ := strings.Cut(identity.Product, "/")
	major, _, _ := strings.Cut(version, ".")
	number, err := strconv.Atoi(major)
	if err != nil {
		return errors.New("cannot determine Manifest V2 support from browser version; set browser.supports_manifest_v2 explicitly")
	}
	if number >= 139 {
		return fmt.Errorf("%w; if this Chromium fork retains MV2, set browser.supports_manifest_v2 = true", browser.manifestV2Error())
	}
	return nil
}

// Extension dictionaries are independent contributions. Merge their members
// while rejecting conflicting settings for the same extension
func mergeUBlockPolicies(existing, native map[string]any) (map[string]any, error) {
	out := overlayValues(existing, nil)
	for key, value := range native {
		previous, found := existing[key]
		if !found {
			out[key] = value
			continue
		}
		left, leftObject := previous.(map[string]any)
		right, rightObject := value.(map[string]any)
		if leftObject && rightObject {
			combined, err := mergeUBlockPolicies(left, right)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			out[key] = combined
			continue
		}
		if _, err := MergePolicyDocuments(map[string]any{key: previous}, map[string]any{key: value}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (config resolvedConfig) validateUBlockCapability() error {
	supported := config.supportsManifestV2
	if config.UBlock.Origin != nil && supported != nil && !*supported {
		return errors.New("browser does not support Manifest V2 required by uBlock Origin; use [ublock.lite] (Manifest V3) instead")
	}
	return nil
}
