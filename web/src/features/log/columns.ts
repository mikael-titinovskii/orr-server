// The log table's columns and the per-row decoding. Pure: the view, the filters
// and the table all read from here rather than each re-deriving a cell.

import type { LogRecord } from "../../api/types";
import { blankZero, duration, group, percent } from "../../lib/format";

export type Align = "left" | "center";
export type Outcome = "all" | "error" | "flagged" | "clean";

export interface Column {
  id: string;
  label: string;
  hint: string;
  align: Align;
  value: (record: LogRecord) => string;
  /** Per-cell hover text, when the cell's own text needs decoding. */
  cellHint?: (record: LogRecord) => string;
  /** A leading swatch class, e.g. a key's colour dot; omitted for no dot. */
  swatch?: (record: LogRecord) => string;
}

const tokens = (value: number | undefined): string => blankZero(value);

const millis = (value: number | undefined): string => blankZero(value);

/** A rate is a whole tokens-per-second count; the backend's raw float (e.g.
 *  517.083) would otherwise leak three decimals into the cell. */
const rate = (value: number | undefined): string => blankZero(value, (v) => group(Math.round(v)));

function uncached(record: LogRecord): number | undefined {
  if (!record.inTok) return undefined;
  const value = record.inTok - (record.cr ?? 0);
  return value > 0 ? value : undefined;
}

function cachePercent(record: LogRecord): string {
  const read = uncached(record);
  const cached = record.inTok && record.cr ? record.cr : 0;
  if (!cached) return "";
  const share = Math.round((cached / (cached + (read ?? 0))) * 100);
  return share > 0 ? `${share}%` : "";
}

export const COLUMNS: Column[] = [
  { id: "date", label: "Date", hint: "Calendar day the proxy received the request, with its ISO week number", align: "left", value: (r) => r.date },
  { id: "time", label: "Time", hint: "When the proxy received the request", align: "left", value: (r) => r.time },
  { id: "model", label: "Model", hint: "Model requested; for a virtual alias, hover to see its base model", align: "left", value: (r) => r.model, cellHint: (r) => (r.routeModel && r.routeModel !== r.model ? `Routed to ${r.routeModel}` : "") },
  { id: "provider", label: "Provider", hint: "Endpoint the request was routed to", align: "left", value: (r) => r.provider },
  { id: "reason", label: "Reason", hint: "Reasoning effort requested for the call; blank means none was set", align: "left", value: (r) => r.reason ?? "" },
  { id: "guard", label: "Guard", hint: "Guardrail outcome: blk blocked, obs observed, n/a could not answer, skip waived", align: "left", value: (r) => r.guard ?? "", cellHint: (r) => (r.guard ? guardHint(r.guard) : "") },
  { id: "fp", label: "Infraction", hint: "Guardrail infraction id — the same verdict on the Guardrails page carries it; blank when no rail judged the request", align: "left", value: (r) => r.fp ?? "" },
  { id: "code", label: "Code", hint: "HTTP status returned to the client", align: "center", value: (r) => String(r.status) },
  { id: "duration", label: "Duration", hint: "Wall time from request to last byte", align: "center", value: (r) => duration(r.durationMs) },
  { id: "chk", label: "Chk", hint: "Guardrail check time excluding the classifier, ms", align: "center", value: (r) => millis(r.chkMs) },
  { id: "mod", label: "Mod", hint: "Guardrail classifier's own share of the check, ms", align: "center", value: (r) => millis(r.modMs) },
  { id: "in", label: "In", hint: "Prompt tokens billed", align: "center", value: (r) => tokens(r.inTok) },
  { id: "uncached", label: "Uncached", hint: "Prompt tokens not served from cache (In minus cache read)", align: "center", value: (r) => tokens(uncached(r)) },
  { id: "out", label: "Out", hint: "Completion tokens generated", align: "center", value: (r) => tokens(r.outTok) },
  { id: "think", label: "Think%", hint: "Share of output tokens spent on reasoning", align: "center", value: (r) => percent(r.think) },
  { id: "tp", label: "Tp", hint: "Output tokens per second for this request", align: "center", value: (r) => rate(r.tp) },
  { id: "lat", label: "Lat", hint: "Time to first streamed token, ms", align: "center", value: (r) => millis(r.lat) },
  { id: "cost", label: "Cost", hint: "Request cost as billed", align: "center", value: (r) => (r.cost ? `$${r.cost.toFixed(4)}` : "") },
  { id: "cr", label: "CR", hint: "Cache-read tokens", align: "center", value: (r) => tokens(r.cr) },
  { id: "cw", label: "CW", hint: "Cache-write tokens", align: "center", value: (r) => tokens(r.cw) },
  { id: "cache", label: "C%", hint: "Share of prompt tokens served from cache", align: "center", value: (r) => cachePercent(r) },
];

// Guard cells are terse by design ("blk out:hf .97"): outcome, the surface the
// check read with its rail, then the classifier's score. These decode one.
const GUARD_OUTCOMES: Record<string, string> = {
  blk: "Blocked — the verdict failed the request with 403",
  obs: "Observed — the answer was delivered and flagged",
  "n/a": "Could not answer — the check itself failed",
  skip: "Skipped — waived by an allow window",
};

const GUARD_PHASES: Record<string, string> = {
  in: "the prompt (input rails)",
  out: "the answer prefix (output rails)",
  tool: "the trailing tool results (input rails)",
};

const GUARD_RAILS: Record<string, string> = {
  hf: "Prompt Guard classifier",
};

/** Reads one guard cell into a sentence for the row's hover text. */
export function guardHint(text: string): string {
  const [outcome, target, score] = text.split(/\s+/);
  const parts: string[] = [];
  if (GUARD_OUTCOMES[outcome]) parts.push(GUARD_OUTCOMES[outcome]);
  if (target) {
    const [phase, rail] = target.split(":");
    const surface = GUARD_PHASES[phase] ?? phase;
    const by = rail && GUARD_RAILS[rail] ? ` · ${GUARD_RAILS[rail]}` : "";
    parts.push(`Read ${surface}${by}`);
  }
  if (score) parts.push(`classifier score ${score}`);
  return parts.join("\n");
}

/** A row is an error when the request failed, a warning when a guardrail
 *  flagged or could not judge an answer that was otherwise delivered. */
export function rowTone(record: LogRecord): "error" | "warn" | null {
  if (record.guard?.startsWith("blk") || record.status >= 400) return "error";
  if (record.guard) return "warn";
  return null;
}

export function matchesOutcome(record: LogRecord, outcome: Outcome): boolean {
  const tone = rowTone(record);
  if (outcome === "all") return true;
  if (outcome === "error") return tone === "error";
  if (outcome === "flagged") return tone === "warn";
  return tone === null;
}

/** Everything a free-text search reads for one request. */
export function haystack(record: LogRecord): string {
  return [record.date, record.time, record.key, record.model, record.provider, record.reason ?? "", record.guard ?? "", record.fp ?? "", String(record.status)]
    .join(" ")
    .toLowerCase();
}

/** The React key for one log row. The timestamp has second precision, so two
 *  requests can share it — within a key and, in the combined view, across keys.
 *  A duplicate key leaves stale rows behind when the page changes, growing the
 *  table on every Prev/Next; the row's position makes the key unique. The table
 *  holds no per-row state, so a row remounting when records shift is harmless. */
export function rowKey(record: LogRecord, index: number): string {
  return `${record.key}:${record.ts}:${index}`;
}
