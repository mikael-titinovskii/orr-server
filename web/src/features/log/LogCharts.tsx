import { useMemo, useState } from "react";
import { Card } from "../../components/Card";
import { ChartFrame, type ChartTick } from "../../components/ChartFrame";
import { Segmented } from "../../components/Segmented";
import { group } from "../../lib/format";
import type { LogSeries } from "../../api/types";
import {
  performancePoints,
  trafficBuckets,
  type PerformanceMetric,
  type PerformancePoint,
  type TrafficBucket,
} from "./series";

/** The two time-series above the table: request volume split by outcome, and
 *  the P50/P95 latency or throughput of the same filtered requests. Both read
 *  the rows the filters left, so narrowing the table narrows the charts with
 *  it. */
export function LogCharts({ series }: { series: LogSeries }) {
  const traffic = useMemo(() => trafficBuckets(series), [series]);
  // The bars are drawn from every record the filters match, not the page on
  // screen, so an all-zero chart really means nothing matched.
  const empty = traffic.every((bucket) => bucket.total === 0);
  return (
    <div className="grid gap-3 lg:grid-cols-2">
      <TrafficChart buckets={traffic} empty={empty} />
      <PerformanceChart series={series} empty={empty} />
    </div>
  );
}

/** Ticks at a uniform bucket stride, so neighbouring labels are always the
 *  same distance apart. A rounded "even spread" mixes two- and three-bucket
 *  gaps, and the short gaps are what make labels fold into each other; the
 *  stride is stepped up until it fits the target. Labels that carry a date
 *  ("04 06:00") are much wider and get a smaller target. */
function axisTicks(labels: string[]): ChartTick[] {
  const longest = Math.max(0, ...labels.map((label) => label.length));
  const target = Math.min(labels.length, longest > 5 ? 12 : 16);
  const step = Math.max(1, Math.ceil(labels.length / target));
  const ticks: ChartTick[] = [];
  for (let index = 0; index < labels.length; index += step) {
    ticks.push({ label: labels[index], left: ((index + 0.5) / labels.length) * 100 });
  }
  return ticks;
}

/** Seventeen evenly spaced ticks from the plot's own maximum down to zero. The
 *  top tick has to equal the value the bars and lines are scaled against, so
 *  the labels and gridlines stay truthful; intermediates are sixteenths. */
function valueTicks(max: number): number[] {
  const steps = 16;
  return Array.from({ length: steps + 1 }, (_, index) => max * (1 - index / steps));
}

function axisCount(value: number): string {
  const rounded = Math.round(value * 10) / 10;
  return rounded >= 10 ? group(Math.round(rounded)) : String(rounded);
}

function axisLatency(value: number): string {
  if (value <= 0) return "0";
  return value < 1000 ? `${Math.round(value)}ms` : `${(value / 1000).toFixed(1)}s`;
}

function valueLatency(value: number): string {
  return value < 1000 ? `${Math.round(value)}ms` : `${(value / 1000).toFixed(2)}s`;
}

const MEASURES: Record<PerformanceMetric, string> = {
  duration: "duration",
  ttft: "time to first token",
  mtp: "measured throughput",
};

/** Throughput is the one metric that reads better with its unit attached. */
function valueOf(metric: PerformanceMetric, value: number): string {
  return metric === "mtp" ? `${Math.round(value)} tok/s` : valueLatency(value);
}

function Legend({ items }: { items: { label: string; className: string }[] }) {
  return (
    <div className="flex flex-wrap items-center gap-3 text-[11px] text-muted">
      {items.map((item) => (
        <span key={item.label} className="inline-flex items-center gap-1">
          <span aria-hidden className={`inline-block h-2 w-3 rounded-sm ${item.className}`} />
          {item.label}
        </span>
      ))}
    </div>
  );
}

function EmptyNote() {
  return (
    <div className="pointer-events-none absolute inset-0 flex items-center justify-center text-xs text-muted">
      No requests match the filters.
    </div>
  );
}

function TrafficChart({ buckets, empty }: { buckets: TrafficBucket[]; empty: boolean }) {
  const max = Math.max(1, ...buckets.map((bucket) => bucket.total));
  const xTicks = axisTicks(buckets.map((bucket) => bucket.label));

  return (
    <Card>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-xs uppercase tracking-wider text-muted">Traffic</h2>
        <Legend
          items={[
            { label: "clean", className: "bg-accent/60" },
            { label: "flagged", className: "bg-warn/70" },
            { label: "errors", className: "bg-danger/80" },
          ]}
        />
      </div>
      <div className="relative mt-3">
        <ChartFrame
          yTicks={valueTicks(max)}
          format={axisCount}
          unit="req"
          height={270}
          xTicks={xTicks}
          ariaLabel="Requests per time bucket, split by outcome"
        >
          <div role="list" className="absolute inset-0 flex items-end gap-px">
            {buckets.map((bucket) => (
              <TrafficBar key={bucket.start} bucket={bucket} max={max} />
            ))}
          </div>
        </ChartFrame>
        {empty && <EmptyNote />}
      </div>
    </Card>
  );
}

function TrafficBar({ bucket, max }: { bucket: TrafficBucket; max: number }) {
  return (
    <div
      role="listitem"
      aria-label={`${bucket.range}: ${bucket.total} requests, ${bucket.error} errors`}
      className="group relative h-full flex-1"
    >
      <div aria-hidden className="flex h-full flex-col-reverse">
        <Segment value={bucket.clean} max={max} className="bg-accent/60 group-hover:bg-accent" />
        <Segment value={bucket.flagged} max={max} className="bg-warn/70" />
        <Segment value={bucket.error} max={max} className="bg-danger/80" />
      </div>
      <div className="pointer-events-none absolute bottom-full left-1/2 z-10 mb-1 hidden -translate-x-1/2 whitespace-nowrap rounded border border-line bg-raised px-2 py-1 text-[11px] text-ink shadow-xl group-hover:block">
        <div className="text-muted">{bucket.range}</div>
        <div>{bucket.total} requests</div>
        <div className="text-muted">
          {bucket.clean} clean · {bucket.flagged} flagged · {bucket.error} errors
        </div>
      </div>
    </div>
  );
}

function Segment({ value, max, className }: { value: number; max: number; className: string }) {
  if (value === 0) return null;
  return <div className={`w-full ${className}`} style={{ height: `${(value / max) * 100}%` }} />;
}

function PerformanceChart({ series, empty }: { series: LogSeries; empty: boolean }) {
  const [metric, setMetric] = useState<PerformanceMetric>("duration");
  const points = useMemo(() => performancePoints(series, metric), [series, metric]);
  const measured = points.some((point) => point.p50 !== null);
  const peak = Math.max(1, ...points.map((point) => point.p95 ?? 0));
  const yMax = peak * 1.1;
  const xTicks = axisTicks(points.map((point) => point.label));
  const throughput = metric === "mtp";

  return (
    <Card>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-xs uppercase tracking-wider text-muted">Performance</h2>
        <Segmented
          ariaLabel="Performance metric"
          value={metric}
          onChange={setMetric}
          options={[
            { value: "duration", label: "Duration" },
            { value: "ttft", label: "TTFT" },
            { value: "mtp", label: "mTp" },
          ]}
        />
      </div>
      <div className="relative mt-3">
        {measured ? (
          <ChartFrame
            yTicks={valueTicks(yMax)}
            format={throughput ? axisCount : axisLatency}
            unit={throughput ? "tok/s" : "ms"}
            height={270}
            xTicks={xTicks}
            ariaLabel={`P50 and P95 ${MEASURES[metric]} per time bucket`}
          >
            <PerformancePlot points={points} yMax={yMax} metric={metric} />
          </ChartFrame>
        ) : (
          // With no measured request there is no scale to draw; a 1ms axis
          // invented from the empty maximum would read as real data.
          <div className="flex h-[306px] items-center justify-center text-xs text-muted">
            {empty
              ? "No requests match the filters."
              : `No ${MEASURES[metric]} measurements for the filtered requests.`}
          </div>
        )}
      </div>
      <div className="mt-2">
        <Legend
          items={[
            { label: "P50", className: "bg-accent" },
            { label: "P95", className: "bg-danger" },
          ]}
        />
      </div>
    </Card>
  );
}

/** Draws one polyline per continuous run of samples: a bucket with no
 *  measurement breaks the line instead of being bridged over, so a quiet
 *  stretch cannot look like sustained slowness. */
function segments(
  points: PerformancePoint[],
  key: "p50" | "p95",
  x: (index: number) => number,
  y: (value: number) => number,
): string[] {
  const lines: string[] = [];
  let current: string[] = [];
  points.forEach((point, index) => {
    const value = point[key];
    if (value === null) {
      if (current.length > 1) lines.push(current.join(" "));
      current = [];
      return;
    }
    current.push(`${x(index).toFixed(2)},${y(value).toFixed(2)}`);
  });
  if (current.length > 1) lines.push(current.join(" "));
  return lines;
}

function PerformancePlot({
  points,
  yMax,
  metric,
}: {
  points: PerformancePoint[];
  yMax: number;
  metric: PerformanceMetric;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const x = (index: number) => (points.length > 1 ? (index / (points.length - 1)) * 100 : 50);
  const y = (value: number) => 100 - (value / yMax) * 100;
  const hovered = hover === null ? null : points[hover];

  return (
    <div
      className="absolute inset-0"
      onMouseMove={(event) => {
        const rect = event.currentTarget.getBoundingClientRect();
        const ratio = (event.clientX - rect.left) / rect.width;
        setHover(Math.min(points.length - 1, Math.max(0, Math.round(ratio * (points.length - 1)))));
      }}
      onMouseLeave={() => setHover(null)}
    >
      <svg
        className="absolute inset-0 h-full w-full overflow-visible"
        viewBox="0 0 100 100"
        preserveAspectRatio="none"
        aria-hidden
      >
        {segments(points, "p95", x, y).map((line, index) => (
          <polyline
            key={`p95-${index}`}
            points={line}
            fill="none"
            className="stroke-danger"
            strokeWidth="1.5"
            strokeDasharray="4 3"
            vectorEffect="non-scaling-stroke"
          />
        ))}
        {segments(points, "p50", x, y).map((line, index) => (
          <polyline
            key={`p50-${index}`}
            points={line}
            fill="none"
            className="stroke-accent"
            strokeWidth="1.5"
            vectorEffect="non-scaling-stroke"
          />
        ))}
      </svg>

      {hover !== null && hovered?.p50 != null && (
        <>
          <span
            className="pointer-events-none absolute inset-y-0 w-px bg-accent/30"
            style={{ left: `${x(hover)}%` }}
          />
          <span
            className="pointer-events-none absolute z-10 -translate-x-1/2 -translate-y-[140%] whitespace-nowrap rounded border border-line bg-raised px-2 py-1 text-[11px] text-ink shadow-xl"
            style={{ left: `${x(hover)}%`, top: `${y(hovered.p50)}%` }}
          >
            <div className="text-muted">
              {hovered.range} · n={hovered.samples}
            </div>
            <div>
              P50 {valueOf(metric, hovered.p50)}
              {hovered.p95 !== null && (
                <span className="text-muted"> · P95 {valueOf(metric, hovered.p95)}</span>
              )}
            </div>
          </span>
        </>
      )}
    </div>
  );
}
