{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.programs.tweezle;
in
{
  _class = "darwin";

  imports = [ ./system.nix ];

  config = lib.modules.mkIf (cfg.enable && cfg.activate && cfg.configFiles != { }) {
    system.requiresPrimaryUser = [ "programs.tweezle.activate" ];

    system.activationScripts.postActivation.text =
      lib.modules.mkIf (config.system.primaryUser != null)
        (
          lib.modules.mkAfter (
            import ./apply.nix {
              inherit lib pkgs cfg;
              prefix = [
                "/usr/bin/sudo"
                "-H"
                "--user=${config.system.primaryUser}"
                "--"
                "/usr/bin/env"
                "-i"
                "HOME=${config.system.primaryUserHome}"
                "USER=${config.system.primaryUser}"
                "LOGNAME=${config.system.primaryUser}"
                "PATH=${config.system.path}/bin:/usr/bin:/bin:/usr/sbin:/sbin"
              ];
            }
          )
        );
  };
}
