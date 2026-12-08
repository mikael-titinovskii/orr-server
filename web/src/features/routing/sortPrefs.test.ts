import { describe, expect, it } from "vitest";

import { defaultSort, parseSort } from "./sortPrefs";

describe("parseSort", () => {
  it("reads a stored multi-key order", () => {
    const raw = JSON.stringify([
      { id: "mtp", dir: "desc" },
      { id: "provider", dir: "asc" },
    ]);
    expect(parseSort(raw)).toEqual([
      { id: "mtp", dir: "desc" },
      { id: "provider", dir: "asc" },
    ]);
  });

  it("has nothing when the browser has nothing", () => {
    expect(parseSort(null)).toBeNull();
  });

  it("rejects malformed structure rather than guessing", () => {
    expect(parseSort("not json")).toBeNull();
    expect(parseSort('{"id":"month","dir":"asc"}')).toBeNull();
    expect(parseSort("[]")).toBeNull();
    expect(parseSort('[{"id":"month"}]')).toBeNull();
    expect(parseSort('[{"id":"month","dir":"up"}]')).toBeNull();
    expect(parseSort('["month"]')).toBeNull();
    expect(parseSort('[null]')).toBeNull();
  });

  it("drops a column the table no longer has and duplicates", () => {
    const raw = JSON.stringify([
      { id: "gone", dir: "asc" },
      { id: "out", dir: "desc" },
      { id: "out", dir: "asc" },
    ]);
    expect(parseSort(raw)).toEqual([{ id: "out", dir: "desc" }]);
  });

  it("has nothing when no entry survives", () => {
    expect(parseSort('[{"id":"gone","dir":"asc"}]')).toBeNull();
  });

  it("defaults to monthly cost, cheapest first", () => {
    expect(defaultSort()).toEqual([{ id: "month", dir: "asc" }]);
  });
});
