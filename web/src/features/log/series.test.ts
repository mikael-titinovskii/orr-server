import { describe, expect, it } from "vitest";

import type { LogSeries } from "../../api/types";
import { bucketLabel, bucketRange, performancePoints, trafficBuckets } from "./series";

const MINUTE = 60_000;
const DAY = 24 * 60 * MINUTE;

// Local-clock timestamps, so label assertions hold in any zone.
const at = (hour: number, minute = 0) => new Date(2026, 11, 4, hour, minute).getTime();

const series: LogSeries = {
  start: at(9),
  end: at(9, 1),
  bucketMs: MINUTE,
  traffic: [
    { start: at(9), clean: 2, flagged: 1, error: 0, total: 3 },
    { start: at(9, 1), clean: 0, flagged: 0, error: 1, total: 1 },
  ],
  performance: [
    { start: at(9), duration: { samples: 2, p50: 100, p95: 300 }, ttft: null, mtp: null },
    { start: at(9, 1), duration: null, ttft: null, mtp: null },
  ],
};

describe("bucketLabel", () => {
  it("shows the clock inside a single day", () => {
    expect(bucketLabel(at(9, 5), MINUTE, false)).toBe("09:05");
  });

  it("adds the day once the span crosses midnight", () => {
    expect(bucketLabel(at(9, 5), MINUTE, true)).toBe("04 09:05");
  });

  it("shortens a day-wide bucket to its date", () => {
    expect(bucketLabel(at(9), DAY, true)).toBe("12-04");
  });
});

describe("bucketRange", () => {
  it("is the half-open local range", () => {
    expect(bucketRange(at(9, 5), MINUTE)).toBe("2026-12-04 09:05–09:06");
  });
});

describe("trafficBuckets", () => {
  it("labels the server's counts without recounting them", () => {
    const [first, second] = trafficBuckets(series);
    expect(first).toMatchObject({ start: at(9), total: 3, clean: 2, flagged: 1, label: "09:00" });
    expect(second).toMatchObject({ start: at(9, 1), total: 1, error: 1, label: "09:01" });
  });
});

describe("performancePoints", () => {
  it("projects one metric and keeps an empty bucket a gap", () => {
    const points = performancePoints(series, "duration");
    expect(points[0]).toMatchObject({ samples: 2, p50: 100, p95: 300 });
    expect(points[1]).toMatchObject({ samples: 0, p50: null, p95: null });
  });

  it("reads the other metrics' own values", () => {
    const withTTFT: LogSeries = {
      ...series,
      performance: [
        { start: at(9), duration: null, ttft: { samples: 1, p50: 42, p95: 42 }, mtp: null },
        { start: at(9, 1), duration: null, ttft: null, mtp: null },
      ],
    };
    expect(performancePoints(withTTFT, "ttft")[0]).toMatchObject({ samples: 1, p50: 42 });
    expect(performancePoints(withTTFT, "mtp")[0]).toMatchObject({ samples: 0, p50: null });
  });
});
