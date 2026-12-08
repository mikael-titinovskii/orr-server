// The log's chart shapes. The API aggregates the series — traffic counts and
// nearest-rank percentiles per bucket — so a week of buckets costs a few
// kilobytes instead of a download of every row. This file only turns the
// server's bucket starts into the labels and hover ranges the charts draw.

import type { LogSeries, LogTrafficBucket } from "../../api/types";

const DAY = 24 * 60 * 60_000;

export type PerformanceMetric = "duration" | "ttft" | "mtp";

export interface TrafficBucket extends LogTrafficBucket {
  /** Axis label, short enough for the tick row. */
  label: string;
  /** Full range for the hover text. */
  range: string;
}

export interface PerformancePoint {
  start: number;
  label: string;
  range: string;
  /** Requests that contributed a measurement; 0 leaves a gap in the line. */
  samples: number;
  p50: number | null;
  p95: number | null;
}

function two(value: number): string {
  return String(value).padStart(2, "0");
}

function clock(date: Date): string {
  return `${two(date.getHours())}:${two(date.getMinutes())}`;
}

function calendarDay(date: Date): string {
  return `${date.getFullYear()}-${two(date.getMonth() + 1)}-${two(date.getDate())}`;
}

/** Axis labels stay short: times within a day, the day-of-month once the span
 *  crosses midnight, and the date for day-wide buckets. */
export function bucketLabel(start: number, bucketMs: number, multiDay: boolean): string {
  const date = new Date(start);
  if (bucketMs >= DAY) return calendarDay(date).slice(5);
  if (multiDay) return `${two(date.getDate())} ${clock(date)}`;
  return clock(date);
}

/** The hover text: the full date and the bucket's half-open range. */
export function bucketRange(start: number, bucketMs: number): string {
  const from = new Date(start);
  if (bucketMs >= DAY) return calendarDay(from);
  const to = new Date(start + bucketMs);
  return calendarDay(from) === calendarDay(to)
    ? `${calendarDay(from)} ${clock(from)}–${clock(to)}`
    : `${calendarDay(from)} ${clock(from)} – ${calendarDay(to)} ${clock(to)}`;
}

/** The traffic bars: the server's counts, labelled on the local clock. Empty
 *  buckets stay in the series, so an outage reads as a gap rather than being
 *  squeezed out. */
export function trafficBuckets(series: LogSeries): TrafficBucket[] {
  const multiDay = series.end - series.start >= DAY;
  return series.traffic.map((bucket) => ({
    ...bucket,
    label: bucketLabel(bucket.start, series.bucketMs, multiDay),
    range: bucketRange(bucket.start, series.bucketMs),
  }));
}

/** One metric's P50/P95 line, with a bucket left empty where the server found
 *  no sample so the chart breaks its line there. */
export function performancePoints(series: LogSeries, metric: PerformanceMetric): PerformancePoint[] {
  const multiDay = series.end - series.start >= DAY;
  return series.performance.map((bucket) => {
    const values = bucket[metric];
    return {
      start: bucket.start,
      label: bucketLabel(bucket.start, series.bucketMs, multiDay),
      range: bucketRange(bucket.start, series.bucketMs),
      samples: values?.samples ?? 0,
      p50: values?.p50 ?? null,
      p95: values?.p95 ?? null,
    };
  });
}
