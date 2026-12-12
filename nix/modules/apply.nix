{
  lib,
  pkgs,
  cfg,
  prefix ? [ ],
  xdg ? null,
  home ? null,
  path ? null,
}:

let
  configDir = if xdg == null then "/etc" else xdg.configHome;
  platform = if pkgs.stdenv.hostPlatform.isDarwin then "macos" else "linux";
  command =
    name:
    lib.strings.escapeShellArgs (
      prefix
      ++ [
        (lib.meta.getExe cfg.package)
        "apply"
        "${configDir}/tweezle/${name}.toml"
        "--platform"
        platform
      ]
    );
in
''
  (
    ${lib.strings.optionalString (home != null) ''
      export HOME=${lib.strings.escapeShellArg home}
      export XDG_CONFIG_HOME=${lib.strings.escapeShellArg xdg.configHome}
      export XDG_DATA_HOME=${lib.strings.escapeShellArg xdg.dataHome}
      export XDG_CACHE_HOME=${lib.strings.escapeShellArg xdg.cacheHome}
      export XDG_STATE_HOME=${lib.strings.escapeShellArg xdg.stateHome}
    ''}
    ${lib.strings.optionalString (path != null) ''
      export PATH="${path}:$PATH"
      cd "$HOME" || exit $?
    ''}
    # A locked profile must not block other launcher upgrades
    status=0
    ${lib.strings.concatMapAttrsStringSep "\n" (
      name: _: "${command name} || status=$?"
    ) cfg.configFiles}
    exit "$status"
  )
''
