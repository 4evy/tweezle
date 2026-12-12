"use strict";
// Keep request handlers installed before the browser dispatches IDB events
function requestResult(request) {
  const { promise, resolve, reject } = Promise.withResolvers();
  request.onsuccess = () => resolve(request.result);
  request.onerror = () => reject(request.error);
  request.addEventListener(
    "blocked",
    () => reject(new Error("IndexedDB operation blocked")),
    { once: true },
  );
  return promise;
}
function applyStoreSchema(db, upgrade, settings) {
  if (settings.delete) {
    if (db.objectStoreNames.contains(settings.name))
      db.deleteObjectStore(settings.name);
    return;
  }
  const store = db.objectStoreNames.contains(settings.name)
    ? upgrade.objectStore(settings.name)
    : db.createObjectStore(settings.name, {
        keyPath: settings.key_path ?? null,
        autoIncrement: settings.auto_increment ?? false,
      });
  for (const index of settings.indexes ?? []) {
    if (!store.indexNames.contains(index.name)) {
      store.createIndex(index.name, index.key_path, {
        unique: index.unique ?? false,
        multiEntry: index.multi_entry ?? false,
      });
    }
  }
}
async function applyDatabase(settings) {
  const request = settings.version
    ? indexedDB.open(settings.name, settings.version)
    : indexedDB.open(settings.name);
  const stores = settings.stores ?? [];
  let upgraded = false;
  let upgradeError;
  request.onupgradeneeded = () => {
    const upgrade = request.transaction;
    if (!upgrade) throw new Error("Missing IndexedDB upgrade transaction");
    try {
      for (const store of stores)
        applyStoreSchema(request.result, upgrade, store);
      applyRecords(upgrade, stores);
      upgraded = true;
    } catch (error) {
      upgradeError = error;
      upgrade.abort();
    }
  };
  const db = await requestResult(request).catch((error) => {
    throw upgradeError ?? error;
  });
  try {
    if (!upgraded) await updateStores(db, stores);
  } finally {
    db.close();
  }
}
function validateStoreSchema(store, settings) {
  if (
    settings.key_path !== undefined &&
    JSON.stringify(store.keyPath) !== JSON.stringify(settings.key_path)
  ) {
    throw new Error(`Existing store ${settings.name} has a different key path`);
  }
  if (settings.auto_increment && !store.autoIncrement) {
    throw new Error(`Existing store ${settings.name} does not auto-increment`);
  }
  for (const index of settings.indexes ?? []) {
    if (!store.indexNames.contains(index.name)) {
      throw new Error(
        `Creating index ${index.name} requires a higher database version`,
      );
    }
    const existing = store.index(index.name);
    if (
      JSON.stringify(existing.keyPath) !== JSON.stringify(index.key_path) ||
      existing.unique !== (index.unique ?? false) ||
      existing.multiEntry !== (index.multi_entry ?? false)
    ) {
      throw new Error(`Existing index ${index.name} has a different schema`);
    }
  }
}
// Keep schema changes and their records in the same upgrade transaction.
// Without an upgrade, use one transaction across all selected stores
async function updateStores(db, stores) {
  const names = [];
  for (const settings of stores) {
    const exists = db.objectStoreNames.contains(settings.name);
    if (settings.delete ? exists : !exists) {
      const action = settings.delete ? "Deleting" : "Creating";
      throw new Error(
        `${action} store ${settings.name} requires a higher database version`,
      );
    }
    if (!settings.delete) names.push(settings.name);
  }
  if (names.length === 0) return;
  const tx = db.transaction(names, "readwrite");
  const { promise: complete, resolve, reject } = Promise.withResolvers();
  tx.oncomplete = () => resolve();
  tx.onabort = () =>
    reject(tx.error ?? new Error("IndexedDB transaction aborted"));
  try {
    applyRecords(tx, stores);
  } catch (error) {
    tx.abort();
    await complete.catch(() => {});
    throw error;
  }
  await complete;
}
function applyRecords(tx, stores) {
  for (const settings of stores) {
    if (settings.delete) continue;
    const store = tx.objectStore(settings.name);
    validateStoreSchema(store, settings);
    if (settings.clear) store.clear();
    for (const record of settings.records ?? []) {
      if (record.delete) {
        if (record.key === undefined)
          throw new Error("Deleting a record requires a key");
        store.delete(record.key);
      } else if (record.key === undefined) {
        if (store.keyPath === null && !store.autoIncrement)
          throw new Error(
            `Store ${settings.name} requires an explicit record key`,
          );
        store.put(record.value);
      } else {
        if (store.keyPath !== null)
          throw new Error(`Store ${settings.name} uses inline keys`);
        store.put(record.value, record.key);
      }
    }
  }
}
// Native transactions preserve key encodings, indexes, and structured clone
// values without depending on either engine's private on-disk representation
// https://github.com/mozilla-firefox/firefox/tree/main/dom/indexedDB
// https://github.com/chromium/chromium/tree/main/content/browser/indexed_db
async function applySite(input) {
  const site = input.site;
  if (site.clear_local_storage) localStorage.clear();
  for (const key of site.local_storage_remove ?? [])
    localStorage.removeItem(key);
  for (const [key, value] of Object.entries(site.local_storage ?? {}))
    localStorage.setItem(key, value);
  for (const database of site.indexed_db ?? []) {
    if (database.delete) {
      await requestResult(indexedDB.deleteDatabase(database.name));
      continue;
    }
    await applyDatabase(database);
  }
}
