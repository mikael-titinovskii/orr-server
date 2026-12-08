// The routing table's pure sort/filter pipeline. Each entry point takes the
// column list in, so the pipeline never closes over a module-level COLUMNS and
// can be reasoned about (and reused) on its own.

import type { ProviderRow } from "../../api/types";
import { robustBounds } from "../../lib/scale";
import { isNumeric, type Column, type SortKey } from "./columns";

/** A free-text numeric bound; blank or unparseable is "unbounded". */
export function toNumber(raw: string): number | undefined {
  const t = raw.trim();
  if (!t) return undefined;
  const n = Number(t);
  return Number.isFinite(n) ? n : undefined;
}

/** A column range: blank min/max means unbounded on that side. */
export function withinRange(min: string, max: string, value: number | null | undefined): boolean {
  const lo = toNumber(min);
  const hi = toNumber(max);
  if (lo === undefined && hi === undefined) return true;
  if (!isNumeric(value)) return false;
  if (lo !== undefined && value < lo) return false;
  if (hi !== undefined && value > hi) return false;
  return true;
}

/** A compact label for an active range, e.g. "1.2–4.5", "≥ 3", "≤ 9". */
export function rangeLabel(min: string, max: string): string {
  const lo = min.trim();
  const hi = max.trim();
  if (lo && hi) return `${lo}–${hi}`;
  if (lo) return `≥ ${lo}`;
  if (hi) return `≤ ${hi}`;
  return "";
}

/** Rows that pass every column's active range. */
export function filterRows(
  rows: ProviderRow[],
  columns: Column[],
  ranges: Record<string, { min: string; max: string } | undefined>,
  dayFactor: number,
): ProviderRow[] {
  return rows.filter((row) =>
    columns.every((c) => withinRange(ranges[c.id]?.min ?? "", ranges[c.id]?.max ?? "", c.get(row, dayFactor))),
  );
}

/** Per-column 10th/90th-percentile colour bounds over the filtered rows. An
 *  error column ignores zeros, so a clean provider cannot stretch its scale. */
export function columnBounds(
  rows: ProviderRow[],
  columns: Column[],
  dayFactor: number,
): Record<string, [number, number]> {
  const map: Record<string, [number, number]> = {};
  for (const c of columns) {
    const values: number[] = [];
    for (const row of rows) {
      const v = c.get(row, dayFactor);
      if (isNumeric(v) && (c.style !== "error" || v > 0)) values.push(v);
    }
    map[c.id] = robustBounds(values);
  }
  return map;
}

/** The [min, max] of a column's reported values, for its range slider. */
export function columnDomain(rows: ProviderRow[], column: Column, dayFactor: number): [number, number] {
  const values = rows.map((row) => column.get(row, dayFactor)).filter(isNumeric);
  if (values.length === 0) return [0, 0];
  return [Math.min(...values), Math.max(...values)];
}

/** Sorts a copy of the rows by the multi-key sort list. A blank cell sorts below
 *  any reported value on its column, whichever direction the column runs. */
export function sortRows(
  rows: ProviderRow[],
  columns: Column[],
  sort: SortKey[],
  dayFactor: number,
): ProviderRow[] {
  return [...rows].sort((a, b) => {
    for (const key of sort) {
      const order = compareRows(key, columns, a, b, dayFactor);
      if (order !== 0) return order;
    }
    return 0;
  });
}

/** The order of two rows under one sort key: 0 means "tie, try the next key". */
function compareRows(
  key: SortKey,
  columns: Column[],
  a: ProviderRow,
  b: ProviderRow,
  dayFactor: number,
): number {
  if (key.id === "provider") return direction(key, a.tag.localeCompare(b.tag));
  const column = columns.find((c) => c.id === key.id);
  if (!column) return 0;
  if (column.style === "text") {
    return compareText(key, column.sortText?.(a) ?? "", column.sortText?.(b) ?? "");
  }
  const av = column.get(a, dayFactor);
  const bv = column.get(b, dayFactor);
  const aMissing = !isNumeric(av);
  const bMissing = !isNumeric(bv);
  if (aMissing && bMissing) return 0;
  if (aMissing) return 1; // blank sorts below any reported value
  if (bMissing) return -1;
  if (av === bv) return 0;
  return direction(key, av - bv);
}

/** The order of two text cells: blank sorts below any reported value, whichever
 *  direction the column runs. */
function compareText(key: SortKey, a: string, b: string): number {
  if (a === "" && b === "") return 0;
  if (a === "") return 1;
  if (b === "") return -1;
  if (a === b) return 0;
  return direction(key, a.localeCompare(b));
}

function direction(key: SortKey, order: number): number {
  return key.dir === "asc" ? order : -order;
}
