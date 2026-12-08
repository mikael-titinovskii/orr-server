// The routing table's sort choice, kept between visits. It is a browser
// preference rather than server state, stored per key so each key's table opens
// on the order that key was last sorted by.

import { COLUMNS, type SortKey } from "./columns";

/** The order a table opens on when its key has no stored choice: projected
 *  monthly cost, cheapest first. A fresh array so callers cannot alias it. */
export function defaultSort(): SortKey[] {
  return [{ id: "month", dir: "asc" }];
}

const STORAGE_PREFIX = "orr.routing.sort.";

/** Whether `id` names a column the table can sort by. */
function sortable(id: string): boolean {
  return id === "provider" || COLUMNS.some((c) => c.id === id);
}

/** The sort list a stored value describes, or null when it describes none.
 *  Malformed structure is rejected whole, but a column the table no longer has
 *  (or a duplicate) is dropped, so a removed column does not cost the rest of
 *  the order. */
export function parseSort(raw: string | null): SortKey[] | null {
  if (raw === null) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return null;
  }
  if (!Array.isArray(parsed)) return null;
  const keys: SortKey[] = [];
  for (const entry of parsed) {
    if (typeof entry !== "object" || entry === null) return null;
    const { id, dir } = entry as { id?: unknown; dir?: unknown };
    if (typeof id !== "string" || (dir !== "asc" && dir !== "desc")) return null;
    if (!sortable(id) || keys.some((s) => s.id === id)) continue;
    keys.push({ id, dir });
  }
  return keys.length ? keys : null;
}

/** The key's stored sort, or the default when nothing usable is saved. Storage
 *  can be disabled (private mode, policy), which only costs the preference. */
export function loadSort(keyId: string): SortKey[] {
  if (keyId === "") return defaultSort();
  try {
    return parseSort(window.localStorage.getItem(STORAGE_PREFIX + keyId)) ?? defaultSort();
  } catch {
    return defaultSort();
  }
}

/** Store the key's sort choice. A full or disabled store is not an error here:
 *  the table still sorts for this visit, it just will not remember it. */
export function saveSort(keyId: string, keys: SortKey[]): void {
  if (keyId === "") return;
  try {
    window.localStorage.setItem(STORAGE_PREFIX + keyId, JSON.stringify(keys));
  } catch {
    // Not worth surfacing — the choice still applies for this visit.
  }
}
