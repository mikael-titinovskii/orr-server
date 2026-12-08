import { describe, expect, it } from "vitest";

import {
  blankIfEmpty,
  blankZero,
  compactTokens,
  duration,
  group,
  percent,
  usd,
} from "./format";

describe("usd", () => {
  it("formats with a fixed number of decimals", () => {
    expect(usd(1.5)).toBe("$1.50");
    expect(usd(1.5, 1)).toBe("$1.5");
    expect(usd(0)).toBe("$0.00");
  });
});

describe("group", () => {
  it("groups thousands", () => {
    expect(group(12345)).toBe("12,345");
    expect(group(12)).toBe("12");
  });
});

describe("compactTokens", () => {
  it("formats millions, switching to billions at 1000", () => {
    expect(compactTokens(950)).toBe("950m");
    expect(compactTokens(1000)).toBe("1b");
    expect(compactTokens(1234)).toBe("1.2b");
  });
});

describe("duration", () => {
  it("is blank for missing/zero and shortens above a second", () => {
    expect(duration(0)).toBe("");
    expect(duration(null)).toBe("");
    expect(duration(undefined)).toBe("");
    expect(duration(500)).toBe("500ms");
    expect(duration(1200)).toBe("1.2s");
  });
});

describe("percent", () => {
  it("is blank for missing/zero, else an integer with a sign", () => {
    expect(percent(0)).toBe("");
    expect(percent(null)).toBe("");
    expect(percent(50)).toBe("50%");
    expect(percent(12.6)).toBe("13%");
  });
});

describe("blank helpers", () => {
  it("render missing/zero as blank and real values through", () => {
    expect(blankIfEmpty(undefined)).toBe("");
    expect(blankIfEmpty("x")).toBe("x");
    expect(blankZero(0)).toBe("");
    expect(blankZero(null)).toBe("");
    expect(blankZero(5)).toBe("5");
    expect(blankZero(5, (v) => `#${v}`)).toBe("#5");
  });
});
