import type { ModelCatalogRow } from "../../api/types";

export type SortKey =
  | "name"
  | "providers"
  | "trend"
  | "age"
  | "rank"
  | "rankChange7d"
  | "rankChange30d"
  | "share";

export type SortDir = "asc" | "desc";

export interface Sort {
  key: SortKey;
  dir: SortDir;
}

/** Clicking a new column starts it descending (numeric columns) or ascending
 *  (name and rank, where the smallest is the best); clicking the active column
 *  flips it. */
export function nextSort(current: Sort, key: SortKey): Sort {
  if (current.key === key) return { key, dir: current.dir === "asc" ? "desc" : "asc" };
  return { key, dir: key === "name" || key === "rank" ? "asc" : "desc" };
}

/** The provider-count change across the whole trend window: last point minus
 *  first. Null until at least two days are known. */
export function trendDelta(row: ModelCatalogRow): number | null {
  if (row.providerHistory.length < 2) return null;
  return row.providerHistory[row.providerHistory.length - 1].providers - row.providerHistory[0].providers;
}

function valueFor(row: ModelCatalogRow, key: SortKey): string | number | null {
  switch (key) {
    case "name":
      return row.name || row.id;
    case "providers":
      return row.providers;
    case "trend":
      return trendDelta(row);
    case "age":
      return row.created;
    case "rank":
      return row.rank;
    case "rankChange7d":
      return row.rankChange7d;
    case "rankChange30d":
      return row.rankChange30d;
    case "share":
      return row.tokenShare;
  }
}

/** Sorts a copy of the rows, leaving blanks last in either direction: an
 *  unknown provider count is not a low one. Ties fall back to the id, so the
 *  order is stable across polls. */
export function sortModels(rows: ModelCatalogRow[], sort: Sort): ModelCatalogRow[] {
  return [...rows].sort((left, right) => {
    const a = valueFor(left, sort.key);
    const b = valueFor(right, sort.key);
    if (a === null && b === null) return left.id.localeCompare(right.id);
    if (a === null) return 1;
    if (b === null) return -1;
    const cmp = typeof a === "string" && typeof b === "string" ? a.localeCompare(b) : Number(a) - Number(b);
    if (cmp === 0) return left.id.localeCompare(right.id);
    return sort.dir === "asc" ? cmp : -cmp;
  });
}
