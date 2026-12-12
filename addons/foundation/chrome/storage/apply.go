package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	chromium "github.com/4evy/tweezle/addons/foundation/chrome"
	"github.com/4evy/tweezle/addons/foundation/chrome/extensions"
	"github.com/4evy/tweezle/internal/profilestage"
	"github.com/syndtr/goleveldb/leveldb"
)

// Apply validates, plans, and commits extension-storage settings in source
// order. It edits Chromium's LevelDB ValueStore representation directly, so
// the browser must be closed. Direct writes do not emit chrome.storage change
// events. Sync-area writes update the local cache only; when cloud sync already
// has state, Chromium's startup merge treats that state as authoritative and
// may overwrite these bytes.
// Source: https://chromium.googlesource.com/chromium/src/+/dddaafb376caed960222ec039fe068737c3bb2db/chrome/browser/extensions/api/storage/syncable_settings_storage.cc#189
func Apply(ctx context.Context, options ApplyOptions) error {
	return ApplyWithRuntime(ctx, options, chromium.EnsureProfileNotRunning, nil)
}

// Runtime edits one extension in an isolated copy of the pending settings
type Runtime struct {
	ID  string
	Run func(profile string) error
}

// ValidateApply checks settings and their input bindings without opening a profile
func ValidateApply(ctx context.Context, options ApplyOptions) error {
	_, err := preparePlans(ctx, options)
	return err
}

func preparePlans(ctx context.Context, options ApplyOptions) ([]extensionStoragePlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if options.ProfileDir == "" {
		return nil, errors.New("profile directory is required")
	}
	if err := extensions.ValidateIDAliases(options.ExtensionIDAliases); err != nil {
		return nil, err
	}
	sources, err := loadSettingsSources(options.SettingsSource, options.Settings)
	if err != nil {
		return nil, err
	}
	parsed, err := parseSettingsSources(sources)
	if err != nil {
		return nil, err
	}
	return buildExtensionStoragePlans(ctx, parsed, options)
}

// ApplyWithRuntime publishes all local, sync and runtime changes together
// Each script sees earlier mutations, but a failed script discards the batch
func ApplyWithRuntime(ctx context.Context, options ApplyOptions, checkProfile func(string) error, runtimes []Runtime) error {
	plans, err := preparePlans(ctx, options)
	if err != nil {
		return err
	}
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if checkProfile == nil {
			return errors.New("profile lock check is required")
		}
		return checkProfile(options.ProfileDir)
	}
	if err := check(); err != nil {
		return err
	}
	var paths []string
	for _, plan := range plans {
		area, err := plan.Area.directory()
		if err != nil {
			return err
		}
		paths = append(paths, filepath.Join(area, plan.ID))
	}
	for _, runtime := range runtimes {
		if !extensions.ValidExtensionID(runtime.ID) || runtime.Run == nil {
			return fmt.Errorf("invalid extension runtime for %q", runtime.ID)
		}
		paths = append(paths, chromium.ExtensionStoragePaths(runtime.ID)...)
	}
	if len(paths) == 0 {
		return nil
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	stage, err := profilestage.NewDirectoryStores(options.ProfileDir, paths, "Default")
	if err != nil {
		return err
	}
	defer stage.Remove()
	// Opening a copy alone would bypass locks held on the real stores
	for _, path := range paths {
		lock, err := reserveExistingStore(filepath.Join(options.ProfileDir, path))
		if err != nil {
			return fmt.Errorf("lock storage %s: %w", path, err)
		}
		if lock != nil {
			defer func() { _ = lock.Close() }()
		}
	}
	for _, plan := range plans {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := applyExtensionStoragePlan(stage.Directory(), plan); err != nil {
			return err
		}
	}
	for _, runtime := range runtimes {
		if err := check(); err != nil {
			return err
		}
		if err := runtime.Run(stage.Directory()); err != nil {
			return err
		}
	}
	return stage.Commit(check)
}

func buildExtensionStoragePlans(
	ctx context.Context,
	sources []parsedSettingsSource,
	options ApplyOptions,
) ([]extensionStoragePlan, error) {
	builder := extensionStoragePlanBuilder{
		aliases: options.ExtensionIDAliases,
		indices: map[extensionStorageTarget]int{},
	}
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := builder.addSource(source, options.Input); err != nil {
			return nil, err
		}
	}
	return builder.plans, nil
}

func (builder *extensionStoragePlanBuilder) addSource(
	source parsedSettingsSource,
	input Input,
) error {
	builder.addEntryGroups(source)
	if err := builder.addOperations(source); err != nil {
		return err
	}
	return builder.addInputs(source, input)
}

func (builder *extensionStoragePlanBuilder) addEntryGroups(source parsedSettingsSource) {
	for _, group := range source.Settings.entryGroups() {
		for _, entry := range group.entries {
			for _, key := range slices.Sorted(maps.Keys(entry.Values)) {
				builder.add(group.area, entry.ID, storageMutation{
					Source:    source.Name,
					Key:       key,
					Operation: group.operation,
					Encoding:  EncodingJSON,
					Value:     entry.Values[key],
				})
			}
		}
	}
}

func (builder *extensionStoragePlanBuilder) addOperations(source parsedSettingsSource) error {
	for _, operation := range source.Settings.Operations {
		value, err := rawJSONValue(operation.Value)
		if err != nil {
			return fmt.Errorf("read operation from %s: %w", source.Name, err)
		}
		builder.add(operation.Area, operation.ID, storageMutation{
			Source:    source.Name,
			Key:       operation.Key,
			Path:      operation.Path,
			Operation: operation.Operation.normalized(),
			Encoding:  operation.Encoding.normalized(),
			Value:     value,
		})
	}
	return nil
}

func (builder *extensionStoragePlanBuilder) addInputs(
	source parsedSettingsSource,
	input Input,
) error {
	for _, setting := range source.Settings.Inputs {
		value, ok := input.ExtensionValues[setting.Name]
		if !ok {
			continue
		}
		kind := setting.Operation.normalized()
		inputSource := fmt.Sprintf("input %q from %s", setting.Name, source.Name)
		if err := validateMutationValue(inputSource, kind, value); err != nil {
			return err
		}
		builder.add(setting.Area, setting.ID, storageMutation{
			Source:    inputSource,
			Key:       setting.Key,
			Path:      setting.Path,
			Operation: kind,
			Encoding:  setting.Encoding.normalized(),
			Value:     value,
		})
	}
	return nil
}

func (builder *extensionStoragePlanBuilder) add(
	area Area,
	id string,
	mutation storageMutation,
) {
	target := extensionStorageTarget{
		Area: area,
		ID:   resolveExtensionID(builder.aliases, id),
	}
	index, exists := builder.indices[target]
	if !exists {
		index = len(builder.plans)
		builder.indices[target] = index
		builder.plans = append(
			builder.plans,
			extensionStoragePlan{extensionStorageTarget: target},
		)
	}
	builder.plans[index].Mutations = append(builder.plans[index].Mutations, mutation)
}

func applyExtensionStoragePlan(profileDir string, plan extensionStoragePlan) error {
	area, err := plan.Area.directory()
	if err != nil {
		return err
	}
	path := filepath.Join(profileDir, area, plan.ID)
	entries, err := os.ReadDir(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	original := map[string][]byte{}
	if len(entries) > 0 {
		// Read first so a no-op never rotates logs or rewrites the manifest
		err := withExistingStorage(profileDir, area, plan.ID, func(database *leveldb.DB) error {
			var err error
			original, err = readExtensionStorageState(database)
			return err
		})
		if err != nil {
			return fmt.Errorf("read existing %s/%s: %w", area, plan.ID, err)
		}
	}
	state := maps.Clone(original)
	if err := applyStorageMutations(state, area, plan); err != nil {
		return err
	}
	if plan.Area == AreaSync {
		if err := validateSyncStorageState(state); err != nil {
			return fmt.Errorf("validate %s/%s: %w", area, plan.ID, err)
		}
	}
	if maps.EqualFunc(original, state, bytes.Equal) {
		return nil
	}
	return withStorage(profileDir, area, plan.ID, func(database *leveldb.DB) error {
		return writeExtensionStorageState(database, original, state)
	})
}

func applyStorageMutations(
	state map[string][]byte,
	area string,
	plan extensionStoragePlan,
) error {
	for _, mutation := range plan.Mutations {
		if err := applyStorageMutation(state, area, plan.ID, mutation); err != nil {
			return err
		}
	}
	return nil
}

func applyStorageMutation(
	state map[string][]byte,
	area,
	extensionID string,
	mutation storageMutation,
) error {
	if applyDirectStorageMutation(state, mutation) {
		return nil
	}
	document := mutation.Value
	if mutation.Operation != OperationSet || mutation.Path != "" {
		current, err := decodeMutationDocument(state, mutation)
		if err != nil {
			return fmt.Errorf(
				"apply %s to %s/%s/%s from %s: decode: %w",
				mutation.Operation,
				area,
				extensionID,
				mutation.Key,
				mutation.Source,
				err,
			)
		}
		var changed bool
		document, changed, err = mutateStorageValue(
			current,
			mutation.Path,
			mutation.Operation,
			mutation.Value,
		)
		if err != nil {
			return fmt.Errorf(
				"apply %s to %s/%s/%s path %q from %s: %w",
				mutation.Operation,
				area,
				extensionID,
				mutation.Key,
				mutation.Path,
				mutation.Source,
				err,
			)
		}
		if !changed {
			return nil
		}
	}
	encoded, err := encodeStorageValue(document, mutation.Encoding)
	if err != nil {
		return fmt.Errorf(
			"apply %s to %s/%s/%s from %s: encode: %w",
			mutation.Operation,
			area,
			extensionID,
			mutation.Key,
			mutation.Source,
			err,
		)
	}
	state[mutation.Key] = encoded
	return nil
}

func applyDirectStorageMutation(
	state map[string][]byte,
	mutation storageMutation,
) bool {
	switch mutation.Operation {
	case OperationClear:
		clear(state)
		return true
	case OperationRemove:
		if mutation.Path == "" {
			delete(state, mutation.Key)
			return true
		}
	case OperationSet,
		OperationMerge,
		OperationAppend:
	}
	return false
}

func decodeMutationDocument(
	state map[string][]byte,
	mutation storageMutation,
) (any, error) {
	raw, exists := state[mutation.Key]
	if exists {
		decoded, err := decodeStorageValue(raw, mutation.Encoding)
		if err != nil {
			return nil, err
		}
		return decoded, nil
	}
	if mutation.Path != "" {
		return map[string]any{}, nil
	}
	return nil, nil
}

func readExtensionStorageState(database *leveldb.DB) (map[string][]byte, error) {
	state := map[string][]byte{}
	iterator := database.NewIterator(nil, nil)
	defer iterator.Release()
	for iterator.Next() {
		state[string(iterator.Key())] = slices.Clone(iterator.Value())
	}
	if err := iterator.Error(); err != nil {
		return nil, err
	}
	return state, nil
}

func writeExtensionStorageState(
	database *leveldb.DB,
	original,
	state map[string][]byte,
) error {
	// Chromium's LeveldbValueStore also maps each storage key directly to JSON
	// bytes. One batch keeps this target's deletes and puts atomic, but bypasses
	// StorageFrontend observers and SyncableSettingsStorage by design.
	// Source: https://chromium.googlesource.com/chromium/src/+/dddaafb376caed960222ec039fe068737c3bb2db/components/value_store/leveldb_value_store.cc#291
	batch := new(leveldb.Batch)
	for _, key := range slices.Sorted(maps.Keys(original)) {
		if _, exists := state[key]; !exists {
			batch.Delete([]byte(key))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(state)) {
		value := state[key]
		if bytes.Equal(original[key], value) {
			continue
		}
		batch.Put([]byte(key), value)
	}
	return database.Write(batch, nil)
}
