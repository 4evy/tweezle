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
  _class = "nixos";

  meta.maintainers = [ lib.maintainers._4evy ];

  imports = [ ./system.nix ] ++ (import ../providers { inherit lib; }).nixosModules;

  config = lib.modules.mkIf (cfg.enable && cfg.activate && cfg.configFiles != { }) {
    system.userActivationScripts.tweezle.text = import ./apply.nix {
      inherit lib pkgs cfg;
      path = "${config.system.path}/bin:$HOME/.nix-profile/bin:/etc/profiles/per-user/$USER/bin";
    };
  };
}
