package brave

import (
	"cmp"
	"errors"

	"github.com/4evy/tweezle/addons/chromium"
	"github.com/4evy/tweezle/addons/foundation/chrome/profile"
)

// Config exposes preferences implemented by Brave rather than upstream
// Chromium. Every field is opt-in; an omitted value leaves the profile alone
type Config struct {
	// Edition identifies an installed Origin edition rather than emulating it
	// Auto detects standalone paths and an activated upgrade's Local State
	Edition        Edition `toml:"edition"`
	originDefaults map[string]bool
	// Origin reproduces Brave Origin's policy defaults and branded UI defaults
	// on an ordinary Brave installation without changing purchase or SKU state
	Origin bool `toml:"origin"`
	// DisableWeb3 turns off Wallet, Rewards, and decentralized-domain resolution
	DisableWeb3 bool `toml:"disable_web3"`
	// These presets affect only their named category, leaving other services alone
	DisableAI         bool `toml:"disable_ai"`
	DisableTelemetry  bool `toml:"disable_telemetry"`
	DisablePromotions bool `toml:"disable_promotions"`
	// DisableAnnoyances additionally turns off Brave's bundled promotions,
	// sponsored content, telemetry, AI, VPN, News, Talk, and similar services
	DisableAnnoyances bool `toml:"disable_annoyances"`

	Tabs     TabsConfig     `toml:"tabs"`
	Toolbar  ToolbarConfig  `toml:"toolbar"`
	Behavior BehaviorConfig `toml:"behavior"`
	Sidebar  SidebarConfig  `toml:"sidebar"`
	Shields  ShieldsConfig  `toml:"shields"`
	Features FeaturesConfig `toml:"features"`
	AI       AIConfig       `toml:"ai"`
	VPN      VPNConfig      `toml:"vpn"`

	// ProfileValues and LocalStateValues are deliberately unbounded escape
	// hatches for Brave preferences that are newer than this package or too
	// specialized for a named field. They run after all typed settings
	ProfileValues    []chromium.PreferenceValue `toml:"profile_values"`
	LocalStateValues []chromium.PreferenceValue `toml:"local_state_values"`
	// ManagedPolicies contains Chromium enterprise-policy names and values
	// The profile patcher cannot make these managed; policy render emits
	// the policy document that Brave must read from the platform policy store
	ManagedPolicies map[string]any `toml:"managed_policies"`
}

type TabsConfig struct {
	HoverMode                     TabHoverMode    `toml:"hover_mode"`
	Vertical                      *bool           `toml:"vertical"`
	Collapsed                     *bool           `toml:"collapsed"`
	ExpandedStatePerWindow        *bool           `toml:"expanded_state_per_window"`
	ShowWindowTitle               *bool           `toml:"show_window_title"`
	HideCompletelyWhenCollapsed   *bool           `toml:"hide_completely_when_collapsed"`
	Floating                      *bool           `toml:"floating"`
	ShowToggleButton              *bool           `toml:"show_toggle_button"`
	ExpandedWidth                 *int            `toml:"expanded_width"`
	OnRight                       *bool           `toml:"on_right"`
	ShowScrollbar                 *bool           `toml:"show_scrollbar"`
	Tree                          *bool           `toml:"tree"`
	SharedPinned                  *bool           `toml:"shared_pinned"`
	AlwaysHideCloseButton         *bool           `toml:"always_hide_close_button"`
	MiddleClickClose              *bool           `toml:"middle_click_close"`
	DisableClickableMuteIndicator *bool           `toml:"disable_clickable_mute_indicator"`
	MinWidth                      TabMinWidthMode `toml:"min_width"`
	ScrollableHorizontal          *bool           `toml:"scrollable_horizontal"`
	ShowHorizontalScrollButtons   *bool           `toml:"show_horizontal_scroll_buttons"`
	AlwaysUseMiniAccentIcon       *bool           `toml:"always_use_mini_accent_icon"`
	CompactHorizontal             *bool           `toml:"compact_horizontal"`
}

type ToolbarConfig struct {
	LocationBarWide       *bool `toml:"location_bar_wide"`
	WebViewRoundedCorners *bool `toml:"web_view_rounded_corners"`
	SubtleAppMenuLogo     *bool `toml:"subtle_app_menu_logo"`
	ShowBookmarksButton   *bool `toml:"show_bookmarks_button"`
	ShowSidePanelButton   *bool `toml:"show_side_panel_button"`
	ShowScreenshotButton  *bool `toml:"show_screenshot_button"`
}

type BehaviorConfig struct {
	CycleTabsByMostRecentUse *bool `toml:"cycle_tabs_by_most_recent_use"`
	ConfirmWindowClose       *bool `toml:"confirm_window_close"`
	CloseWindowWithLastTab   *bool `toml:"close_window_with_last_tab"`
	ShowFullscreenReminder   *bool `toml:"show_fullscreen_reminder"`
	// False requires installing the rendered managed policy to suppress the
	// prompt; true leaves Brave's upstream prompt behavior in place
	ShowDefaultBrowserPrompt *bool `toml:"show_default_browser_prompt"`
	WaybackMachineAutoCheck  *bool `toml:"wayback_machine_auto_check"`
}

type AIConfig struct {
	// Page-content upload consent is independent of enabling Leo or local AI
	TabOrganizationSendPageContent *bool `toml:"tab_organization_send_page_content"`
}

type VPNConfig struct {
	WireGuardAllowLANTraffic *bool `toml:"wireguard_allow_lan_traffic"`
}

type SidebarConfig struct {
	Show SidebarShowMode `toml:"show"`
}

type ShieldsConfig struct {
	AdBlockOnlyMode *bool   `toml:"adblock_only_mode"`
	CustomFilters   *string `toml:"custom_filters"`
	FacebookEmbeds  *bool   `toml:"facebook_embeds"`
	TwitterEmbeds   *bool   `toml:"twitter_embeds"`
	LinkedInEmbeds  *bool   `toml:"linkedin_embeds"`
}

type TabHoverMode string

const (
	TabHoverTooltip         TabHoverMode = "tooltip"
	TabHoverCard            TabHoverMode = "card"
	TabHoverCardWithPreview TabHoverMode = "card_with_preview"
)

type TabMinWidthMode string

const (
	TabMinWidthDefault TabMinWidthMode = "default"
	TabMinWidthMinimum TabMinWidthMode = "minimum"
	TabMinWidthMedium  TabMinWidthMode = "medium"
	TabMinWidthLarge   TabMinWidthMode = "large"
	TabMinWidthFull    TabMinWidthMode = "full"
)

type SidebarShowMode string

const (
	SidebarShowAlways    SidebarShowMode = "always"
	SidebarShowMouseover SidebarShowMode = "mouseover"
	SidebarShowNever     SidebarShowMode = "never"
)

func (config Config) HasProfilePreferences() bool {
	return config.resolvePreferences().HasProfilePreferences()
}

func (config resolvedPreferences) HasProfilePreferences() bool {
	return len(config.profilePreferenceValues()) > 0 ||
		config.features["tor"] != nil
}

func (config Config) HasLocalStatePreferences() bool {
	return config.resolvePreferences().HasLocalStatePreferences()
}

func (config resolvedPreferences) HasLocalStatePreferences() bool {
	return len(config.localStatePreferenceValues()) > 0 ||
		config.features["ads"] != nil ||
		config.Behavior.ShowDefaultBrowserPrompt != nil ||
		config.DisableAnnoyances || config.Origin
}

func (config Config) Validate() error {
	return errors.Join(
		config.Edition.Validate(),
		config.validateOriginFeatures(),
		metadata.ValidateChoices(config),
		config.validateManagedPolicies(),
	)
}

func (config Config) PatchPreferences(preferences map[string]any) error {
	return config.resolvePreferences().PatchPreferences(preferences)
}

func (config resolvedPreferences) PatchPreferences(preferences map[string]any) error {
	if err := config.clearMigratedProfilePreferences(preferences); err != nil {
		return err
	}
	return chromium.PatchPreferenceValues(
		preferences,
		config.profilePreferenceValues(),
		"set Brave preference",
	)
}

func (config Config) PatchLocalState(localState map[string]any) error {
	return config.resolvePreferences().PatchLocalState(localState)
}

func (config resolvedPreferences) PatchLocalState(localState map[string]any) error {
	if err := config.clearMigratedLocalState(localState); err != nil {
		return err
	}
	return chromium.PatchPreferenceValues(
		localState,
		config.localStatePreferenceValues(),
		"set Brave Local State preference",
	)
}

func (config resolvedPreferences) profilePreferenceValues() []chromium.PreferenceValue {
	if config.Origin {
		config.Sidebar.Show = cmp.Or(config.Sidebar.Show, SidebarShowNever)
		config.Toolbar.ShowSidePanelButton = cmp.Or(config.Toolbar.ShowSidePanelButton, new(false))
	}
	values := config.featureProfilePreferences()
	// Brave migrates its legacy key on startup. Keep both in sync for
	// profiles shared across releases before applying explicit overrides
	if mru := config.Behavior.CycleTabsByMostRecentUse; mru != nil {
		values.AddPath(profile.CtrlTabMRU, *mru)
	}
	metadata.AppendPreferences(&values, metadata.Profile, config.Config)
	values.Append(config.ProfileValues...)
	return values.Values()
}

func (config resolvedPreferences) localStatePreferenceValues() []chromium.PreferenceValue {
	values := config.featureLocalStatePreferences()
	metadata.AppendPreferences(&values, metadata.LocalState, config.Config)
	values.Append(config.LocalStateValues...)
	return values.Values()
}

func (mode TabHoverMode) PreferenceValue() (int, bool) {
	return metadata.Choice("tabs.hover_mode").Value(mode)
}

func (mode TabMinWidthMode) PreferenceValue() (int, bool) {
	return metadata.Choice("tabs.min_width").Value(mode)
}

func (mode SidebarShowMode) PreferenceValue() (int, bool) {
	return metadata.Choice("sidebar.show").Value(mode)
}

// Contributions supplies this browser's additions to the shared Chromium engine
func (config Config) Contributions() chromium.Contribution {
	preferences := config.resolvePreferences()
	contribution := chromium.PreferenceContributions(preferences)
	contribution.SupportsManifestV2 = new(true)
	contribution.ManagedPolicies = preferences.ManagedPolicyValues()
	return contribution
}

var _ chromium.Provider = Config{}
