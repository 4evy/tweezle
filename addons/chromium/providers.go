package chromium

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/4evy/tweezle/internal/chromiumflags"
	"github.com/4evy/tweezle/internal/providertoml"
	"github.com/4evy/tweezle/internal/reflectutil"
)

const unsupportedExtensionRuntimeMessage = "this browser does not support runtime extension configuration from unpacked extensions; use direct storage settings or managed policies"

// Resolve static contributions once per operation. Contextual providers still
// see the effective browser config when their contributions are applied
type resolvedProvider struct {
	defaults   Contribution
	contextual BrowserContextProvider
}

func (provider resolvedProvider) forBrowser(config BrowserConfig) (Contribution, error) {
	if provider.contextual != nil {
		return provider.contextual.ContributionsForBrowser(config)
	}
	return provider.defaults, nil
}

type resolvedConfig struct {
	Config
	contributions         []resolvedProvider
	namespace             string
	supportsManifestV2    *bool
	supportsLoadExtension *bool
}

func (config Config) resolveProviders() (resolvedConfig, error) {
	resolved := resolvedConfig{Config: config, contributions: make([]resolvedProvider, 0, len(config.Providers))}
	var errs []error
	for _, provider := range config.Providers {
		if reflectutil.IsNil(provider) {
			errs = append(errs, errors.New("browser provider must not be nil"))
			continue
		}
		if err := provider.Validate(); err != nil {
			errs = append(errs, err)
			continue
		}
		defaults := provider.Contributions()
		resolved.supportsLoadExtension = cmp.Or(defaults.SupportsLoadExtension, resolved.supportsLoadExtension)
		resolved.supportsManifestV2 = cmp.Or(defaults.SupportsManifestV2, resolved.supportsManifestV2)
		contextual, _ := provider.(BrowserContextProvider)
		resolved.contributions = append(resolved.contributions, resolvedProvider{defaults: defaults, contextual: contextual})
	}
	resolved.supportsManifestV2 = cmp.Or(config.Browser.SupportsManifestV2, resolved.supportsManifestV2)
	namespace, err := config.policyNamespace()
	resolved.namespace = namespace
	errs = append(errs, err)
	return resolved, errors.Join(errs...)
}

// Chrome-branded builds no longer honor automatic unpacked loading by flag
// Other products retain their existing behavior unless they declare a limit
func (config resolvedConfig) validateExtensionLoading() error {
	if config.supportsLoadExtension == nil || *config.supportsLoadExtension {
		return nil
	}
	for _, runtime := range config.ExtensionSettings.Runtime {
		if !runtime.builtin {
			return errors.New(unsupportedExtensionRuntimeMessage)
		}
	}
	if len(config.Extensions.LoadedIDs(nil)) != 0 || hasLoadExtensionFlag(config.Browser.Flags) {
		return errors.New("this browser does not support --load-extension; use store or CRX installation, or load unpacked extensions manually in the browser")
	}
	return nil
}

// Chromium accepts both POSIX switch prefixes, trims ASCII whitespace, and
// stops parsing switches at '--'
// https://github.com/chromium/chromium/blob/main/base/command_line.cc
func hasLoadExtensionFlag(flags []string) bool {
	before, _ := chromiumflags.Split(flags)
	return slices.ContainsFunc(before, func(arg string) bool {
		name, _ := chromiumflags.Switch(arg)
		return name == "load-extension"
	})
}

func (config Config) policyNamespace() (string, error) {
	namespace := ""
	for _, provider := range config.Providers {
		if reflectutil.IsNil(provider) {
			continue
		}
		scoped, ok := provider.(PolicyNamespaceProvider)
		if !ok {
			continue
		}
		current := scoped.PolicyNamespace()
		if !providertoml.ValidName(current) {
			return "", fmt.Errorf("invalid managed policy namespace %q", current)
		}
		if namespace != "" && namespace != current {
			return "", fmt.Errorf("cannot combine %s and %s managed policy providers", namespace, current)
		}
		namespace = current
	}
	return cmp.Or(namespace, "chromium"), nil
}
