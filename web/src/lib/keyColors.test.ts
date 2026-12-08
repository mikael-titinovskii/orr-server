import { describe, expect, it } from "vitest";

import type { KeyInfo } from "../api/types";
import { KEY_COLORS, defaultKeyColor, keyColor } from "./keyColors";

const base: KeyInfo = { id: "abc123", short: "abc123", name: "", color: "", requests: 0, spend: 0 };

describe("keyColor", () => {
  it("gives an uncoloured key a stable default from the palette", () => {
    expect(defaultKeyColor(base.id)).toBe(defaultKeyColor(base.id));
    expect(KEY_COLORS).toContain(defaultKeyColor(base.id));
  });

  it("keeps a stored palette name and ignores one it cannot render", () => {
    expect(keyColor({ ...base, color: "amber" })).toBe("amber");
    expect(keyColor({ ...base, color: "orange" })).toBe(defaultKeyColor(base.id));
  });
});
