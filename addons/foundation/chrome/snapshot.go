package chromium

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/4evy/tweezle/addons/foundation/chrome/extensions"
	"github.com/4evy/tweezle/internal/profilestage"
)

const extensionStageProfile = "Default"

func extensionIndexedDBPaths(id string) (levelDB, blob, sqlite string) {
	return indexedDBPaths("chrome-extension_" + id + "_0")
}

func indexedDBPaths(origin string) (levelDB, blob, sqlite string) {
	// SQLite uses the bare serialized origin directory, including sidecars
	// https://chromium.googlesource.com/chromium/src/+/main/content/browser/indexed_db/file_path_util.cc
	return filepath.Join("IndexedDB", origin+".indexeddb.leveldb"),
		filepath.Join("IndexedDB", origin+".indexeddb.blob"),
		filepath.Join("IndexedDB", origin)
}

type indexedDBBackend uint8

const (
	indexedDBLevelDB indexedDBBackend = 1 << iota
	indexedDBSQLite
)

// A profile can have different backends for different origins, but Chromium
// can discard one if both exist for the same origin. Blobs belong to LevelDB
func indexedDBStore(profile, origin string) (indexedDBBackend, error) {
	level, blob, sqlite := indexedDBPaths(origin)
	var backend indexedDBBackend
	for _, name := range []string{level, blob, sqlite} {
		path := filepath.Join(profile, name)
		files, err := os.ReadDir(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return 0, err
		}
		if len(files) == 0 {
			continue
		}
		switch name {
		case level:
			current, err := os.ReadFile(filepath.Join(path, "CURRENT"))
			manifest := strings.TrimSuffix(string(current), "\n")
			if err != nil || !strings.HasPrefix(manifest, "MANIFEST-") || filepath.Base(manifest) != manifest {
				return 0, fmt.Errorf("incomplete IndexedDB LevelDB store %s: missing or invalid CURRENT", name)
			}
			info, err := os.Lstat(filepath.Join(path, manifest))
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				return 0, fmt.Errorf("incomplete IndexedDB LevelDB store %s: missing or invalid manifest", name)
			}
			backend = indexedDBLevelDB
		case blob:
			if backend != indexedDBLevelDB {
				return 0, fmt.Errorf("IndexedDB blobs for %s have no matching LevelDB store", origin)
			}
		case sqlite:
			if backend != 0 {
				return 0, fmt.Errorf("%s has both SQLite and LevelDB IndexedDB stores; refusing to discard either", origin)
			}
			backend = indexedDBSQLite
		}
	}
	return backend, nil
}

func extensionIndexedDBBackend(profile, id string) (indexedDBBackend, error) {
	if !extensions.ValidExtensionID(id) {
		return 0, fmt.Errorf("invalid extension ID %q", id)
	}
	return indexedDBStore(profile, "chrome-extension_"+id+"_0")
}

type extensionStorageStage struct {
	stage   *profilestage.Stage
	id      string
	backend indexedDBBackend
	profile string
	root    string
	paths   []string
}

// ExtensionStoragePaths lists only the persistent stores for this extension
func ExtensionStoragePaths(id string) []string {
	levelDB, blob, sqlite := extensionIndexedDBPaths(id)
	return []string{
		filepath.Join("Local Extension Settings", id),
		filepath.Join("Sync Extension Settings", id),
		levelDB, blob, sqlite,
	}
}

func stageExtensionStorage(profile, id string) (*extensionStorageStage, error) {
	if !extensions.ValidExtensionID(id) {
		return nil, fmt.Errorf("invalid extension ID %q", id)
	}
	if err := EnsureProfileNotRunning(profile); err != nil {
		return nil, err
	}
	stage := &extensionStorageStage{id: id, profile: profile, paths: ExtensionStoragePaths(id)}
	snapshot, err := profilestage.NewDirectoryStores(profile, stage.paths, extensionStageProfile)
	if err != nil {
		return nil, err
	}
	stage.backend, err = extensionIndexedDBBackend(snapshot.Directory(), id)
	if err != nil {
		snapshot.Remove()
		return nil, err
	}
	stage.stage = snapshot
	stage.root = snapshot.Root()
	return stage, nil
}

func (stage *extensionStorageStage) remove() {
	stage.stage.Remove()
}

func (stage *extensionStorageStage) commit(profile string, checks ...func(string) error) error {
	if filepath.Clean(profile) != filepath.Clean(stage.profile) {
		return fmt.Errorf("extension storage stage belongs to %s, not %s", stage.profile, profile)
	}
	after, err := extensionIndexedDBBackend(stage.stage.Directory(), stage.id)
	if err != nil {
		return err
	}
	if stage.backend != 0 && after != stage.backend {
		return errors.New("temporary browser removed or changed the extension IndexedDB backend")
	}
	return stage.stage.Commit(func() error {
		if len(checks) == 0 {
			return EnsureProfileNotRunning(profile)
		}
		for _, check := range checks {
			if check == nil {
				return errors.New("profile lock check is required")
			}
			if err := check(profile); err != nil {
				return err
			}
		}
		return nil
	})
}
