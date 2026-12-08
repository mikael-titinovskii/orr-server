import { describe, expect, it } from "vitest";

import type { LogRecord } from "../../api/types";
import { COLUMNS, rowKey } from "./columns";

const base: LogRecord = {
  date: "2026-12-04 W49",
  time: "09:00:00",
  ts: "2026-12-04T09:00:00Z",
  key: "a",
  model: "a/one",
  provider: "p",
  status: 200,
};

// The log's timestamp is second-precision, so a page can hold several rows that
// share it. Duplicate React keys made the table grow on every Prev/Next; the row
// key has to distinguish those rows.
describe("rowKey", () => {
  it("distinguishes rows that share a timestamp", () => {
    expect(rowKey({ ...base, key: "b" }, 0)).not.toBe(rowKey(base, 0));
    expect(rowKey(base, 0)).not.toBe(rowKey(base, 1));
  });
});

// The API sends the request's raw tokens-per-second float; the cell reads as a
// whole rate, so 517.083 must not print its decimals.
describe("Tp column", () => {
  const tp = COLUMNS.find((c) => c.id === "tp");
  if (!tp) throw new Error("tp column is missing");

  it("rounds the rate to whole tokens per second", () => {
    expect(tp.value({ ...base, tp: 517.083 })).toBe("517");
  });

  it("stays blank when the request has no measured rate", () => {
    expect(tp.value(base)).toBe("");
  });
});
