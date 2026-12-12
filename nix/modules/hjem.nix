{
  config,
  lib,
  options,
  pkgs,
  ...
}:

let
  cfg = config.programs.tweezle;
  hasConfigs = cfg.configFiles != { };
  # Only Hjem's NixOS module provides systemd user services
  hasSystemd = options ? systemd.services;
  canActivate = hasSystemd && config.systemd.enable;
  apply = pkgs.writeShellScriptBin "tweezle-apply" (
    import ./apply.nix {
      inherit lib pkgs cfg;
      home = config.directory;
      path = "$HOME/.nix-profile/bin:/etc/profiles/per-user/$USER/bin:/run/current-system/sw/bin:/usr/bin:/bin";
      xdg = {
        configHome = config.xdg.config.directory;
        dataHome = config.xdg.data.directory;
        cacheHome = config.xdg.cache.directory;
        stateHome = config.xdg.state.directory;
      };
    }
  );
in
{
  _class = "hjem";

  imports = [ ./options.nix ];

  config = lib.modules.mkIf cfg.enable (
    {
      programs.tweezle.activate = lib.modules.mkDefault (cfg.package != null && canActivate);

      assertions = [
        {
          assertion = cfg.activate -> canActivate;
          message = "Automatic Tweezle activation requires Hjem systemd support. Otherwise use tweezle-apply.";
        }
      ];

      packages = lib.lists.optionals (cfg.package != null) (
        [ cfg.package ] ++ lib.lists.optional hasConfigs apply
      );

      xdg.config.files = lib.attrsets.mapAttrs (_: source: { inherit source; }) cfg.fileSources;
    }
    // lib.attrsets.optionalAttrs hasSystemd {
      systemd.services.tweezle = lib.modules.mkIf (cfg.activate && hasConfigs) {
        description = "Apply Tweezle browser configurations";
        wantedBy = [ "default.target" ];
        restartTriggers = [ apply ] ++ builtins.attrValues cfg.configFiles;
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = "${apply}/bin/tweezle-apply";
        };
      };
    }
  );
}
