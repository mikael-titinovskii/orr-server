// Small pure formatters shared by the pages. The house rule they encode: a
// value that is missing (null, undefined, NaN, or zero for a count) renders as
// an empty string — never "0", "-" or "—" — so a blank cell reads as "not
// measured" rather than "measured as zero".

/** A dollar amount with a fixed number of decimals. */
export function usd(value: number, digits = 2): string {
  return `$${value.toFixed(digits)}`;
}

/** Thousands-grouped integer, e.g. 12345 -> "12,345". */
export function group(value: number): string {
  return value.toLocaleString("en-US");
}

/** Compact token count in millions (the unit DaySpend.tokens uses):
 *  950 -> "950m", 1234 -> "1.2b". */
export function compactTokens(millions: number): string {
  if (millions >= 1000) return `${(millions / 1000).toFixed(1).replace(/\.0$/, "")}b`;
  return `${Math.round(millions)}m`;
}

/** HH:MM:SS in 24-hour time, for an epoch-ms number or an RFC3339 string. Blank
 *  for a missing or unparseable value. */
export function clockTime(value: number | string | null | undefined): string {
  if (value === null || value === undefined || value === "") return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  const pad = (part: number) => String(part).padStart(2, "0");
  return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}

/** A short duration: "812ms" under a second, "1.2s" above. Blank for a missing
 *  value. */
export function duration(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || ms === 0 || Number.isNaN(ms)) return "";
  return ms < 1000 ? `${ms}ms` : `${(ms / 1000).toFixed(1)}s`;
}

/** An integer percent with a trailing sign. Blank for a missing value. */
export function percent(value: number | null | undefined): string {
  if (value === null || value === undefined || value === 0 || Number.isNaN(value)) return "";
  return `${Math.round(value)}%`;
}

/** A string cell renders blank rather than a placeholder when it is empty. */
export function blankIfEmpty(value: string | null | undefined): string {
  return value ?? "";
}

/** A numeric cell renders blank rather than "0" when it is missing or zero;
 *  otherwise the caller's formatter runs. */
export function blankZero(
  value: number | null | undefined,
  format: (value: number) => string = group,
): string {
  if (value === null || value === undefined || value === 0 || Number.isNaN(value)) return "";
  return format(value);
}
