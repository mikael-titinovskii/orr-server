import type { GuardAllow } from "../../api/types";

export const PAGE_SIZES = [10, 25, 50] as const;

export type GuardAction = "all" | "blocked" | "observed" | "unavailable";
export type GuardPhase = "all" | "input" | "tool_result" | "output";

export const ACTION_OPTIONS: { value: GuardAction; label: string }[] = [
  { value: "all", label: "All" },
  { value: "blocked", label: "Blocked" },
  { value: "observed", label: "Observed" },
  { value: "unavailable", label: "Unavailable" },
];

export const PHASE_OPTIONS: { value: GuardPhase; label: string }[] = [
  { value: "all", label: "All surfaces" },
  { value: "input", label: "Prompt" },
  { value: "tool_result", label: "Tool result" },
  { value: "output", label: "Answer" },
];

const PHASE_LABELS: Record<string, string> = {
  input: "Prompt",
  tool_result: "Tool result",
  output: "Answer",
};

export const ACTION_HINTS: Record<string, string> = {
  blocked: "Blocked — the request failed with 403",
  observed: "Observed — the answer was delivered and flagged",
  unavailable: "Unavailable — the check could not answer",
};

export function phaseLabel(phase: string): string {
  return PHASE_LABELS[phase] ?? phase;
}

export function actionTone(action: string): string {
  if (action === "blocked") return "text-danger";
  if (action === "observed") return "text-warn";
  return "text-muted";
}

/** The invisible characters a judged sample can still carry, written as their
 *  escape text. The engine strips them before matching, so one in a sample is
 *  evidence around a verdict, not the trigger; it renders as nothing, which is
 *  why it cannot be checked by eye. */
const INVISIBLE_ESCAPES: Record<string, string> = {
  "\u200B": "\\u200b",
  "\u200C": "\\u200c",
  "\u200D": "\\u200d",
  "\u2060": "\\u2060",
  "\uFEFF": "\\ufeff",
};

export function revealInvisible(text: string): string {
  return text.replace(/[\u200B-\u200D\u2060\uFEFF]/g, (char) => INVISIBLE_ESCAPES[char] ?? char);
}

/** How long a window has left, as a coarse "12m" / "45s" / "expired". */
export function untilText(until: string): string {
  const left = new Date(until).getTime() - Date.now();
  if (Number.isNaN(left) || left <= 0) return "expired";
  if (left < 60_000) return `${Math.round(left / 1000)}s`;
  return `${Math.round(left / 60_000)}m`;
}

/** The verdict's local time as MM-DD HH:MM:SS, with the full timestamp in the
 *  hover text — the retained window spans days, so the clock alone is not
 *  enough to place a row. */
export function verdictStamp(value: string): { text: string; title: string } {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return { text: "", title: "" };
  const pad = (part: number) => String(part).padStart(2, "0");
  return {
    text: `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`,
    title: date.toLocaleString(),
  };
}

export function allowScope(allow: GuardAllow): string {
  if (!allow.key) return "All keys";
  return allow.id ? `One infraction · ${allow.id}` : "Whole key";
}

/** The open window covering one infraction, if it has not run out yet. The
 *  server drops expired windows on read, but a poll can land just after one
 *  expired, so the time is checked again here. */
export function infractionWindow(
  allows: GuardAllow[],
  id: string | undefined,
  key: string,
): GuardAllow | null {
  if (!id) return null;
  const now = Date.now();
  return (
    allows.find(
      (allow) => allow.id === id && (allow.key ?? "") === key && new Date(allow.until).getTime() > now,
    ) ?? null
  );
}

/** The open window covering every infraction on the key, if any. */
export function keyWindow(allows: GuardAllow[], key: string): GuardAllow | null {
  const now = Date.now();
  return (
    allows.find((allow) => !allow.id && (allow.key ?? "") === key && new Date(allow.until).getTime() > now) ??
    null
  );
}
