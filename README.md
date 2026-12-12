# Tweezle

Keep your browser settings in your dotfiles. Use TOML or [Nix](#nix) to
configure preferences, extensions, and launch flags. Tweezle works with
Chromium, Firefox, and their forks on Linux and macOS.

## Quick start

Set Firefox to reopen your tabs when it starts.

1. From the repository root, install Tweezle with Go 1.27.3 or later.
   Make sure Go's bin directory is on your `PATH`.

   ```sh
   go install ./cmd/tweezle
   ```

2. Open `about:profiles` in Firefox. Copy the **Root Directory** path for
   the profile you use, then quit Firefox.

3. Save this as `tweezle.toml`. Replace `/path/to/profile` with the path you
   copied. On macOS, change `linux` to `macos`.

   ```toml
   [firefox.paths.linux]
   profile_dir = "/path/to/profile"

   [firefox.preferences]
   "browser.startup.page" = 3
   ```

4. Check your configuration and apply it.

   ```sh
   tweezle config validate tweezle.toml
   tweezle apply tweezle.toml
   ```

Tweezle writes the preference to your profile's `user.js` and prints the
launcher path. After you edit `tweezle.toml`, quit Firefox and run
`tweezle apply` again.

## Examples

- Enable vertical tabs in [Brave](examples/brave.toml) or
  [Helium](examples/helium.toml).
- Set up [Zen workspaces and shortcuts](examples/zen.toml).
- [Import a uBlock Origin backup](examples/ublock/ublock.toml).
- [Configure Dark Reader and Stylus](examples/extensions/extensions.toml).

Browse [all browser examples](examples/) for more options, including Flatpak.

## Nix

`programs.tweezle.settings` configures the default browser setup. Choose
`settings.chromium` or `settings.firefox`; both generate `tweezle/tweezle.toml`.
Chromium's `extensions`, `extension_settings`, and `ublock` options belong
inside `settings.chromium` too.

Add `inputs.tweezle.url = "github:4evy/tweezle";` to your flake. For Home
Manager, pass `extraSpecialArgs = { inherit inputs; };` to
`homeManagerConfiguration`. Choose one of these Linux modules and adapt the
profile path using `chrome://version` or `about:profiles`.

<details open>
<summary><strong>Chromium settings</strong></summary>

```nix
{ inputs, pkgs, ... }:
{
  imports = [ inputs.tweezle.homeModules.default ];
  home.packages = [ pkgs.chromium ];

  programs.tweezle = {
    enable = true;
    settings.chromium = {
      name = "Chromium";
      executable_name = "chromium-configured";
      linux = {
        app_dir = "${pkgs.chromium}/bin";
        launcher_name = "chromium";
      };
      paths.linux.profile_dir = "\${config_home}/chromium/Default";
      preferences.cookies = {
        default = "session_only";
        third_party = "block";
      };
    };
  };
}
```

</details>

<details>
<summary><strong>Firefox settings</strong></summary>

```nix
{ inputs, pkgs, ... }:
{
  imports = [ inputs.tweezle.homeModules.default ];
  home.packages = [ pkgs.firefox ];

  programs.tweezle = {
    enable = true;
    settings.firefox = {
      variant = "firefox";
      paths.linux.profile_dir = "\${config_home}/mozilla/firefox/REPLACE.default-release";
      preferences."browser.startup.page" = 3;
    };
  };
}
```

</details>

Close the affected browsers before switching your Home Manager configuration.
The module installs Tweezle, writes `$XDG_CONFIG_HOME/tweezle/tweezle.toml`
(`~/.config/tweezle/tweezle.toml` by default), and runs `tweezle apply` after
linking the generation. This creates the configured launchers and updates the
configured profiles. Home Manager dry runs print the apply commands without
running them.

NixOS and nix-darwin expose the same `programs.tweezle` options through
`inputs.tweezle.nixosModules.default` and
`inputs.tweezle.darwinModules.default`, writing configuration under
`/etc/tweezle/`. NixOS applies the configurations through user activation:
running user sessions receive updates on a switch, and other users receive them
when they next log in. nix-darwin applies them during the switch as
`system.primaryUser`; set that option to your username. Both run Tweezle as the
target user so files in their home directories retain the correct ownership.

Set `programs.tweezle.activate = false;` to keep automatic application off and
run `tweezle apply` yourself. Setting `programs.tweezle.package = null;` also
disables activation by default and manages configuration files without
installing Tweezle.

### Named configurations (optional)

To keep another setup alongside `settings`, add a named configuration to your
Home Manager modules. In this example, `work` is the file name and `firefox` is
the browser family:

```nix
{ pkgs, ... }:
{
  home.packages = [ pkgs.firefox ];
  programs.tweezle.configurations.work.firefox = {
    variant = "firefox";
    paths.linux.profile_dir = "\${config_home}/mozilla/firefox/REPLACE.default-release";
    preferences."browser.startup.page" = 3;
  };
}
```

This adds `tweezle/work.toml`; your default `tweezle.toml` still comes from
`settings`. Activation applies both the default and every named configuration,
so close all affected browsers before switching. When automatic activation is
disabled, apply this file with
`tweezle apply "${XDG_CONFIG_HOME:-$HOME/.config}/tweezle/work.toml"`.
