// Package edge contributes Microsoft Edge policies to the Chromium engine
package edge

import (
	_ "embed"
	"fmt"

	"github.com/4evy/tweezle/addons/chromium"
	"github.com/4evy/tweezle/addons/foundation/chrome/policies"
)

//go:embed metadata.json
var metadataJSON []byte

var metadata = policies.MustLoad(metadataJSON)

// Addon registers the opt-in [browser.edge] TOML table
func Addon() chromium.ProviderAddon {
	return chromium.NewProviderAddon[Config]("edge")
}

// Config selects enforced policies, not editable profile defaults
// Omitted values leave policy intent unset; raw policies must agree with named
// settings. Policy sources and platform/account limits are in metadata.json
type Config struct {
	Signin                   string         `toml:"signin"`
	Sync                     *bool          `toml:"sync"`
	PasswordManager          *bool          `toml:"password_manager"`
	SearchSuggestions        *bool          `toml:"search_suggestions"`
	DefaultBrowserCheck      *bool          `toml:"default_browser_check"`
	Sidebar                  *bool          `toml:"sidebar"`
	Shopping                 *bool          `toml:"shopping"`
	Rewards                  *bool          `toml:"rewards"`
	NewTabContent            *bool          `toml:"new_tab_content"`
	VerticalTabsAllowed      *bool          `toml:"vertical_tabs_allowed"`
	SleepingTabs             *bool          `toml:"sleeping_tabs"`
	SleepingTabsTimeout      *int           `toml:"sleeping_tabs_timeout"`
	TrackingPrevention       string         `toml:"tracking_prevention"`
	PersonalizationReporting *bool          `toml:"personalization_reporting"`
	Feedback                 *bool          `toml:"feedback"`
	Copilot                  CopilotConfig  `toml:"copilot"`
	ManagedPolicies          map[string]any `toml:"managed_policies"`
}

type CopilotConfig struct {
	AddressBarSuggestions *bool `toml:"address_bar_suggestions"`
	BrowserActions        *bool `toml:"browser_actions"`
	NewTabPage            *bool `toml:"new_tab_page"`
	ToolbarIcon           *bool `toml:"toolbar_icon"`
	PageContext           *bool `toml:"page_context"`
}

func (config Config) Validate() error {
	_, err := metadata.Resolve(config, config.ManagedPolicies)
	if err != nil {
		return fmt.Errorf("browser.edge: %w", err)
	}
	return nil
}

// Contributions assumes current consumer Edge, where Manifest V2 is retired
// The browser capability override can describe a verified managed or older build
// Source: https://github.com/MicrosoftDocs/edge-developer/blob/f8757d5112c86c2e45a42b2180f2617f27963294/microsoft-edge/extensions/developer-guide/manifest-v3.md#L14-L22
func (config Config) Contributions() chromium.Contribution {
	values, _ := metadata.Resolve(config, config.ManagedPolicies)
	return chromium.Contribution{
		ManagedPolicies:    values,
		SupportsManifestV2: new(false),
	}
}

// PolicyNamespace prevents policies for different products from being merged
func (Config) PolicyNamespace() string { return "edge" }

var _ chromium.Provider = Config{}
var _ chromium.PolicyNamespaceProvider = Config{}
