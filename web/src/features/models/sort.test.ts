import { describe, expect, it } from "vitest";

import type { ModelCatalogRow } from "../../api/types";
import { nextSort, sortModels, trendDelta } from "./sort";

function row(id: string, extra: Partial<ModelCatalogRow> = {}): ModelCatalogRow {
  return {
    id,
    name: extra.name ?? id,
    providers: extra.providers ?? null,
    providerHistory: extra.providerHistory ?? [],
    created: extra.created ?? null,
    tokens: extra.tokens ?? null,
    tokenShare: extra.tokenShare ?? null,
    rank: extra.rank ?? null,
    rankChange7d: extra.rankChange7d ?? null,
    rankChange30d: extra.rankChange30d ?? null,
  };
}

describe("nextSort", () => {
  it("starts a new numeric column descending", () => {
    expect(nextSort({ key: "name", dir: "asc" }, "share")).toEqual({ key: "share", dir: "desc" });
  });

  it("flips the active column", () => {
    expect(nextSort({ key: "providers", dir: "desc" }, "providers")).toEqual({ key: "providers", dir: "asc" });
  });

  it("starts the name column ascending", () => {
    expect(nextSort({ key: "providers", dir: "desc" }, "name")).toEqual({ key: "name", dir: "asc" });
  });

  it("starts the rank column ascending, best first", () => {
    expect(nextSort({ key: "providers", dir: "desc" }, "rank")).toEqual({ key: "rank", dir: "asc" });
  });
});

describe("trendDelta", () => {
  it("is the window's last count minus its first", () => {
    const model = row("a/one", {
      providerHistory: [
        { day: "2026-12-01", providers: 4 },
        { day: "2026-12-02", providers: 7 },
      ],
    });
    expect(trendDelta(model)).toBe(3);
  });

  it("is negative when providers are lost", () => {
    const model = row("a/one", {
      providerHistory: [
        { day: "2026-12-01", providers: 9 },
        { day: "2026-12-02", providers: 6 },
      ],
    });
    expect(trendDelta(model)).toBe(-3);
  });

  it("has nothing until two days are known", () => {
    expect(trendDelta(row("a/one", { providerHistory: [{ day: "2026-12-01", providers: 4 }] }))).toBeNull();
  });
});

describe("sortModels", () => {
  const rows = [
    row("a/one", { providers: 2, providerHistory: [{ day: "d1", providers: 2 }, { day: "d2", providers: 2 }] }),
    row("b/two", { providers: null }),
    row("c/three", {
      providers: 9,
      providerHistory: [
        { day: "d1", providers: 4 },
        { day: "d2", providers: 9 },
      ],
    }),
  ];

  it("sorts by provider count descending by default", () => {
    expect(sortModels(rows, { key: "providers", dir: "desc" }).map((r) => r.id)).toEqual([
      "c/three",
      "a/one",
      "b/two",
    ]);
  });

  it("keeps blanks last when the direction flips", () => {
    expect(sortModels(rows, { key: "providers", dir: "asc" }).map((r) => r.id)).toEqual([
      "a/one",
      "c/three",
      "b/two",
    ]);
  });

  it("sorts by the provider trend", () => {
    expect(sortModels(rows, { key: "trend", dir: "desc" }).map((r) => r.id)).toEqual([
      "c/three",
      "a/one",
      "b/two",
    ]);
  });

  it("sorts rank best first and keeps unranked rows last", () => {
    const ranked = [row("a/one", { rank: 4 }), row("b/two"), row("c/three", { rank: 1 })];
    expect(sortModels(ranked, { key: "rank", dir: "asc" }).map((r) => r.id)).toEqual([
      "c/three",
      "a/one",
      "b/two",
    ]);
  });

  it("sorts by the seven-day rank change, biggest climb first", () => {
    const moved = [
      row("a/one", { rankChange7d: -3 }),
      row("b/two"),
      row("c/three", { rankChange7d: 2 }),
    ];
    expect(sortModels(moved, { key: "rankChange7d", dir: "desc" }).map((r) => r.id)).toEqual([
      "c/three",
      "a/one",
      "b/two",
    ]);
  });

  it("does not mutate the input", () => {
    sortModels(rows, { key: "providers", dir: "asc" });
    expect(rows.map((r) => r.id)).toEqual(["a/one", "b/two", "c/three"]);
  });
});
