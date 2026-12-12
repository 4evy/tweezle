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

Add `inputs.tweezle.url = "github:4evy/tweezle";` to your flake.
Import the module for your setup.

- Home Manager — `inputs.tweezle.homeModules.default`
- NixOS — `inputs.tweezle.nixosModules.default`
- nix-darwin — `inputs.tweezle.darwinModules.default`
- [Hjem](#hjem) — `inputs.tweezle.hjemModules.default`

For the same Firefox setup on Linux, replace the profile path and quit Firefox
before switching.

```nix
programs.tweezle = {
  enable = true;
  settings.firefox = {
    paths.linux.profile_dir = "/path/to/profile";
    preferences."browser.startup.page" = 3;
  };
};
```

### Hjem

Add `inputs.tweezle.hjemModules.default` to `hjem.extraModules`. Put the
same `programs.tweezle` block inside your `hjem.users.<name>` configuration.
If Hjem doesn't manage systemd user services, run `tweezle-apply` after
switching.
