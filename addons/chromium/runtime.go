package chromium

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	foundation "github.com/4evy/tweezle/addons/foundation/chrome"
	"github.com/4evy/tweezle/addons/foundation/chrome/extensions"
	extensionstorage "github.com/4evy/tweezle/addons/foundation/chrome/storage"
	jsonutil "github.com/4evy/tweezle/internal/json"
	xdgdirs "github.com/4evy/tweezle/internal/xdg"
)

// ExtensionRuntimeConfig runs an async JavaScript function body in an extension
// page. input.files contains decoded JSON files, input.values contains runtime
// extension_values, and input.id is the installed extension ID
type ExtensionRuntimeConfig struct {
	scriptBody       string
	builtin          bool
	native           bool
	nativeIDExplicit bool
	ID               string            `toml:"id"`
	Page             string            `toml:"page"`
	Script           string            `toml:"script"`
	Files            map[string]string `toml:"files"`
	ExtensionDir     string            `toml:"extension_dir"`
	TimeoutSeconds   int               `toml:"timeout_seconds"`
}

func (config *ExtensionRuntimeConfig) resolvePaths(baseDir string) {
	config.Script = resolveConfigPath(baseDir, config.Script)
	config.ExtensionDir = resolveConfigPath(baseDir, config.ExtensionDir)
	for key, file := range config.Files {
		config.Files[key] = resolveConfigPath(baseDir, file)
	}
}

func validateExtensionRuntime(configs []ExtensionRuntimeConfig) error {
	var errs []error
	for i, config := range configs {
		if err := config.validate(); err != nil {
			errs = append(errs, fmt.Errorf("extension_settings.runtime[%d]: %w", i, err))
		}
	}
	return errors.Join(errs...)
}

func (config ExtensionRuntimeConfig) validate() error {
	if !extensions.ValidExtensionID(config.ID) {
		return errors.New("id must be a Chromium extension ID")
	}
	page, err := url.Parse(config.Page)
	if err != nil || config.Page == "" || page.IsAbs() || page.Host != "" ||
		page.Path == "" || strings.HasPrefix(page.Path, "/") ||
		path.Clean(page.Path) != page.Path || strings.HasPrefix(page.Path, "../") ||
		page.Path == ".." || strings.ContainsAny(page.Path, "\\\x00") {
		return errors.New("page must be a relative extension page URL without parent traversal")
	}
	if config.TimeoutSeconds < 0 {
		return errors.New("timeout_seconds must not be negative")
	}
	if int64(config.TimeoutSeconds) > math.MaxInt64/int64(time.Second) {
		return errors.New("timeout_seconds exceeds the maximum supported duration")
	}
	if _, _, err := config.load(); err != nil {
		return err
	}
	return nil
}

func (config ExtensionRuntimeConfig) load() (string, map[string]any, error) {
	if config.scriptBody != "" {
		return config.scriptBody, nil, nil
	}
	script, err := os.ReadFile(config.Script)
	if err != nil {
		return "", nil, fmt.Errorf("read script %s: %w", config.Script, err)
	}
	if strings.TrimSpace(string(script)) == "" {
		return "", nil, errors.New("script must not be empty")
	}
	files := make(map[string]any, len(config.Files))
	for name, file := range config.Files {
		if name == "" || strings.TrimSpace(file) == "" {
			return "", nil, errors.New("files must have nonempty names and paths")
		}
		data, err := os.Open(file)
		if err != nil {
			return "", nil, fmt.Errorf("read input %s: %w", file, err)
		}
		value, err := jsonutil.Default.Decode[any](data)
		err = errors.Join(err, data.Close())
		if err != nil {
			return "", nil, fmt.Errorf("decode input %s: %w", file, err)
		}
		files[name] = value
	}
	return string(script), files, nil
}

// Resolve the same installation for site scripts, extension pages and probes
func (browser Browser) prepareApply(options ApplyOptions) (ApplyOptions, error) {
	if options.ProfileDir == "" {
		return ApplyOptions{}, errors.New(profileDirectoryRequiredMessage)
	}
	if err := browser.ensureProfileNotRunning(options.ProfileDir); err != nil {
		return ApplyOptions{}, err
	}
	if options.ExtensionRoot == "" {
		options.ExtensionRoot = filepath.Join(xdgdirs.Current().DataHome, "tweezle", browser.Config.ExecutableName)
	}
	if options.BrowserExecutable == "" {
		if runtime.GOOS == "darwin" {
			mac := browser.Config.MacOS
			options.BrowserExecutable = filepath.Join(expandPathTemplate(mac.AppDir), mac.LauncherPath)
		} else {
			linux := browser.Config.Linux
			options.BrowserExecutable = filepath.Join(linux.appDir("", options.ExtensionRoot), linux.LauncherName)
		}
	}
	return options, nil
}

func (options ApplyOptions) unpackedDir(id string) string {
	return filepath.Join(options.ExtensionRoot, "extensions", "unpacked", id)
}

// Profile-only operations have no install result. Resolve the same manifest
// or path identity used when the launcher was generated
func (browser Browser) resolveInstalledAliases(ctx context.Context, options ApplyOptions) error {
	var targets map[string]bool
	for _, id := range browser.Extensions.LoadedIDs(browser.extensionInstallExclusions()) {
		if options.ExtensionIDAliases[id] != "" {
			continue
		}
		if targets == nil {
			var err error
			targets, err = extensionstorage.Targets(ctx, options.storageOptions())
			if err != nil {
				return err
			}
			for _, config := range browser.ExtensionRuntime {
				targets[config.ID] = true
			}
		}
		if !targets[id] {
			continue
		}
		directory := options.unpackedDir(id)
		installed, err := extensions.UnpackedManifestID(directory)
		if err != nil {
			return fmt.Errorf("resolve unpacked extension %s for settings: %w", id, err)
		}
		options.ExtensionIDAliases[id] = installed
	}
	return nil
}

func (browser Browser) prepareExtensionRuntime(ctx context.Context, options ApplyOptions) ([]extensionstorage.Runtime, error) {
	var runtimes []extensionstorage.Runtime
	for _, config := range browser.ExtensionRuntime {
		if browser.supportsLoadExtension != nil && !*browser.supportsLoadExtension && !config.builtin {
			return nil, errors.New(unsupportedExtensionRuntimeMessage)
		}
		id := cmp.Or(options.ExtensionIDAliases[config.ID], config.ID)
		directory := config.ExtensionDir
		if directory == "" {
			directory = options.unpackedDir(config.ID)
		}
		if config.native && !config.builtin {
			installedID, err := extensions.UnpackedManifestID(directory)
			if err != nil {
				return nil, fmt.Errorf("find uBlock Origin extension tree: %w; use install = true or set extension_dir for an existing installation", err)
			}
			if id == config.ID && !config.nativeIDExplicit {
				id = installedID
			} else if id != installedID {
				return nil, fmt.Errorf("uBlock Origin extension tree has ID %s, but configured target is %s", installedID, id)
			}
		}
		runtimes = append(runtimes, extensionstorage.Runtime{ID: id, Run: func(profile string) error {
			timeout := 180 * time.Second
			if config.TimeoutSeconds > 0 {
				timeout = time.Duration(config.TimeoutSeconds) * time.Second
			}
			operationCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			if err := browser.runExtensionRuntime(operationCtx, options.BrowserExecutable, directory, id, profile, config, options.Input); err != nil {
				return fmt.Errorf("configure extension %s with %s: %w", id, config.Script, err)
			}
			return nil
		}})
	}
	return runtimes, nil
}

func (browser Browser) runExtensionRuntime(ctx context.Context, executable, directory, id, profile string, config ExtensionRuntimeConfig, input ApplyInput) error {
	if err := browser.ensureProfileNotRunning(profile); err != nil {
		return err
	}
	script, files, err := config.load()
	if err != nil {
		return err
	}
	if config.builtin {
		directory = ""
	}
	if !config.builtin {
		directory, err = filepath.Abs(directory)
		if err != nil {
			return err
		}
		directory, err = filepath.EvalSymlinks(directory)
		if err != nil {
			return fmt.Errorf("find unpacked extension directory: %w", err)
		}
		if strings.ContainsRune(directory, ',') {
			return errors.New("extension directory must not contain a comma")
		}
		installedID, err := extensions.UnpackedManifestID(directory)
		if err != nil {
			return err
		}
		if installedID != id {
			return fmt.Errorf("unpacked extension ID is %s, want %s", installedID, id)
		}
	}
	pageURL := "chrome-extension://" + id + "/" + config.Page
	page, err := url.Parse(config.Page)
	if err != nil {
		return err
	}
	if !config.builtin {
		info, err := os.Stat(filepath.Join(directory, filepath.FromSlash(page.Path)))
		if err != nil {
			return fmt.Errorf("find extension page: %w", err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("extension page is not a regular file: %s", page.Path)
		}
	}
	stage, err := foundation.StageExtensionStorage(profile, id)
	if err != nil {
		return err
	}
	defer stage.Remove()
	root := stage.Root()
	command, err := browser.maintenanceCommand(ctx, executable, []string{directory}, []string{root}, root)
	if err != nil {
		return err
	}
	if err := foundation.EvaluateExtensionCommand(ctx, command, directory, root, pageURL, id, script, map[string]any{
		"files":  files,
		"values": input.ExtensionValues,
		"id":     id,
	}); err != nil {
		return err
	}
	return stage.Commit(profile, func(profile string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return browser.ensureProfileNotRunning(profile)
	})
}
