package chromium

import (
	"fmt"
	"maps"

	"github.com/4evy/tweezle/addons/foundation/chrome/extensions"
)

// MergeManagedPolicies combines policy contributions across configurations
// The managed policy store is process-wide, so conflicting values are rejected
func MergeManagedPolicies(configs ...Config) (map[string]any, error) {
	documents := make([]map[string]any, 0, len(configs))
	namespace := ""
	for _, input := range configs {
		config, providerErr := input.resolveProviders()
		if err := config.useBundledUBlock(); err != nil {
			return nil, err
		}
		if providerErr != nil {
			return nil, providerErr
		}
		current := config.namespace
		if namespace != "" && namespace != current {
			return nil, fmt.Errorf("cannot merge %s and %s managed policy stores", namespace, current)
		}
		namespace = current
		if err := config.UBlock.Validate(); err != nil {
			return nil, err
		}
		policies := map[string]any{}
		aliases := map[string]string{}
		browserConfig := config.Browser.normalized()
		for _, provider := range config.contributions {
			contribution, err := provider.forBrowser(browserConfig)
			if err != nil {
				return nil, err
			}
			maps.Copy(policies, contribution.ManagedPolicies)
			maps.Copy(aliases, contribution.ExtensionIDAliases)
		}
		maps.Copy(aliases, config.Browser.ExtensionIDAliases)
		if err := extensions.ValidateIDAliases(aliases); err != nil {
			return nil, err
		}
		policies, err := mergeUBlockPolicies(policies, config.UBlock.ManagedPolicies(aliases, config.Extensions.ChromeStoreUpdateURL))
		if err != nil {
			return nil, err
		}
		documents = append(documents, policies)
	}
	return MergePolicyDocuments(documents...)
}
