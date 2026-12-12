package storage

import (
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/4evy/tweezle/addons/foundation/chrome/extensions"
	jsonutil "github.com/4evy/tweezle/internal/json"
)

// ValidateFiles validates extension-storage settings without writing a profile.
func ValidateFiles(paths []string) error {
	sources, err := loadSettingsSources(nil, paths)
	if err != nil {
		return err
	}
	_, err = parseSettingsSources(sources)
	return err
}

func loadSettingsSources(inline []SettingsSource, paths []string) ([]SettingsSource, error) {
	sources := slices.Clone(inline)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read extension settings file %s: %w", path, err)
		}
		sources = append(sources, SettingsSource{Name: path, Data: data})
	}
	return sources, nil
}

func parseSettingsSources(sources []SettingsSource) ([]parsedSettingsSource, error) {
	parsed := make([]parsedSettingsSource, 0, len(sources))
	var errs []error
	for _, source := range sources {
		settings := &Settings{SchemaVersion: extensionSettingsSchemaVersion}
		err := jsonutil.Strict.UnmarshalInto(source.Data, &settings)
		if err != nil {
			errs = append(errs, fmt.Errorf("parse extension settings file %s: %w", source.Name, err))
			continue
		}
		if settings == nil {
			errs = append(errs, fmt.Errorf("extension settings file %s must be an object", source.Name))
			continue
		}
		if err := settings.validate(); err != nil {
			errs = append(errs, fmt.Errorf("validate extension settings file %s: %w", source.Name, err))
			continue
		}
		if err := settings.validateDeletionScope(source.Data); err != nil {
			errs = append(errs, fmt.Errorf("validate extension settings file %s: %w", source.Name, err))
			continue
		}
		parsed = append(parsed, parsedSettingsSource{Name: source.Name, Settings: *settings})
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return parsed, nil
}

// A null path must never widen a nested removal to the entire key. Empty
// or null selectors on clear are also distinct from omitted selectors
func (settings Settings) validateDeletionScope(data []byte) error {
	if !slices.ContainsFunc(settings.Operations, func(op Operation) bool {
		return op.Operation == OperationClear || op.Operation == OperationRemove
	}) {
		return nil
	}
	var selectors struct {
		Operations []struct {
			Key  jsontext.Value `json:"key"`
			Path jsontext.Value `json:"path"`
		} `json:"operations"`
	}
	if err := json.Unmarshal(data, &selectors); err != nil {
		return err
	}
	for i, op := range settings.Operations {
		fields := selectors.Operations[i]
		switch op.Operation {
		case OperationClear:
			if len(fields.Key) != 0 || len(fields.Path) != 0 {
				return fmt.Errorf("operations[%d] clear must not specify key or path", i)
			}
		case OperationRemove:
			if fields.Path.Kind() == 'n' {
				return fmt.Errorf("operations[%d] remove path must be a string when present", i)
			}
		}
	}
	return nil
}

func (settings Settings) validate() error {
	var errs []error
	if settings.SchemaVersion != extensionSettingsSchemaVersion {
		errs = append(errs, fmt.Errorf(
			"schema_version must be %d when present, got %d",
			extensionSettingsSchemaVersion,
			settings.SchemaVersion,
		))
	}
	for _, group := range settings.entryGroups() {
		for index, entry := range group.entries {
			errs = append(errs, validateStorageEntry(
				group.name,
				index,
				entry,
				group.operation == OperationAppend,
			))
		}
	}
	for index, operation := range settings.Operations {
		errs = append(errs, operation.validate(index))
	}
	for index, input := range settings.Inputs {
		errs = append(errs, input.validate(index))
	}
	return errors.Join(errs...)
}

func (settings Settings) entryGroups() []extensionStorageEntryGroup {
	return []extensionStorageEntryGroup{
		{"local", AreaLocal, OperationSet, settings.Local},
		{"sync", AreaSync, OperationSet, settings.Sync},
		{"local_append", AreaLocal, OperationAppend, settings.LocalAppend},
		{"sync_append", AreaSync, OperationAppend, settings.SyncAppend},
	}
}

func validateStorageEntry(
	group string,
	index int,
	entry Entry,
	appendValues bool,
) error {
	var errs []error
	if !extensions.ValidExtensionID(entry.ID) {
		errs = append(errs, fmt.Errorf("%s[%d].id is not a valid extension ID", group, index))
	}
	if entry.Values == nil {
		errs = append(errs, fmt.Errorf("%s[%d].values is required", group, index))
	}
	for _, key := range slices.Sorted(maps.Keys(entry.Values)) {
		value := entry.Values[key]
		if key == "" {
			errs = append(errs, fmt.Errorf("%s[%d].values contains an empty key", group, index))
		}
		if appendValues {
			if _, ok := value.([]any); !ok {
				errs = append(errs, fmt.Errorf(
					"%s[%d].values[%q] must be an array",
					group,
					index,
					key,
				))
			}
		}
	}
	return errors.Join(errs...)
}

func (operation Operation) validate(index int) error {
	prefix := fmt.Sprintf("operations[%d]", index)
	errs := []error{validateStorageMutationTarget(
		prefix,
		operation.ID,
		operation.Area,
		operation.Encoding,
	)}
	kind := operation.Operation.normalized()
	spec, valid := operationSpecs[kind]
	switch {
	case !valid:
		errs = append(errs, fmt.Errorf("%s.operation must be %s", prefix, extensionStorageOperationChoices))
	case !spec.requiresKey:
		if operation.Key != "" || operation.Path != "" || len(operation.Value) != 0 {
			errs = append(errs, fmt.Errorf("%s %s must not specify key, path, or value", prefix, kind))
		}
	default:
		if operation.Key == "" {
			errs = append(errs, fmt.Errorf("%s.key is required", prefix))
		}
		if spec.requiresValue {
			errs = append(errs, operation.validateValue(prefix, kind))
		} else if len(operation.Value) != 0 {
			errs = append(errs, fmt.Errorf("%s %s must not specify value", prefix, kind))
		}
	}
	return errors.Join(errs...)
}

func (operation Operation) validateValue(prefix string, kind OperationKind) error {
	if len(operation.Value) == 0 {
		return fmt.Errorf("%s.value is required", prefix)
	}
	value, err := rawJSONValue(operation.Value)
	if err != nil {
		return fmt.Errorf("%s.value: %w", prefix, err)
	}
	return validateMutationValue(prefix, kind, value)
}

func (input InputBinding) validate(index int) error {
	prefix := fmt.Sprintf("inputs[%d]", index)
	errs := []error{validateStorageMutationTarget(
		prefix,
		input.ID,
		input.Area,
		input.Encoding,
	)}
	if input.Name == "" {
		errs = append(errs, fmt.Errorf("%s.name is required", prefix))
	}
	if input.Key == "" {
		errs = append(errs, fmt.Errorf("%s.key is required", prefix))
	}
	if !input.Operation.normalized().validForInput() {
		errs = append(errs, fmt.Errorf(
			"%s.operation must be %s",
			prefix,
			extensionStorageInputOpChoices,
		))
	}
	return errors.Join(errs...)
}

func validateStorageMutationTarget(
	prefix,
	id string,
	area Area,
	encoding Encoding,
) error {
	var errs []error
	if !extensions.ValidExtensionID(id) {
		errs = append(errs, fmt.Errorf("%s.id is not a valid extension ID", prefix))
	}
	if !area.valid() {
		errs = append(errs, fmt.Errorf(
			"%s.area must be %s",
			prefix,
			extensionStorageAreaChoices,
		))
	}
	if !encoding.normalized().valid() {
		errs = append(errs, fmt.Errorf(
			"%s.encoding must be %s",
			prefix,
			extensionStorageEncodingChoices,
		))
	}
	return errors.Join(errs...)
}

func validateMutationValue(
	prefix string,
	operation OperationKind,
	value any,
) error {
	switch operation {
	case OperationSet,
		OperationRemove,
		OperationClear:
	case OperationMerge:
		if _, ok := value.(map[string]any); !ok {
			return fmt.Errorf("%s.value must be an object for merge", prefix)
		}
	case OperationAppend:
		if _, ok := value.([]any); !ok {
			return fmt.Errorf("%s.value must be an array for append", prefix)
		}
	}
	return nil
}

func (area Area) valid() bool {
	return area == AreaLocal || area == AreaSync
}

func (encoding Encoding) normalized() Encoding {
	return cmp.Or(encoding, EncodingJSON)
}

func (encoding Encoding) valid() bool {
	return encoding == EncodingJSON || encoding == EncodingLZStringURI
}

func (operation OperationKind) normalized() OperationKind {
	return cmp.Or(operation, OperationSet)
}

func (operation OperationKind) validForInput() bool {
	return operationSpecs[operation].allowedInput
}
