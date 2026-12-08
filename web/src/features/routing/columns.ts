// The routing table's column definitions and the per-cell colour rules. Pure:
// nothing here reads React state, so the sort/filter pipeline in filters.ts and
// the view can both work from the same list without a module-level singleton.

import type { ProviderRow } from "../../api/types";
import { displayContrastScore, errorRateScore, gradientColor, qualityErrorColor, scoreFor } from "../../lib/scale";

/** Whether a column's best value is the highest or the lowest. */
export type Dir = "high" | "low";
/** A gradient column uses the red→white→green scale; an error column uses the
 *  pale→strong error scale. A text column has no scale and no range filter. */
export type Style = "gradient" | "error" | "text";
export type SortDir = "asc" | "desc";

export interface SortKey {
  id: string;
  dir: SortDir;
}

export interface Column {
  id: string;
  label: string;
  hint: string;
  dir: Dir;
  style: Style;
  get: (row: ProviderRow, dayFactor: number) => number | null | undefined;
  format: (v: number) => string;
  /** Text columns: the country codes the cell shows as emoji flags, in display
   *  order. Numeric columns leave it undefined. */
  codes?: (row: ProviderRow) => string[];
  /** Text columns: the string the sort compares. Numeric columns leave it
   *  undefined. */
  sortText?: (row: ProviderRow) => string;
}

export const COLUMNS: Column[] = [
  {
    id: "hq",
    label: "HQ",
    hint: "Country the provider declares as its headquarters in OpenRouter's provider catalog, as an emoji flag; blank when none is declared",
    dir: "high",
    style: "text",
    get: () => null,
    format: () => "",
    codes: (r) => (r.hq ? [r.hq] : []),
    sortText: (r) => r.hq,
  },
  {
    id: "dc",
    label: "DC",
    hint: "Countries the provider declares as datacenter locations in OpenRouter's provider catalog, as emoji flags; blank when none are declared. Provider-level metadata, not a per-request destination",
    dir: "high",
    style: "text",
    get: () => null,
    format: () => "",
    codes: (r) => r.dc,
    sortText: (r) => r.dc.join(","),
  },
  { id: "month", label: "$Mon", hint: "Projected cost over 20 working days at the chosen daily token volume", dir: "low", style: "gradient", get: (r, f) => (r.monthCost === null ? null : r.monthCost * f), format: (v) => String(Math.round(v)) },
  { id: "in", label: "In", hint: "Input price per million tokens (uncached), published by OpenRouter", dir: "low", style: "gradient", get: (r) => r.priceIn, format: (v) => v.toFixed(3) },
  { id: "out", label: "Out", hint: "Output (completion) price per million tokens, published by OpenRouter", dir: "low", style: "gradient", get: (r) => r.priceOut, format: (v) => v.toFixed(3) },
  { id: "cache", label: "Cache", hint: "Cache-read price per million tokens; blank when the provider publishes none", dir: "low", style: "gradient", get: (r) => r.priceCache, format: (v) => v.toFixed(3) },
  { id: "tp", label: "Tp", hint: "Published throughput: generation tokens per second (P50), from OpenRouter", dir: "high", style: "gradient", get: (r) => r.tp, format: (v) => String(Math.round(v)) },
  { id: "mtp", label: "mTp", hint: "Measured throughput: P50 of orr's own client traffic (last 30 min), or a provider test run since", dir: "high", style: "gradient", get: (r) => r.mtp, format: (v) => String(Math.round(v)) },
  { id: "lat", label: "Lat", hint: "Published first-token latency (time to first token), from OpenRouter", dir: "low", style: "gradient", get: (r) => r.lat, format: (v) => String(Math.round(v)) },
  { id: "mlat", label: "mLat", hint: "Measured first-token latency: P50 of orr's own traffic (last 30 min), or a provider test run since", dir: "low", style: "gradient", get: (r) => r.mlat, format: (v) => String(Math.round(v)) },
  // GPQA and Fuzz arrive as 0–1 fractions (OpenRouter publishes them that way),
  // so scale to a percentage like the error columns.
  { id: "gpqa", label: "GPQA", hint: "Published GPQA benchmark score (rolling 32-day window)", dir: "high", style: "gradient", get: (r) => r.gpqa, format: (v) => `${(v * 100).toFixed(1)}%` },
  { id: "fuzz", label: "Fuzz", hint: "Published Tau benchmark score for agentic tool use (rolling 32-day window)", dir: "high", style: "gradient", get: (r) => r.fuzz, format: (v) => `${(v * 100).toFixed(1)}%` },
  { id: "tool", label: "Tool", hint: "OpenRouter's one-week average tool-call error rate; zero is blank", dir: "low", style: "error", get: (r) => r.tool, format: errFormat },
  { id: "json", label: "Json", hint: "OpenRouter's one-week average JSON error rate; zero is blank", dir: "low", style: "error", get: (r) => r.json, format: errFormat },
  { id: "mapi", label: "mApi", hint: "API error rate orr observed for this provider (last 30 min); zero is blank", dir: "low", style: "error", get: (r) => r.mApi, format: errFormat },
  { id: "mtool", label: "mTool", hint: "Tool-call error rate orr observed (last 30 min); zero is blank", dir: "low", style: "error", get: (r) => r.mTool, format: errFormat },
];

export function errFormat(v: number): string {
  return v < 0.01 ? "<0.01%" : `${v.toFixed(2)}%`;
}

/** The columns the range filter offers. A text column has no numeric domain, so
 *  it is sortable but not range-filterable. */
export const NUMERIC_COLUMNS: Column[] = COLUMNS.filter((c) => c.style !== "text");

/** A finite number, the only kind a column cell can colour or compare. */
export const isNumeric = (v: number | null | undefined): v is number =>
  typeof v === "number" && Number.isFinite(v);

/** A column's own default sort direction: errors ascend (least bad first), a
 *  "low is best" column ascends, a "high is best" column descends. */
function columnDefaultDir(column: Column): SortDir {
  if (column.style === "text") return "asc";
  if (column.style === "error") return "asc";
  return column.dir === "high" ? "desc" : "asc";
}

export function defaultDirFor(id: string): SortDir {
  if (id === "provider") return "asc";
  const column = COLUMNS.find((c) => c.id === id);
  return column ? columnDefaultDir(column) : "asc";
}

export function labelFor(id: string): string {
  if (id === "provider") return "Provider";
  return COLUMNS.find((c) => c.id === id)?.label ?? id;
}

/** The cell colour for a value, given its column's [low, high] bounds. */
export function cellColor(column: Column, value: number, [low, high]: [number, number]): string | undefined {
  if (column.style === "error") {
    if (value <= 0) return undefined;
    return qualityErrorColor(errorRateScore(value, low, high));
  }
  const best = column.dir === "high" ? high : low;
  const worst = column.dir === "high" ? low : high;
  return gradientColor(displayContrastScore(scoreFor(value, best, worst)));
}
