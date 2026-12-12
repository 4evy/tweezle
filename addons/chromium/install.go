package chromium

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	foundation "github.com/4evy/tweezle/addons/foundation/chrome"
	"github.com/4evy/tweezle/addons/foundation/chrome/extensions"
	extensionstorage "github.com/4evy/tweezle/addons/foundation/chrome/storage"
	"github.com/4evy/tweezle/internal/chromiumflags"
	fileutil "github.com/4evy/tweezle/internal/file"
	launcherpkg "github.com/4evy/tweezle/launcher"
	"github.com/google/renameio/v2"
)

const (
	envGitHubToken             = "GITHUB_TOKEN"
	browserUserAgentFlagPrefix = "--user-agent="
)

type ConfigureOptions struct {
	Config             Config
	Mode               Mode
	Root               string
	AppDir             string
	BinDir             string
	ProfileDir         string
	Flags              []string
	Settings           []string
	Input              ApplyInput
	ApplySettings      bool
	LauncherExecutable string
}

type InstallOptions struct {
	Mode               Mode
	Root               string
	AppDir             string
	BinDir             string
	ProfileDir         string
	Flags              []string
	Settings           []string
	SettingsSource     []SettingsSource
	Input              ApplyInput
	ApplySettings      bool
	LauncherExecutable string

	extraLauncherFlags []string
	profileSelectors   [2]string
	preparedSites      []foundation.PreparedSite
	launcherCommand    []string
	extensionIDAliases map[string]string
}

func Configure(ctx context.Context, options ConfigureOptions) error {
	return Runtime(options.Config).Run(ctx, InstallOptions{
		Mode:               options.Mode,
		Root:               options.Root,
		AppDir:             options.AppDir,
		BinDir:             options.BinDir,
		ProfileDir:         options.ProfileDir,
		Flags:              slices.Clone(options.Flags),
		Settings:           options.Settings,
		Input:              options.Input,
		ApplySettings:      options.ApplySettings,
		LauncherExecutable: options.LauncherExecutable,
	})
}

func (browser Browser) Install(
	ctx context.Context,
	options InstallOptions,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	profile := expandPathTemplate(options.ProfileDir)
	if profile == "" {
		profile = browser.Config.DefaultProfileDir(options.Mode)
	}
	var err error
	options.ProfileDir, options.profileSelectors, err = chromiumflags.Profile(profile)
	if err != nil {
		return err
	}
	if options.ApplySettings && options.ProfileDir == "" &&
		(len(browser.ExtensionSettings)+len(browser.ExtensionRuntime)+len(options.Settings)+len(options.SettingsSource)+len(browser.Config.Sites) > 0) {
		return errors.New("extension settings and site data require a profile directory or --no-profile")
	}
	if options.ApplySettings && options.ProfileDir != "" {
		if err := browser.ensureProfileNotRunning(options.ProfileDir); err != nil {
			return err
		}
		settings := ApplyOptions{
			ProfileDir:     options.ProfileDir,
			Settings:       slices.Concat(browser.ExtensionSettings, options.Settings),
			SettingsSource: options.SettingsSource,
			Input:          options.Input,
		}
		if err := extensionstorage.ValidateApply(ctx, settings.storageOptions()); err != nil {
			return err
		}
		options.preparedSites, err = foundation.PrepareSites(browser.Config.Sites)
		if err != nil {
			return err
		}
	}
	fixed := slices.Concat(browser.Config.Flags, options.Flags)
	if options.Mode == ModeLinux {
		before, after := chromiumflags.Split(fixed)
		fixed = slices.Concat(before, browser.Config.Linux.WrapperFlags, after)
	}
	if err := launcherpkg.CheckChromiumFlags(fixed, browser.Config.FlagsFile, options.ProfileDir); err != nil {
		return err
	}
	if hasLoadExtensionFlag(fixed) && len(browser.Extensions.LoadedIDs(browser.extensionInstallExclusions())) != 0 {
		return errors.New("manual --load-extension conflicts with configured unpacked extensions")
	}
	if browser.supportsLoadExtension != nil && !*browser.supportsLoadExtension &&
		hasLoadExtensionFlag(fixed) {
		return errors.New("this browser does not support --load-extension; use store or CRX installation, or load unpacked extensions manually in the browser")
	}
	switch options.Mode {
	case ModeMacOS:
		return browser.installMacOS(ctx, &options)
	case ModeLinux:
		return browser.installLinux(ctx, &options)
	default:
		return fmt.Errorf("unsupported installer mode %q", options.Mode)
	}
}

func (browser Browser) prepareInstall(
	options *InstallOptions,
	appDir string,
) error {
	if options.Root == "" {
		return errors.New("installation root is required")
	}
	if options.BinDir == "" {
		return errors.New("binary directory is required")
	}
	for _, dir := range []string{options.Root, options.BinDir} {
		if err := os.MkdirAll(dir, fileutil.DefaultDirPerm); err != nil {
			return err
		}
	}
	stat, err := os.Stat(appDir)
	if err != nil {
		return fmt.Errorf(
			"find %s app directory %s: %w",
			browser.Config.Name,
			appDir,
			err,
		)
	}
	if !stat.IsDir() {
		return fmt.Errorf(
			"%s app path is not a directory: %s",
			browser.Config.Name,
			appDir,
		)
	}
	return nil
}

func (browser Browser) configureApp(
	ctx context.Context,
	options *InstallOptions,
	launcher string,
) error {
	if err := browser.installExtensions(ctx, options, launcher); err != nil {
		return err
	}
	configuredFlags := slices.Clone(browser.Config.Flags)
	if browser.Config.UserAgent != "" {
		configuredFlags = append(
			configuredFlags,
			browserUserAgentFlagPrefix+browser.Config.UserAgent,
		)
	}
	configuredFlags = append(configuredFlags, options.Flags...)
	configuredFlags, arguments := chromiumflags.Split(configuredFlags)
	if options.ProfileDir != "" {
		configuredFlags = slices.Insert(configuredFlags, 0, options.profileSelectors[:]...)
	}
	configuredFlags = slices.Concat(configuredFlags, options.extraLauncherFlags, arguments)
	browser.addLaunchContributions(configuredFlags)
	command := options.launcherCommand
	if len(command) == 0 {
		command = []string{launcher}
	}
	if err := launcherpkg.WriteChromiumCommand(
		filepath.Join(options.BinDir, browser.Config.ExecutableName),
		options.LauncherExecutable,
		command,
		browser.Config.FlagsFile,
		configuredFlags,
		options.ProfileDir,
	); err != nil {
		return err
	}
	if browser.Config.AliasName == "" {
		return nil
	}
	return renameio.Symlink(
		browser.Config.ExecutableName,
		filepath.Join(options.BinDir, browser.Config.AliasName),
	)
}

func (browser Browser) installExtensions(
	ctx context.Context,
	options *InstallOptions,
	launcher string,
) error {
	if err := browser.checkUBlockCapability(ctx, launcher); err != nil {
		return err
	}
	if browser.UBlock.Lite != nil && browser.UBlock.Lite.ShouldInstall() && len(browser.Config.ExternalExtensionDirs(options.Mode)) == 0 {
		return errors.New("ublock.lite installation requires browser.paths.<platform>.external_extension_dirs; alternatively install the rendered managed policy")
	}
	excludedIDs := browser.extensionInstallExclusions()
	if len(browser.Config.ExternalExtensionDirs(options.Mode)) == 0 && browser.Extensions.RequiresExternalDirectory(excludedIDs) {
		return errors.New("store, CRX and update URL installation requires browser.paths.<platform>.external_extension_dirs")
	}
	httpClient, err := browser.extensionHTTPClient(ctx, launcher, excludedIDs)
	if err != nil {
		return err
	}
	chromeVersion, err := ResolveChromeVersion(
		ctx,
		httpClient.ChromeVersion,
		browser.Extensions.ChromeStore,
		excludedIDs,
		httpClient.ResolveLatestChromeVersion,
	)
	if err != nil {
		return err
	}
	httpClient.ChromeVersion = chromeVersion
	gitClient := extensions.GitClient{}
	result, err := extensions.Install(ctx, extensions.Options{
		Root: options.Root,
		ExternalDirs: browser.Config.ExternalExtensionDirs(
			options.Mode,
		),
		Catalog:              browser.Extensions,
		ChromeVersion:        chromeVersion,
		Download:             httpClient.Download,
		ResolveLatestRelease: httpClient.ResolveLatestGitHubRelease,
		CheckoutGit:          gitClient.Checkout,
		ExcludedIDs:          excludedIDs,
		BeforePublish: func() error {
			if options.ApplySettings {
				return browser.ensureProfileNotRunning(options.ProfileDir)
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	loadFlags, err := LoadExtensionFlags(result.LoadExtensionPaths)
	if err != nil {
		return err
	}
	options.extraLauncherFlags = append(
		options.extraLauncherFlags,
		loadFlags...)
	options.extensionIDAliases = result.ExtensionIDAliases
	return nil
}

func ResolveChromeVersion(
	ctx context.Context,
	configured string,
	chromeStore []extensions.ChromeStoreExtension,
	excludedIDs map[string]bool,
	resolveLatest func(context.Context) (string, error),
) (string, error) {
	if configured != "" {
		return configured, nil
	}
	for _, extension := range chromeStore {
		if excludedIDs[extension.ID] {
			continue
		}
		version, err := resolveLatest(ctx)
		if err != nil {
			return "", err
		}
		return version, nil
	}
	return "", nil
}

func (browser Browser) applyInstallSettings(
	ctx context.Context,
	options *InstallOptions,
	launcher string,
) error {
	if !options.ApplySettings {
		return nil
	}
	if options.ProfileDir == "" {
		return nil
	}
	return browser.applyPreparedProfileSettings(ctx, ApplyOptions{
		BrowserExecutable:  launcher,
		ExtensionRoot:      options.Root,
		ProfileDir:         options.ProfileDir,
		Settings:           options.Settings,
		SettingsSource:     options.SettingsSource,
		ExtensionIDAliases: options.extensionIDAliases,
		Input:              options.Input,
	}, options.preparedSites)
}

func (browser Browser) installMacOS(
	ctx context.Context,
	options *InstallOptions,
) error {
	appDir := options.AppDir
	if appDir == "" {
		appDir = expandPathTemplate(browser.Config.MacOS.AppDir)
	}
	if appDir == "" {
		return fmt.Errorf(
			"%s is missing an application directory for %s",
			browser.Config.Name,
			ModeMacOS,
		)
	}
	if err := browser.prepareInstall(options, appDir); err != nil {
		return err
	}
	launcher := filepath.Join(appDir, filepath.FromSlash(browser.Config.MacOS.LauncherPath))
	if err := browser.configureApp(ctx, options, launcher); err != nil {
		return err
	}
	return browser.applyInstallSettings(ctx, options, launcher)
}
