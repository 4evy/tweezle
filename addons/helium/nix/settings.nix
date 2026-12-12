{ lib, schema }:

let
  metadata = lib.trivial.importJSON ../metadata.json;
  choice = schema.optionalChoice metadata.choices;

  inherit (schema)
    optionalBool
    optionalString
    optionalSubmodule
    ;
in
{
  completed_onboarding = optionalBool "Whether Helium's onboarding has been completed.";
  crash_reporting = choice "crash_reporting" "Helium crash-report upload mode.";

  services = optionalSubmodule {
    enabled = optionalBool "Allow Helium services globally.";
    user_consented = optionalBool "Record the user's consent to Helium services.";
    origin_override = optionalString ''
      Absolute URL using HTTPS or a loopback host. An empty value restores the
      default.
    '';
    extension_proxy = optionalBool "Proxy extension downloads made by Helium. Does not affect Tweezle's HTTP requests.";
    bangs = optionalBool "Fetch and enable Helium's native search bangs.";
    spellcheck_files = optionalBool "Allow Helium to fetch spellcheck dictionaries.";
    browser_updates = optionalBool ''
      Allow browser update checks where supported by the build. Component
      update checks also require acceptance of the relevant services schema.
    '';
    web_push = optionalBool "Allow push notifications when Helium Web Push is enabled.";
    ublock_assets = optionalBool "Allow Helium to update its bundled uBlock assets.";
  } "Helium-only service controls.";

  appearance = optionalSubmodule {
    ui_density = choice "appearance.ui_density" "Browser UI density across all profiles.";
    layout = choice "appearance.layout" "Helium browser layout.";
    vertical_right_aligned = optionalBool "Place Helium vertical tabs on the right.";
    centered_location_bar = optionalBool "Center Helium's location bar.";
    minimal_location_bar = optionalBool "Use Helium's minimal location bar.";
    rounded_frame = optionalBool "Round Helium's web-content frame.";
    show_progress_bar = optionalBool "Show Helium's page-loading progress bar.";
    native_frame_materials = optionalBool "Use native frame materials where supported.";
    zen_mode = optionalBool "Enable Helium zen mode.";
    zen_mode_sidebar_pinned = optionalBool "Keep the zen-mode sidebar visible.";
    zen_mode_top_chrome_pinned = optionalBool "Keep top chrome visible in zen mode.";
  } "Helium-only appearance controls.";

  behavior = optionalSubmodule {
    persistent_pins = optionalBool "Restore pinned tabs on startup.";
    new_tab_next_to_active = optionalBool "Open new tabs next to the active tab.";
    cycle_tabs_by_most_recent_use = optionalBool "Cycle tabs in most-recently-used order.";
    shift_right_click_menu = optionalBool "Enable Helium's Shift-right-click menu behavior.";
    copy_page_url_shortcut = optionalBool "Enable Helium's copy-page-URL shortcut.";
    vertical_collapse_shortcut = optionalBool "Enable Helium's vertical-tab collapse shortcut.";
    suppress_default_browser_prompt = optionalBool "Suppress Helium's default-browser prompt.";
  } "Helium-only tab and shortcut behavior.";

  privacy = optionalSubmodule {
    global_privacy_control = optionalBool "Send the Global Privacy Control signal.";
    noise = optionalBool "Enable Helium's anti-fingerprinting noise.";
  } "Helium-only privacy controls.";

  toolbar = optionalSubmodule {
    show_back_button = optionalBool "Show Helium's back button.";
    show_reload_button = optionalBool "Show Helium's reload button.";
    show_avatar_button = optionalBool "Show Helium's avatar button.";
    show_extensions_button = optionalBool "Show Helium's extensions button.";
    show_menu_button = optionalBool "Show Helium's app-menu button.";
    show_media_button = optionalBool "Show Helium's media button.";
    show_vertical_tabs_collapse_button = optionalBool "Show the vertical-tabs collapse button.";
    show_dynamic_new_tab_button = optionalBool "Show Helium's dynamic new-tab button.";
    show_page_zoom_indicator = optionalBool "Show Helium's page-zoom indicator.";
  } "Helium-only toolbar controls.";
}
