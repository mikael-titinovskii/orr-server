// Month arithmetic for the Expenses view, lifted out of the page so more than
// one surface can share it. Pure functions only: the input is the day history
// the expenses endpoint returns (chronological, oldest first).

import type { DaySpend } from "../api/types";

export interface MonthStats {
  cost: number;
  tokens: number;
  medCost: number;
  medTokens: number;
  days: number;
}

const MONTH_NAMES = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

/** The YYYY-MM month a YYYY-MM-DD day belongs to. */
export function monthKey(day: string): string {
  return day.slice(0, 7);
}

/** The month `delta` months away from a YYYY-MM key. */
export function shiftMonth(key: string, delta: number): string {
  const [year, month] = key.split("-").map(Number);
  const index = year * 12 + (month - 1) + delta;
  return `${Math.floor(index / 12)}-${String((index % 12) + 1).padStart(2, "0")}`;
}

/** Median of a list; 0 for an empty one. */
export function median(values: number[]): number {
  if (values.length === 0) return 0;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 === 0 ? (sorted[mid - 1] + sorted[mid]) / 2 : sorted[mid];
}

/** Totals and daily medians for the days inside one YYYY-MM month. */
export function summarize(days: DaySpend[], key: string): MonthStats {
  const inMonth = days.filter((d) => monthKey(d.day) === key);
  const costs = inMonth.map((d) => d.cost);
  const tokens = inMonth.map((d) => d.tokens);
  return {
    cost: costs.reduce((a, b) => a + b, 0),
    tokens: tokens.reduce((a, b) => a + b, 0),
    medCost: median(costs),
    medTokens: median(tokens),
    days: inMonth.length,
  };
}

/** Calendar length of a YYYY-MM month. */
export function daysInMonth(key: string): number {
  const [year, month] = key.split("-").map(Number);
  return new Date(year, month, 0).getDate();
}

/** "Jan 05" for a YYYY-MM-DD day. */
export function dayLabel(day: string): string {
  if (!day) return "";
  const [, month, date] = day.split("-");
  return `${MONTH_NAMES[Number(month) - 1]} ${date}`;
}

/** Label for a day-of-month (1-based) inside a YYYY-MM month key. */
export function dayOfMonthLabel(monthKeyValue: string, day: number): string {
  return `${MONTH_NAMES[Number(monthKeyValue.slice(5, 7)) - 1]} ${String(day).padStart(2, "0")}`;
}
