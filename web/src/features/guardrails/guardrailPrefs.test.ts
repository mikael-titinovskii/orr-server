import { describe, expect, it } from "vitest";

import { parseAllKeys } from "./guardrailPrefs";

describe("parseAllKeys", () => {
  it("asks for the combined view only when the preference says so", () => {
    expect(parseAllKeys("1")).toBe(true);
    expect(parseAllKeys("0")).toBe(false);
    expect(parseAllKeys("true")).toBe(false);
    expect(parseAllKeys(null)).toBe(false);
  });
});
