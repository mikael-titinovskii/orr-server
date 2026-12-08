import { describe, expect, it } from "vitest";

import { flagFor, flagSummary } from "./flags";

describe("flagFor", () => {
  it("turns a two-letter code into its flag", () => {
    expect(flagFor("US")).toBe("\u{1F1FA}\u{1F1F8}");
    expect(flagFor("gb")).toBe("\u{1F1EC}\u{1F1E7}");
  });

  it("keeps a value that is not a country code readable", () => {
    expect(flagFor("")).toBe("");
    expect(flagFor("global")).toBe("GLOBAL");
    expect(flagFor("USA")).toBe("USA");
  });
});

describe("flagSummary", () => {
  it("shows up to three flags and counts the rest", () => {
    expect(flagSummary(["US", "DE"])).toEqual({
      flags: "\u{1F1FA}\u{1F1F8}\u{1F1E9}\u{1F1EA}",
      more: 0,
    });
    expect(flagSummary(["US", "DE", "JP", "KR"])).toEqual({
      flags: "\u{1F1FA}\u{1F1F8}\u{1F1E9}\u{1F1EA}\u{1F1EF}\u{1F1F5}",
      more: 1,
    });
  });

  it("has nothing for a provider that declares no locations", () => {
    expect(flagSummary([])).toEqual({ flags: "", more: 0 });
  });
});
