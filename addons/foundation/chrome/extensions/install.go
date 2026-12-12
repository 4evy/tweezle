package extensions

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	fileutil "github.com/4evy/tweezle/internal/file"
	"github.com/opencontainers/go-digest"
)

// Chromium 159.0.8154.58 and Helium 0.23.1 share the same Chromium base
// https://chromium.googlesource.com/chromium/src/+/dddaafb376caed960222ec039fe068737c3bb2db/
// https://redirect.github.com/imputnet/helium/tree/42bc6558925c5c9a07b01437bbdd6c7e577680b2
const (
	crxExtensionDir        = "extensions/crx"
	zipExtensionArchiveDir = "extensions/zip"
	unpackedExtensionDir   = "extensions/unpacked"
	externalStateFile      = "extensions/external-definitions.json"
	externalStateVersion   = 1
	crxFileExtension       = ".crx"
	zipFileExtension       = ".zip"
	manifestFilename       = "manifest.json"
	manifestKeyMaxBytes    = 100 * 1024
	manifestKeyPEMBegin    = "-----BEGIN"
	manifestKeyPEMEnd      = "-----END"
	manifestKeyHeaderEnd   = "KEY-----"

	// Chromium's external-pref provider accepts exactly one of these shapes:
	// {external_crx, external_version} for a local CRX, or
	// {external_update_url} for a browser-managed download. The filename stem
	// supplies the extension ID; it is intentionally not repeated in the JSON.
	// Source: https://chromium.googlesource.com/chromium/src/+/dddaafb376caed960222ec039fe068737c3bb2db/chrome/browser/extensions/external_provider_impl.cc#338
	externalCRXPathKey   = "external_crx"
	externalVersionKey   = "external_version"
	externalUpdateURLKey = "external_update_url"

	externalManifestFileExtension = ".json"
	chromeStoreResponseKey        = "response"
	chromeStoreProductVersionKey  = "prodversion"
	chromeStoreAcceptFormatKey    = "acceptformat"
	chromeStoreOSKey              = "os"
	chromeStoreArchitectureKey    = "arch"
	chromeStoreProductKey         = "prod"
	chromeStoreExtensionKey       = "x"
	chromeStoreResponseRedirect   = "redirect"
	// This installer needs a complete CRX archive, so it requests CRX3 only. The
	// Chromium updater also advertises "puff", but this installer has no delta
	// patch pipeline. The artifact preflight accepts only full CRX3 files.
	// Chromium updater query: https://chromium.googlesource.com/chromium/src/+/dddaafb376caed960222ec039fe068737c3bb2db/components/update_client/update_query_params.cc#89
	// Chromium verifier formats: https://chromium.googlesource.com/chromium/src/+/dddaafb376caed960222ec039fe068737c3bb2db/components/crx_file/crx_verifier.h#19
	chromeStoreCRXFormats    = "crx3"
	chromeStoreProduct       = "chromiumcrx"
	chromeStoreInstallSuffix = "&uc"
)

type installedCRXExtension struct {
	DownloadedExtension
	Path string
}

type externalExtensionDefinition struct {
	ID       string
	Manifest externalExtensionManifest
}

// externalExtensionManifest remains string-only because every value Chromium
// accepts in the two external-pref shapes above is a string. Keeping this type
// narrow also makes ownership-state comparison exact and fail-closed.
type externalExtensionManifest map[string]string
type externalExtensionDirectoryState map[string]externalExtensionManifest

// externalExtensionState is browser's private ownership ledger, not a file
// Chromium reads. It records the exact definitions written during the previous
// run so stale files can be removed only when the user has not edited them.
type externalExtensionState struct {
	Version     int                                        `json:"version"`
	Directories map[string]externalExtensionDirectoryState `json:"directories"`
}

type unpackedExtensionPaths struct {
	archive     string
	unpackedDir string
	target      string
	tempPrefix  string
}

type installedUnpackedExtension struct {
	ID   string
	Path string
}

type stagedUnpackedExtension struct {
	root string
	path string
	id   string
}

func Install(ctx context.Context, options Options) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := ValidateCatalog(options.Catalog); err != nil {
		return Result{}, err
	}
	if options.Root == "" {
		return Result{}, errors.New("extension installation root is required")
	}
	if options.Download == nil && options.Catalog.RequiresDownload(options.ExcludedIDs) {
		return Result{}, errors.New("extension download function is required")
	}
	if err := normalizeInstallPaths(&options); err != nil {
		return Result{}, err
	}
	if strings.ContainsRune(options.Root, ',') && len(options.Catalog.LoadedIDs(options.ExcludedIDs)) != 0 {
		return Result{}, fmt.Errorf("unpacked extension path contains a comma: %s", options.Root)
	}
	crxDir := filepath.Join(options.Root, crxExtensionDir)
	if err := os.MkdirAll(crxDir, fileutil.DefaultDirPerm); err != nil {
		return Result{}, err
	}
	reservation, err := fileutil.LockDirectory(filepath.Dir(crxDir))
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = reservation.Close() }()
	verifyFile := options.Verify
	if verifyFile == nil {
		verifyFile = VerifyFileSHA256
	}
	var batch installBatch
	defer batch.cleanup()
	installed, err := batch.installChromeStoreExtensions(ctx, options, crxDir)
	if err != nil {
		return Result{}, err
	}
	downloaded, err := batch.installDownloadedExtensions(ctx, options, crxDir, verifyFile)
	if err != nil {
		return Result{}, err
	}
	installed = append(installed, downloaded...)
	result, err := batch.installUnpackedExtensions(ctx, options, verifyFile)
	if err != nil {
		return Result{}, err
	}
	if len(installed) > 0 {
		result.CRXPaths = make(map[string]string, len(installed))
		for _, extension := range installed {
			result.CRXPaths[extension.ID] = extension.Path
		}
	}
	definitions := externalExtensionDefinitions(options, installed)
	owners := map[string]string{}
	for _, definition := range definitions {
		owners[definition.ID] = definition.ID
	}
	for _, source := range slices.Sorted(maps.Keys(result.ExtensionIDAliases)) {
		id := result.ExtensionIDAliases[source]
		if previous, ok := owners[id]; ok {
			return Result{}, fmt.Errorf("extensions %s and %s both install as %s", previous, source, id)
		}
		owners[id] = source
	}
	if err := batch.syncExternalExtensionDefinitions(options, definitions); err != nil {
		return Result{}, err
	}
	if options.BeforePublish != nil {
		if err := options.BeforePublish(); err != nil {
			return Result{}, err
		}
	}
	if err := batch.commit(ctx); err != nil {
		return Result{}, err
	}
	return result, nil
}

func included[T identifiedCatalogExtension](entries []T, excluded map[string]bool) bool {
	return slices.ContainsFunc(entries, func(entry T) bool {
		return !excluded[entry.catalogIdentity().ID]
	})
}

// RequiresChromeVersion reports whether a store request needs a product version
func (catalog Catalog) RequiresChromeVersion(excluded map[string]bool) bool {
	return included(catalog.ChromeStore, excluded)
}

// RequiresDownload reports whether Tweezle must fetch artifacts over HTTP
func (catalog Catalog) RequiresDownload(excluded map[string]bool) bool {
	return catalog.RequiresChromeVersion(excluded) || included(catalog.CRX, excluded) ||
		included(catalog.ZIP, excluded)
}

// LoadedIDs lists catalog entries the launcher loads from unpacked trees
func (catalog Catalog) LoadedIDs(excluded map[string]bool) []string {
	var ids []string
	for _, extension := range catalog.ZIP {
		if extension.LoadUnpacked && !excluded[extension.ID] {
			ids = append(ids, extension.ID)
		}
	}
	for _, extension := range catalog.Git {
		if extension.LoadUnpacked && !excluded[extension.ID] {
			ids = append(ids, extension.ID)
		}
	}
	return ids
}

// RequiresExternalDirectory reports whether the browser needs definitions
func (catalog Catalog) RequiresExternalDirectory(excluded map[string]bool) bool {
	return included(catalog.ChromeStore, excluded) || included(catalog.CRX, excluded) ||
		included(catalog.UpdateURL, excluded)
}

func normalizeInstallPaths(options *Options) error {
	root, err := filepath.Abs(options.Root)
	if err != nil {
		return fmt.Errorf("resolve extension installation root: %w", err)
	}
	options.Root = root

	directories := make([]string, 0, len(options.ExternalDirs))
	seen := map[string]bool{}
	for index, directory := range options.ExternalDirs {
		if strings.TrimSpace(directory) == "" {
			return fmt.Errorf("external extension directory %d must not be empty", index)
		}
		absolute, err := filepath.Abs(directory)
		if err != nil {
			return fmt.Errorf("resolve external extension directory %q: %w", directory, err)
		}
		if seen[absolute] {
			continue
		}
		seen[absolute] = true
		directories = append(directories, absolute)
	}
	options.ExternalDirs = directories
	return nil
}

func (batch *installBatch) installChromeStoreExtensions(
	ctx context.Context,
	options Options,
	crxDir string,
) ([]installedCRXExtension, error) {
	installed := make(
		[]installedCRXExtension,
		0,
		len(options.Catalog.ChromeStore),
	)
	for _, extension := range options.Catalog.ChromeStore {
		if options.ExcludedIDs[extension.ID] {
			continue
		}
		if options.ChromeVersion == "" {
			return nil, errors.New(
				"chrome product version is required for Chrome Web Store extensions",
			)
		}
		downloadURL, err := ChromeStoreCRXDownloadURLForVersion(
			options.Catalog.ChromeStoreUpdateURL,
			extension.ID,
			options.ChromeVersion,
		)
		if err != nil {
			return nil, err
		}
		download := DownloadedExtension{
			ExtensionIdentity: extension.ExtensionIdentity, URL: downloadURL,
		}
		installedExtension, err := batch.installChromeStoreCRX(ctx, options, crxDir, download)
		if err != nil {
			return nil, err
		}
		installed = append(installed, installedExtension)
	}
	return installed, nil
}

func (batch *installBatch) installChromeStoreCRX(
	ctx context.Context,
	options Options,
	directory string,
	extension DownloadedExtension,
) (result installedCRXExtension, err error) {
	if options.VerifyCRX != nil {
		if options.Resolve == nil {
			return result, errors.New("custom Chrome Store CRX verification requires a version resolver")
		}
		resolved, err := options.Resolve(ctx, extension.URL)
		if err != nil {
			return result, err
		}
		if !validHTTPURL(resolved) {
			return result, errors.New("resolved Chrome Store CRX URL must use HTTP(S)")
		}
		extension.Version, err = ChromeStoreVersionFromCRXURL(extension.ID, resolved)
		if err != nil {
			return result, err
		}
		return batch.installCRXExtension(ctx, directory, extension, options.Download, func(path string) error {
			return options.VerifyCRX(path, extension.ID)
		})
	}

	// The update service picks a version at GET time. Authenticate that exact
	// payload and use its manifest, not a separate request or a URL filename,
	// to identify the artifact we publish.
	err = batch.withStagedDownload(ctx, directory, extension.ID+crxFileExtension, extension.URL, options.Download, func(path string) error {
		version, err := inspectCRX(path, extension.ID, true)
		if err != nil {
			return err
		}
		extension.Version = version
		target := crxCachePath(directory, extension)
		batch.changes = append(batch.changes, installChange{source: path, target: target})
		result = installedCRXExtension{DownloadedExtension: extension, Path: target}
		return nil
	})
	return result, err
}

func (batch *installBatch) installDownloadedExtensions(
	ctx context.Context,
	options Options,
	crxDir string,
	verifyFile func(path, checksum string) error,
) ([]installedCRXExtension, error) {
	installed := make([]installedCRXExtension, 0, len(options.Catalog.CRX))
	for _, extension := range options.Catalog.CRX {
		if options.ExcludedIDs[extension.ID] {
			continue
		}
		installedExtension, err := batch.installCRXExtension(
			ctx,
			crxDir,
			extension,
			options.Download,
			func(path string) error {
				if err := verifyFile(path, extension.SHA256); err != nil {
					return fmt.Errorf("verify %s: %w", extension.Name, err)
				}
				if options.VerifyCRX != nil {
					return options.VerifyCRX(path, extension.ID)
				}
				version, err := inspectCRX(path, extension.ID, false)
				if err != nil {
					return err
				}
				return checkManifestVersion(extension.Name, version, extension.Version)
			},
		)
		if err != nil {
			return nil, err
		}
		installed = append(installed, installedExtension)
	}
	return installed, nil
}

func (batch *installBatch) installUnpackedExtensions(
	ctx context.Context,
	options Options,
	verify func(path, checksum string) error,
) (Result, error) {
	result := Result{ExtensionIDAliases: map[string]string{}}
	for _, extension := range options.Catalog.ZIP {
		if options.ExcludedIDs[extension.ID] {
			continue
		}
		installed, err := batch.installUnpackedExtension(ctx, options, verify, extension)
		if err != nil {
			return Result{}, err
		}
		if extension.LoadUnpacked {
			result.LoadExtensionPaths = append(result.LoadExtensionPaths, installed.Path)
			result.ExtensionIDAliases[extension.ID] = installed.ID
		}
	}
	for _, extension := range options.Catalog.Git {
		if options.ExcludedIDs[extension.ID] {
			continue
		}
		installed, err := batch.installGitExtension(ctx, options, extension)
		if err != nil {
			return Result{}, err
		}
		if extension.LoadUnpacked {
			result.LoadExtensionPaths = append(result.LoadExtensionPaths, installed.Path)
			result.ExtensionIDAliases[extension.ID] = installed.ID
		}
	}
	return result, nil
}

func externalExtensionDefinitions(
	options Options,
	installed []installedCRXExtension,
) []externalExtensionDefinition {
	definitions := make(
		[]externalExtensionDefinition,
		0,
		len(installed)+len(options.Catalog.UpdateURL),
	)
	for _, extension := range installed {
		definitions = append(definitions, externalExtensionDefinition{
			ID: extension.ID,
			Manifest: map[string]string{
				externalCRXPathKey: extension.Path,
				externalVersionKey: extension.Version,
			},
		})
	}
	for _, extension := range options.Catalog.UpdateURL {
		if options.ExcludedIDs[extension.ID] {
			continue
		}
		definitions = append(definitions, externalExtensionDefinition{
			ID: extension.ID,
			Manifest: map[string]string{
				externalUpdateURLKey: extension.UpdateURL,
			},
		})
	}
	return definitions
}

// syncExternalExtensionDefinitions mirrors definitions to every configured
// Chromium search directory. Chromium scans non-recursive <extension-id>.json
// files in these directories. Removal is intentionally compare-before-delete:
// files not in the ledger, or whose contents no longer match it, belong to the
// user and survive reconciliation.
// Loader source: https://chromium.googlesource.com/chromium/src/+/dddaafb376caed960222ec039fe068737c3bb2db/chrome/browser/extensions/external_pref_loader.cc#90
func (batch *installBatch) syncExternalExtensionDefinitions(
	options Options,
	definitions []externalExtensionDefinition,
) error {
	statePath := filepath.Join(options.Root, externalStateFile)
	previous, err := readExternalExtensionState(statePath)
	if err != nil {
		return err
	}

	current := externalExtensionState{
		Version:     externalStateVersion,
		Directories: make(map[string]externalExtensionDirectoryState, len(options.ExternalDirs)),
	}
	for _, externalDir := range options.ExternalDirs {
		if err := os.MkdirAll(externalDir, fileutil.DefaultDirPerm); err != nil {
			return err
		}
		externalDir, err = filepath.EvalSymlinks(externalDir)
		if err != nil {
			return err
		}
		if _, seen := current.Directories[externalDir]; seen {
			continue
		}
		manifests := make(externalExtensionDirectoryState, len(definitions))
		for _, definition := range definitions {
			path := filepath.Join(externalDir, definition.ID+externalManifestFileExtension)
			old := previous.Directories[externalDir][definition.ID]
			onDisk, err := readDefinition(path)
			if err != nil {
				return err
			}
			if onDisk != nil && (old == nil || !maps.Equal(onDisk, old)) {
				if maps.Equal(onDisk, definition.Manifest) {
					// Matching user files stay outside our ownership ledger
					continue
				}
				return fmt.Errorf("refusing to overwrite an unmanaged or modified extension definition: %s", path)
			}
			if !maps.Equal(onDisk, definition.Manifest) {
				if err := batch.stageJSON(path, definition.Manifest, fileutil.DefaultFilePerm, &onDisk); err != nil {
					return err
				}
			}
			manifests[definition.ID] = maps.Clone(definition.Manifest)
		}
		current.Directories[externalDir] = manifests
	}

	for _, directory := range slices.Sorted(maps.Keys(previous.Directories)) {
		for _, id := range slices.Sorted(maps.Keys(previous.Directories[directory])) {
			if _, stillManaged := current.Directories[directory][id]; stillManaged {
				continue
			}
			path := filepath.Join(directory, id+externalManifestFileExtension)
			onDisk, err := readDefinition(path)
			if err != nil {
				return err
			}
			if maps.Equal(onDisk, previous.Directories[directory][id]) {
				batch.changes = append(batch.changes, installChange{target: path, expected: &onDisk})
			}
		}
	}
	return batch.stageJSON(statePath, current, fileutil.PrivateFilePerm, nil)
}

func readExternalExtensionState(path string) (externalExtensionState, error) {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return externalExtensionState{}, fmt.Errorf("managed external extension state must be a regular file: %s", path)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return externalExtensionState{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return externalExtensionState{
			Version:     externalStateVersion,
			Directories: map[string]externalExtensionDirectoryState{},
		}, nil
	}
	if err != nil {
		return externalExtensionState{}, err
	}
	var state externalExtensionState
	if err := json.Unmarshal(data, &state); err != nil {
		return externalExtensionState{}, fmt.Errorf(
			"parse managed external extension state %s: %w",
			path,
			err,
		)
	}
	if state.Version != externalStateVersion {
		return externalExtensionState{}, fmt.Errorf(
			"managed external extension state %s has unsupported version %d",
			path,
			state.Version,
		)
	}
	for directory, manifests := range state.Directories {
		if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
			return externalExtensionState{}, fmt.Errorf(
				"managed external extension state has invalid directory %q",
				directory,
			)
		}
		for id, manifest := range manifests {
			if !ValidExtensionID(id) {
				return externalExtensionState{}, fmt.Errorf(
					"managed external extension state has invalid extension ID %q",
					id,
				)
			}
			if !validExternalManifest(manifest) {
				return externalExtensionState{}, fmt.Errorf(
					"managed external extension state has invalid manifest for %q",
					id,
				)
			}
		}
	}
	// Older ledgers stored the spelling of the configured directory. Resolve
	// aliases before comparing desired and stale definitions in the same folder
	directories := make(map[string]externalExtensionDirectoryState)
	for directory, manifests := range state.Directories {
		resolved, err := filepath.EvalSymlinks(directory)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return externalExtensionState{}, err
		}
		if directories[resolved] == nil {
			directories[resolved] = externalExtensionDirectoryState{}
		}
		for id, manifest := range manifests {
			if old := directories[resolved][id]; old != nil && !maps.Equal(old, manifest) {
				return externalExtensionState{}, fmt.Errorf("conflicting ownership records for extension %s in %s", id, resolved)
			}
			directories[resolved][id] = manifest
		}
	}
	state.Directories = directories
	return state, nil
}

func validExternalManifest(manifest externalExtensionManifest) bool {
	if updateURL, ok := manifest[externalUpdateURLKey]; ok {
		return len(manifest) == 1 && ValidURL(updateURL)
	}
	crxPath, hasCRX := manifest[externalCRXPathKey]
	version, hasVersion := manifest[externalVersionKey]
	return len(manifest) == 2 && hasCRX && hasVersion &&
		filepath.IsAbs(crxPath) && filepath.Clean(crxPath) == crxPath &&
		ValidExternalVersion(version)
}

func readDefinition(path string) (externalExtensionManifest, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// An invalid or linked definition is present but never owned
	if !info.Mode().IsRegular() {
		return externalExtensionManifest{}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var current externalExtensionManifest
	if err := json.Unmarshal(data, &current); err != nil || current == nil {
		return externalExtensionManifest{}, nil
	}
	return current, nil
}

func (batch *installBatch) installCRXExtension(
	ctx context.Context,
	directory string,
	extension DownloadedExtension,
	download DownloadFunc,
	verify func(path string) error,
) (installedCRXExtension, error) {
	target := crxCachePath(directory, extension)
	if err := batch.ensureDownloaded(ctx, target, extension.URL, download, verify); err != nil {
		return installedCRXExtension{}, err
	}
	return installedCRXExtension{
		DownloadedExtension: extension,
		Path:                target,
	}, nil
}

func crxCachePath(directory string, extension DownloadedExtension) string {
	return filepath.Join(directory, extension.ID+"-"+extension.Version+crxFileExtension)
}

func (batch *installBatch) installUnpackedExtension(
	ctx context.Context,
	options Options,
	verify func(path, checksum string) error,
	extension ZIPExtension,
) (_ installedUnpackedExtension, err error) {
	artifact, err := resolveReleaseArtifact(ctx, options, extension)
	if err != nil {
		return installedUnpackedExtension{}, err
	}
	if artifact.validateRelease("ZIP", extension.Name) != nil {
		return installedUnpackedExtension{}, fmt.Errorf(
			"%s release metadata is incomplete",
			extension.Name,
		)
	}
	paths, err := prepareUnpackedExtensionPaths(options.Root, extension.ID, artifact.Version)
	if err != nil {
		return installedUnpackedExtension{}, err
	}
	var staged stagedUnpackedExtension
	err = batch.ensureDownloaded(
		ctx,
		paths.archive,
		artifact.URL,
		options.Download,
		func(path string) error {
			if err := verify(path, artifact.SHA256); err != nil {
				return fmt.Errorf("verify %s: %w", extension.Name, err)
			}
			var err error
			staged, err = stageUnpackedArchive(paths, extension, path, artifact.Version)
			return err
		},
	)
	if staged.root != "" {
		batch.temporary = append(batch.temporary, staged.root)
	}
	if err != nil {
		return installedUnpackedExtension{}, err
	}
	return batch.stageDirectory(staged.path, paths.target, extension.Name, staged.id)
}

func prepareUnpackedExtensionPaths(
	root,
	extensionID,
	version string,
) (unpackedExtensionPaths, error) {
	archiveDir := filepath.Join(root, zipExtensionArchiveDir)
	unpackedDir := filepath.Join(root, unpackedExtensionDir)
	for _, directory := range []string{archiveDir, unpackedDir} {
		if err := os.MkdirAll(directory, fileutil.DefaultDirPerm); err != nil {
			return unpackedExtensionPaths{}, err
		}
	}
	return unpackedExtensionPaths{
		archive: filepath.Join(
			archiveDir,
			extensionID+"-"+version+zipFileExtension,
		),
		unpackedDir: unpackedDir,
		target:      filepath.Join(unpackedDir, extensionID),
		tempPrefix:  "." + extensionID + "-",
	}, nil
}

func stageUnpackedArchive(
	paths unpackedExtensionPaths,
	extension ZIPExtension,
	archive, version string,
) (_ stagedUnpackedExtension, err error) {
	temporaryDir, err := os.MkdirTemp(paths.unpackedDir, paths.tempPrefix)
	if err != nil {
		return stagedUnpackedExtension{}, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(temporaryDir))
		}
	}()
	if err := ExtractZipFile(archive, temporaryDir); err != nil {
		return stagedUnpackedExtension{}, fmt.Errorf("extract %s: %w", extension.Name, err)
	}
	sourceDir := filepath.Join(temporaryDir, filepath.FromSlash(extension.ArchiveRoot))
	if extension.ManifestKey != "" {
		manifestPath := filepath.Join(sourceDir, manifestFilename)
		data, err := readUnpackedManifest(manifestPath)
		if err != nil {
			return stagedUnpackedExtension{}, err
		}
		var manifest map[string]jsontext.Value
		if err := json.Unmarshal(data, &manifest); err != nil {
			return stagedUnpackedExtension{}, err
		}
		if manifest == nil {
			return stagedUnpackedExtension{}, errors.New("manifest must be a JSON object")
		}
		key, err := json.Marshal(extension.ManifestKey)
		if err != nil {
			return stagedUnpackedExtension{}, err
		}
		manifest["key"] = key
		if _, err := fileutil.WriteJSONIfChanged(manifestPath, manifest, fileutil.DefaultFilePerm); err != nil {
			return stagedUnpackedExtension{}, err
		}
	}
	id, err := validateUnpackedManifest(sourceDir, extension.Name, version)
	if err != nil {
		return stagedUnpackedExtension{}, err
	}
	return stagedUnpackedExtension{root: temporaryDir, path: sourceDir, id: id}, nil
}

func (batch *installBatch) installGitExtension(
	ctx context.Context,
	options Options,
	extension GitExtension,
) (_ installedUnpackedExtension, err error) {
	if options.CheckoutGit == nil {
		return installedUnpackedExtension{}, errors.New(
			"git checkout function is required for Git extensions",
		)
	}
	unpackedDir := filepath.Join(options.Root, unpackedExtensionDir)
	if err := os.MkdirAll(unpackedDir, fileutil.DefaultDirPerm); err != nil {
		return installedUnpackedExtension{}, err
	}
	temporaryDir, err := os.MkdirTemp(unpackedDir, "."+extension.ID+"-git-")
	if err != nil {
		return installedUnpackedExtension{}, err
	}
	batch.temporary = append(batch.temporary, temporaryDir)
	revision, err := options.CheckoutGit(ctx, temporaryDir, extension)
	if err != nil {
		return installedUnpackedExtension{}, fmt.Errorf(
			"check out Git extension %s: %w",
			extension.Name,
			err,
		)
	}
	if !ValidGitCommit(revision.Commit) {
		return installedUnpackedExtension{}, fmt.Errorf(
			"%s Git revision metadata is incomplete",
			extension.Name,
		)
	}
	if extension.updatePolicy() == UpdatePolicyPinned &&
		!strings.EqualFold(revision.Commit, extension.Commit) {
		return installedUnpackedExtension{}, fmt.Errorf(
			"%s resolved Git commit %s, want pinned commit %s",
			extension.Name,
			revision.Commit,
			extension.Commit,
		)
	}
	id, err := validateUnpackedManifest(temporaryDir, extension.Name, "")
	if err != nil {
		return installedUnpackedExtension{}, err
	}
	return batch.stageDirectory(temporaryDir, filepath.Join(unpackedDir, extension.ID), extension.Name, id)
}

func (batch *installBatch) stageDirectory(sourceDir, target, name, installedID string) (installedUnpackedExtension, error) {
	batch.changes = append(batch.changes, installChange{source: sourceDir, target: target, directory: true})
	if installedID == "" {
		parent, err := filepath.EvalSymlinks(filepath.Dir(target))
		if err != nil {
			return installedUnpackedExtension{}, fmt.Errorf("resolve installed %s path: %w", name, err)
		}
		installedID = UnpackedExtensionID(filepath.Join(parent, filepath.Base(target)))
	}
	return installedUnpackedExtension{ID: installedID, Path: target}, nil
}

func resolveReleaseArtifact(
	ctx context.Context,
	options Options,
	extension ZIPExtension,
) (ReleaseArtifact, error) {
	if extension.updatePolicy() == UpdatePolicyPinned {
		return extension.ReleaseArtifact, nil
	}
	if options.ResolveLatestRelease == nil {
		return ReleaseArtifact{}, errors.New(
			"latest GitHub release resolver is required for latest ZIP extensions",
		)
	}
	artifact, err := options.ResolveLatestRelease(
		ctx,
		extension.Repository,
		extension.AssetTemplate,
	)
	if err != nil {
		return ReleaseArtifact{}, fmt.Errorf(
			"resolve latest %s release: %w",
			extension.Name,
			err,
		)
	}
	return artifact, nil
}

func (batch *installBatch) ensureDownloaded(
	ctx context.Context,
	target,
	rawURL string,
	download DownloadFunc,
	verify func(path string) error,
) error {
	if _, err := boundedFileSize(target, maxArtifactBytes); err == nil {
		if err := verify(target); err == nil {
			return nil
		}
	}
	return batch.withStagedDownload(ctx, filepath.Dir(target), filepath.Base(target), rawURL, download, func(path string) error {
		if err := verify(path); err != nil {
			return err
		}
		batch.changes = append(batch.changes, installChange{source: path, target: target})
		return nil
	})
}

func (batch *installBatch) withStagedDownload(
	ctx context.Context,
	directory, name, rawURL string,
	download DownloadFunc,
	publish func(path string) error,
) (err error) {
	if !validHTTPURL(rawURL) {
		return errors.New("extension download URL must use HTTP(S)")
	}
	stage, err := os.MkdirTemp(directory, ".download-")
	if err != nil {
		return err
	}
	batch.temporary = append(batch.temporary, stage)
	path := filepath.Join(stage, name)
	if err := download(ctx, path, rawURL); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := boundedFileSize(path, maxArtifactBytes); err != nil {
		return err
	}
	return publish(path)
}

func validateUnpackedManifest(
	extensionDir,
	name,
	version string,
) (string, error) {
	data, err := readUnpackedManifest(filepath.Join(extensionDir, manifestFilename))
	if err != nil {
		return "", fmt.Errorf("read %s manifest: %w", name, err)
	}
	// "version" is the extension package version used for release matching;
	// it is unrelated to the integer "manifest_version" API contract. Do not
	// reject Manifest V2 here: Chromium owns manifest/API validation, and Helium
	// deliberately keeps Chromium's MV2 paths enabled.
	// Upstream gate: https://chromium.googlesource.com/chromium/src/+/dddaafb376caed960222ec039fe068737c3bb2db/extensions/browser/manifest_v2_handler.cc#111
	// Helium source: https://redirect.github.com/imputnet/helium/blob/42bc6558925c5c9a07b01437bbdd6c7e577680b2/patches/ungoogled-chromium/extensions-manifestv2.patch
	var manifest struct {
		Version string         `json:"version"`
		Key     jsontext.Value `json:"key"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("parse %s manifest: %w", name, err)
	}
	if err := checkManifestVersion(name, manifest.Version, version); err != nil {
		return "", err
	}
	if len(manifest.Key) == 0 {
		return "", nil
	}
	var key string
	if err := json.Unmarshal(manifest.Key, &key); err != nil {
		return "", fmt.Errorf("parse %s manifest public key: %w", name, err)
	}
	installedID, err := extensionIDFromManifestKey(key)
	if err != nil {
		return "", fmt.Errorf("parse %s manifest public key: %w", name, err)
	}
	return installedID, nil
}

func checkManifestVersion(name, actual, expected string) error {
	if expected == "" {
		if !ValidExternalVersion(actual) {
			return fmt.Errorf("%s manifest has invalid version %q", name, actual)
		}
		return nil
	}
	order, err := CompareExternalVersions(actual, expected)
	if err != nil {
		return fmt.Errorf("%s manifest version: %w", name, err)
	}
	if order != 0 {
		return fmt.Errorf("%s manifest version is %q, want %q", name, actual, expected)
	}
	return nil
}

// UnpackedManifestID returns the identity Chromium derives from a manifest key
// or, for extensions without a key, their resolved installation path
func UnpackedManifestID(directory string) (string, error) {
	directory, err := filepath.Abs(directory)
	if err != nil {
		return "", err
	}
	id, err := validateUnpackedManifest(directory, "extension", "")
	if err != nil || id != "" {
		return id, err
	}
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return "", err
	}
	return UnpackedExtensionID(resolved), nil
}

// extensionIDFromManifestKey mirrors Extension::ParsePEMKeyBytes followed by
// crx_file::id_util::GenerateId. Chromium treats the decoded key as opaque
// bytes; parsing or re-marshalling it as X.509 would reject valid manifest
// inputs and could derive a different ID.
// Source: extensions/common/extension.cc ComputeExtensionID and
// Extension::ParsePEMKeyBytes in the audited Chromium revision.
func extensionIDFromManifestKey(input string) (string, error) {
	if input == "" || len(input) > manifestKeyMaxBytes {
		return "", errors.New("public key is empty or too large")
	}
	encoded := input
	if strings.HasPrefix(encoded, manifestKeyPEMBegin) {
		encoded = collapsePEMWhitespace(encoded)
		var hasHeader, hasFooter bool
		_, encoded, hasHeader = strings.Cut(encoded, manifestKeyHeaderEnd)
		encoded, _, hasFooter = strings.CutLast(encoded, manifestKeyPEMEnd)
		if !hasHeader || !hasFooter {
			return "", errors.New("public key has invalid PEM markers")
		}
		if encoded == "" {
			return "", errors.New("public key has empty PEM data")
		}
	}
	// encoding/base64 intentionally ignores CR and LF. Chromium's strict
	// Base64Decode does not, so reject any ASCII whitespace left after the PEM
	// newline-collapse step.
	if strings.ContainsAny(encoded, " \t\n\v\f\r") {
		return "", errors.New("public key base64 contains whitespace")
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("decode public key: %w", err)
	}
	return extensionIDFromBytes(decoded), nil
}

var pemWhitespace = regexp.MustCompile(`[[:space:]]+`)

// Chromium's CollapseWhitespaceASCII removes runs containing line breaks
// and collapses other runs to a space, which is invalid inside base64 data
func collapsePEMWhitespace(value string) string {
	return pemWhitespace.ReplaceAllStringFunc(strings.Trim(value, " \t\n\v\f\r"), func(run string) string {
		if strings.ContainsAny(run, "\r\n") {
			return ""
		}
		return " "
	})
}

// VerifyFileSHA256 streams path through SHA-256 and compares it with checksum.
// checksum may be lowercase/uppercase hex, "sha256:"-prefixed hex, or an SRI
// "sha256-" base64 digest; parseSHA256 requires exactly 32 decoded bytes.
// This authenticates pinned bytes independently of the browser's CRX policy
func VerifyFileSHA256(path, checksum string) (err error) {
	want, err := parseSHA256(checksum)
	if err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	verifier := digest.NewDigestFromBytes(digest.SHA256, want).Verifier()
	if _, err := io.Copy(verifier, file); err != nil {
		return err
	}
	if !verifier.Verified() {
		return fmt.Errorf("SHA-256 checksum mismatch for %s", path)
	}
	return nil
}

// UnpackedExtensionID mirrors Chromium's GenerateIdForPath on the supported
// POSIX platforms: SHA-256 of the normalized path bytes, first 16 digest bytes,
// hex nibbles mapped from 0-f to a-p. Callers resolve symlinks first because
// Chromium canonicalizes an unpacked path before deriving its stable ID.
// Source: https://chromium.googlesource.com/chromium/src/+/dddaafb376caed960222ec039fe068737c3bb2db/components/crx_file/id_util.cc#66
func UnpackedExtensionID(extensionPath string) string {
	return extensionIDFromBytes([]byte(filepath.Clean(extensionPath)))
}

func extensionIDFromBytes(input []byte) string {
	sum := sha256.Sum256(input)
	return extensionIDFromHashPrefix(sum[:extensionIDLength/extensionIDCharactersPerByte])
}

func extensionIDFromHashPrefix(prefix []byte) string {
	var id [extensionIDLength]byte
	for index, value := range prefix {
		id[index*extensionIDCharactersPerByte] =
			extensionIDAlphabetStart + value>>extensionIDHighNibbleShift
		id[index*extensionIDCharactersPerByte+1] =
			extensionIDAlphabetStart + value&extensionIDNibbleMask
	}
	return string(id[:])
}

// ChromeStoreCRXDownloadURLForVersion builds the redirect form of the Omaha
// extension update request. The x value is itself an encoded query fragment
// ("id=<id>&uc"); prodversion participates in server-side compatibility
// selection, and acceptformat asks the service for a complete CRX artifact.
// This request runs through Options.Download, outside the browser. Helium's
// in-browser extension proxy therefore cannot rewrite it; configure this
// package's update URL/network path explicitly when that privacy boundary
// matters.
// Source: https://chromium.googlesource.com/chromium/src/+/dddaafb376caed960222ec039fe068737c3bb2db/extensions/browser/webstore_installer.cc#194
// Helium proxy patch: https://redirect.github.com/imputnet/helium/blob/42bc6558925c5c9a07b01437bbdd6c7e577680b2/patches/helium/core/proxy-extension-downloads.patch
func ChromeStoreCRXDownloadURLForVersion(updateURL, id, chromeVersion string) (string, error) {
	if !ValidExtensionID(id) {
		return "", fmt.Errorf("invalid Chrome Store extension ID %q", id)
	}
	if !ValidExternalVersion(chromeVersion) {
		return "", fmt.Errorf("invalid Chrome product version %q", chromeVersion)
	}
	parsed, err := url.Parse(updateURL)
	if err != nil {
		return "", fmt.Errorf("parse Chrome Store update URL for %s: %w", id, err)
	}
	if !isHTTPURL(parsed) {
		return "", errors.New("expected an HTTP(S) Chrome Store update URL")
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return "", fmt.Errorf("parse Chrome Store update query for %s: %w", id, err)
	}
	query.Set(chromeStoreResponseKey, chromeStoreResponseRedirect)
	query.Set(chromeStoreProductVersionKey, chromeVersion)
	query.Set(chromeStoreAcceptFormatKey, chromeStoreCRXFormats)
	query.Set(chromeStoreOSKey, chromiumUpdateOS())
	query.Set(chromeStoreArchitectureKey, chromiumUpdateArchitecture())
	query.Set(chromeStoreProductKey, chromeStoreProduct)
	query.Set(chromeStoreExtensionKey, "id="+id+chromeStoreInstallSuffix)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func chromiumUpdateOS() string {
	switch runtime.GOOS {
	case "darwin":
		return "mac"
	case "windows":
		return "win"
	default:
		return runtime.GOOS
	}
}

func chromiumUpdateArchitecture() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "x86"
	case "mips64le":
		return "mips64el"
	case "mipsle":
		return "mipsel"
	case "loong64":
		return "loongarch64"
	case "ppc64le":
		return "ppc64"
	default:
		return runtime.GOARCH
	}
}

// ChromeStoreVersionFromCRXURL extracts the version from the redirect target's
// conventional <UPPERCASE_ID>_<underscore-version>.crx filename. This is update
// service response parsing for custom integrations. The built-in installer
// derives the version from the verified manifest instead
func ChromeStoreVersionFromCRXURL(id, crxURL string) (string, error) {
	parsed, err := url.Parse(crxURL)
	if err != nil {
		return "", fmt.Errorf("parse Chrome Store CRX URL for %s: %w", id, err)
	}
	filename := filepath.Base(parsed.Path)
	prefix := strings.ToUpper(id) + "_"
	version, ok := strings.CutPrefix(filename, prefix)
	if !ok {
		return "", fmt.Errorf("parse Chrome Store CRX version for %s from %s", id, crxURL)
	}
	version, ok = strings.CutSuffix(version, crxFileExtension)
	if !ok {
		return "", fmt.Errorf("parse Chrome Store CRX version for %s from %s", id, crxURL)
	}
	version = strings.ReplaceAll(version, "_", ".")
	if !ValidExternalVersion(version) {
		return "", fmt.Errorf("invalid Chrome Store CRX version %q for %s", version, id)
	}
	return version, nil
}
