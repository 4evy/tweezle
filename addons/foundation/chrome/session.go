package chromium

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

// temporaryBrowser owns the allocator and the whole launcher process group
type temporaryBrowser struct {
	command       *exec.Cmd
	stopBrowser   context.CancelFunc
	stopAllocator context.CancelFunc
}

func (browser *temporaryBrowser) start(ctx context.Context, prefix []string, root string, usesCookies bool, extra ...chromedp.ExecAllocatorOption) context.Context {
	options := []chromedp.ExecAllocatorOption{
		chromedp.ExecPath(prefix[0]),
		chromedp.UserDataDir(root),
		chromedp.Flag("no-first-run", true),
		chromedp.Flag("no-default-browser-check", true),
		chromedp.Flag("disable-background-networking", true),
		chromedp.Flag("disable-component-update", true),
		// Do not let the allocator implicitly disable sandboxing when run as root
		chromedp.Flag("no-sandbox", false),
		chromedp.ModifyCmdFunc(func(cmd *exec.Cmd) {
			if len(prefix) > 1 {
				cmd.Args = slices.Concat(prefix, cmd.Args[1:])
			}
			browser.command = cmd
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
			cmd.WaitDelay = 2 * time.Second
		}),
	}
	// Only cookie maintenance needs access to the browser's encryption state
	if goruntime.GOOS == "darwin" && !usesCookies {
		options = append(options, chromedp.Flag("use-mock-keychain", true))
	}
	if len(prefix) > 1 {
		// Flatpak does not forward chromedp's inherited pipe descriptors
		options = append(options, remote.WebSocket,
			chromedp.Flag("remote-debugging-address", "127.0.0.1"))
	}
	allocator, stopAllocator := chromedp.NewExecAllocator(ctx, append(options, extra...)...)
	browserCtx, stopBrowser := chromedp.NewContext(allocator)
	browser.stopAllocator, browser.stopBrowser = stopAllocator, stopBrowser
	return browserCtx
}

func (browser *temporaryBrowser) stop() {
	browser.stopBrowser()
	browser.stopAllocator()
	command := browser.command
	// A launcher can exit while children still own staged databases
	if command != nil && command.Process != nil {
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
}

// Only a clean exit flushes native databases before the stage is committed
func (browser *temporaryBrowser) close(ctx, browserCtx context.Context) error {
	if err := chromedp.Cancel(browserCtx); err != nil {
		return fmt.Errorf("close temporary browser: %w", err)
	}
	browser.stopAllocator()
	if err := ctx.Err(); err != nil {
		return err
	}
	if command := browser.command; command == nil || command.ProcessState == nil || !command.ProcessState.Success() {
		return errors.New("temporary browser did not exit cleanly")
	}
	return nil
}

func evaluateExtensionCommand(ctx context.Context, prefix []string, directory, profile, pageURL, id, script string, input map[string]any) error {
	if len(prefix) == 0 {
		return errors.New("browser command is required")
	}
	directoryProfile := filepath.Join(profile, extensionStageProfile)
	indexedDB, err := extensionIndexedDBBackend(directoryProfile, id)
	if err != nil {
		return err
	}
	allocatorOptions := profileOptions(extensionStageProfile, indexedDB, 0)
	if directory != "" {
		allocatorOptions = append(allocatorOptions, chromedp.Flag("load-extension", directory), chromedp.Flag("disable-extensions-except", directory))
	}
	var browser temporaryBrowser
	browserCtx := browser.start(ctx, prefix, profile, false, allocatorOptions...)
	defer browser.stop()

	if err := chromedp.Do(browserCtx,
		chromedp.Navigate(pageURL),
		chromedp.PollFunction[chromedp.Void](
			`(url, id) => location.href === new URL(url).href && globalThis.chrome?.runtime?.id === id`,
			chromedp.WithPollingArgs(pageURL, id),
			chromedp.WithPollingTimeout(0),
		),
	); err != nil {
		return fmt.Errorf("open extension page: %w", err)
	}
	if err := runScript(browserCtx, script, input); err != nil {
		return fmt.Errorf("extension script failed: %w", err)
	}
	if err := browser.close(ctx, browserCtx); err != nil {
		return err
	}
	after, err := extensionIndexedDBBackend(directoryProfile, id)
	if err != nil {
		return err
	}
	if indexedDB != 0 && after != indexedDB {
		return errors.New("temporary browser removed or changed the extension IndexedDB backend")
	}
	return nil
}

func runScript(ctx context.Context, script string, input map[string]any) error {
	global, err := chromedp.Run(ctx, chromedp.Evaluate[*runtime.RemoteObject]("globalThis"))
	if err != nil {
		return fmt.Errorf("find page context: %w", err)
	}
	return chromedp.Do(ctx, chromedp.CallFunctionOn[chromedp.Void](
		"async function(input) {\n"+script+"\n}",
		func(params *runtime.CallFunctionOnParams) {
			params.ObjectID = global.ObjectID
			params.AwaitPromise = new(true)
		}, input,
	))
}

func profileOptions(directory string, indexed indexedDBBackend, local localStorageBackend) []chromedp.ExecAllocatorOption {
	options := []chromedp.ExecAllocatorOption{
		chromedp.Flag("headless", "new"),
		chromedp.Flag("profile-directory", directory),
		chromedp.Flag("disable-sync", true),
	}
	return append(options, storageFeatures(indexed, local)...)
}

// Chromium removes the other backend when it opens an IndexedDB bucket
// https://chromium.googlesource.com/chromium/src/+/main/content/browser/indexed_db/instance/bucket_context.cc
// Combine feature names because repeated switches replace earlier values
func storageFeatures(indexed indexedDBBackend, local localStorageBackend) []chromedp.ExecAllocatorOption {
	var enabled, disabled []string
	switch indexed {
	case indexedDBSQLite:
		enabled = append(enabled, "IdbSqliteBackingStore")
	case indexedDBLevelDB:
		disabled = append(disabled, "IdbSqliteBackingStore", "IdbSqliteOnDiskRollout")
	}
	switch local {
	case localStorageSQLite:
		enabled = append(enabled, "DomStorageSqlite")
	case localStorageLevelDB:
		disabled = append(disabled, "DomStorageSqlite", "DomStorageSqliteMigration", "DomStorageSqliteNewDatabases")
	}
	var options []chromedp.ExecAllocatorOption
	if len(enabled) > 0 {
		options = append(options, chromedp.Flag("enable-features", strings.Join(enabled, ",")))
	}
	if len(disabled) > 0 {
		options = append(options, chromedp.Flag("disable-features", strings.Join(disabled, ",")))
	}
	return options
}
