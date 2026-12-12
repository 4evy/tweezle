package extensions

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	fileutil "github.com/4evy/tweezle/internal/file"
)

// Keep staged files and backups beside their destinations, which may be on
// different filesystems. Only verified download caches are reusable on failure
type installBatch struct {
	temporary []string
	changes   []installChange
}

type installChange struct {
	expected       externalExtensionManifest
	source, target string
	directory      bool
	backup         string
	installed      bool
}

func (batch *installBatch) cleanup() {
	for _, path := range batch.temporary {
		_ = os.RemoveAll(path)
	}
}

func (batch *installBatch) stageJSON(target string, value any, mode os.FileMode, expected externalExtensionManifest) error {
	dir, err := os.MkdirTemp(filepath.Dir(target), ".tweezle-json-")
	if err != nil {
		return err
	}
	batch.temporary = append(batch.temporary, dir)
	source := filepath.Join(dir, "new")
	if _, err := fileutil.WriteJSONIfChanged(source, value, mode); err != nil {
		return err
	}
	current, err := os.ReadFile(target)
	if err == nil {
		next, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		if bytes.Equal(current, next) {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	batch.changes = append(batch.changes, installChange{source: source, target: target, expected: expected})
	return nil
}

func (batch *installBatch) commit(ctx context.Context) (err error) {
	defer func() {
		for _, change := range slices.Backward(batch.changes) {
			if err != nil && change.installed {
				if undo := os.Rename(change.target, change.source); undo != nil {
					err = errors.Join(err, fmt.Errorf("undo install of %s (backup %s): %w", change.target, change.backup, undo))
					continue
				}
			}
			if change.backup == "" {
				continue
			}
			if err != nil {
				if undo := os.Rename(change.backup, change.target); undo != nil {
					err = errors.Join(err, fmt.Errorf("restore %s (backup retained at %s): %w", change.target, change.backup, undo))
					continue
				}
			}
			_ = os.RemoveAll(filepath.Dir(change.backup))
		}
	}()
	for i := range batch.changes {
		if err := ctx.Err(); err != nil {
			return err
		}
		change := &batch.changes[i]
		if !change.directory && filepath.Base(change.target) != filepath.Base(externalStateFile) {
			current, err := readDefinition(change.target)
			if err != nil {
				return err
			}
			if (current == nil) != (change.expected == nil) || !maps.Equal(current, change.expected) {
				return fmt.Errorf("extension definition changed during installation: %s", change.target)
			}
		}
		info, err := os.Lstat(change.target)
		if err == nil {
			if change.directory && !info.IsDir() || !change.directory && !info.Mode().IsRegular() {
				return fmt.Errorf("unexpected extension destination type: %s", change.target)
			}
			dir, err := os.MkdirTemp(filepath.Dir(change.target), ".tweezle-previous-")
			if err != nil {
				return err
			}
			backup := filepath.Join(dir, "previous")
			if err := os.Rename(change.target, backup); err != nil {
				_ = os.Remove(dir)
				return err
			}
			change.backup = backup
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if change.source != "" {
			if err := os.Rename(change.source, change.target); err != nil {
				return fmt.Errorf("install extension %s: %w", change.target, err)
			}
			change.installed = true
		}
	}
	return ctx.Err()
}

func replaceDirectory(source, target string) error {
	batch := installBatch{changes: []installChange{{source: source, target: target, directory: true}}}
	return batch.commit(context.Background())
}
