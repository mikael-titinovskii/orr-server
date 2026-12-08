import { describe, expect, it } from "vitest";

import {
  displayContrastScore,
  errorRateScore,
  gradientColor,
  percentile,
  qualityErrorColor,
  robustBounds,
  scoreFor,
} from "./scale";

describe("percentile", () => {
  it("interpolates linearly and clamps the fraction", () => {
    const values = [0, 10, 20, 30, 40];
    expect(percentile(values, 0)).toBe(0);
    expect(percentile(values, 0.5)).toBe(20);
    expect(percentile(values, 1)).toBe(40);
    expect(percentile(values, 0.1)).toBeCloseTo(4);
    expect(percentile([], 0.5)).toBe(0);
  });
});

describe("robustBounds", () => {
  it("returns the 10th and 90th percentiles", () => {
    const [low, high] = robustBounds([0, 10, 20, 30, 40]);
    expect(low).toBeCloseTo(4);
    expect(high).toBeCloseTo(36);
  });
});

describe("scoreFor", () => {
  it("maps best to 1, worst to 0, clamps, and treats degenerate as 1", () => {
    expect(scoreFor(10, 10, 0)).toBe(1);
    expect(scoreFor(0, 10, 0)).toBe(0);
    expect(scoreFor(5, 10, 0)).toBe(0.5);
    expect(scoreFor(20, 10, 0)).toBe(1);
    expect(scoreFor(-5, 10, 0)).toBe(0);
    expect(scoreFor(3, 3, 3)).toBe(1);
  });
});

describe("displayContrastScore", () => {
  it("is the identity at the current exponent and preserves the endpoints", () => {
    expect(displayContrastScore(0.3)).toBe(0.3);
    expect(displayContrastScore(0)).toBe(0);
    expect(displayContrastScore(1)).toBe(1);
  });
});

describe("gradientColor", () => {
  it("uses the peak blue for the best 5% and the endpoint shades elsewhere", () => {
    expect(gradientColor(0.95)).toBe("#5fd7ff");
    expect(gradientColor(1)).toBe("#5fd7ff");
    expect(gradientColor(0)).toBe("#ff5f5f");
    expect(gradientColor(0.5)).toBe("#ffffff");
  });
});

describe("qualityErrorColor", () => {
  it("goes from pale to strong red", () => {
    expect(qualityErrorColor(0)).toBe("#ffd7d7");
    expect(qualityErrorColor(1)).toBe("#ff5f5f");
    expect(qualityErrorColor(5)).toBe("#ff5f5f");
  });
});

describe("errorRateScore", () => {
  it("maps a higher rate to 1 and a degenerate range to 1", () => {
    expect(errorRateScore(0.2, 0, 0.4)).toBe(0.5);
    expect(errorRateScore(0, 0, 0.4)).toBe(0);
    expect(errorRateScore(0.5, 0, 0.4)).toBe(1);
    expect(errorRateScore(0.1, 0.3, 0.3)).toBe(1);
  });
});
