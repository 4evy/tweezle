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
  _class = "homeManager";

  meta.maintainers = [ lib.maintainers._4evy ];

  imports = [ ./options.nix ] ++ (import ../providers { inherit lib; }).homeManagerModules;

  config = lib.modules.mkIf cfg.enable {
    home.packages = lib.lists.optional (cfg.package != null) cfg.package;

    xdg.configFile = lib.attrsets.mapAttrs (_: source: { inherit source; }) cfg.fileSources;

    home.activation.tweezle = lib.modules.mkIf (cfg.activate && cfg.configFiles != { }) (
      lib.hm.dag.entryAfter [ "linkGeneration" ] (
        import ./apply.nix {
          inherit lib pkgs cfg;
          inherit (config) xdg;
          home = config.home.homeDirectory;
          path = "${config.home.path}/bin:/run/current-system/sw/bin:/usr/bin:/bin";
          prefix = [ "run" ];
        }
      )
    );
  };
}
