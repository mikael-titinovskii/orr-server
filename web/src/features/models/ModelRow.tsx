import { useEffect, useId, useRef, useState } from "react";
import type { PointerEvent as ReactPointerEvent } from "react";
import { group } from "../../lib/format";
import type { ModelCatalogRow, ProviderHistoryPoint } from "../../api/types";
import { trendDelta } from "./sort";

export function ModelRow({
  row,
  maxima,
}: {
  row: ModelCatalogRow;
  maxima: { providers: number; age: number; share: number };
}) {
  const delta = trendDelta(row);
  const tone = delta === null || delta === 0 ? "text-muted" : delta > 0 ? "text-accent" : "text-danger";
  return (
    <tr className="border-b border-line/60 last:border-0 align-middle hover:bg-raised/60">
      <td className="min-w-0 px-3 py-1.5">
        {row.name !== "" && row.name !== row.id ? (
          <>
            <div className="truncate font-mono text-ink" title={row.name}>
              {row.name}
            </div>
            <div className="flex min-w-0 items-center gap-1.5 text-xs text-muted">
              <span className="truncate font-mono">{row.id}</span>
              <CopyName value={row.id} />
            </div>
          </>
        ) : (
          <div className="flex min-w-0 items-center gap-1.5">
            <span className="truncate font-mono text-ink" title={row.name || row.id}>
              {row.name || row.id}
            </span>
            <CopyName value={row.id} />
          </div>
        )}
      </td>
      <td className="whitespace-nowrap px-3 py-1.5 text-center text-ink">
        <BarValue
          value={row.providers}
          max={maxima.providers}
          text={row.providers === null ? "" : group(row.providers)}
        />
      </td>
      <td className="whitespace-nowrap px-3 py-1.5">
        <TrendCell points={row.providerHistory} tone={tone} />
      </td>
      <td
        className="whitespace-nowrap px-3 py-1.5 text-center text-ink"
        title={row.created === null ? "" : addedOn(row.created)}
      >
        <BarValue value={ageDays(row.created)} max={maxima.age} text={ageLabel(row.created)} />
      </td>
      <td className="whitespace-nowrap px-3 py-1.5 text-center text-ink" title={rankTitle(row)}>
        {row.rank === null ? "" : <span className="tabular-nums">#{row.rank}</span>}
      </td>
      <td className="whitespace-nowrap px-3 py-1.5 text-center text-ink" title={rankChangeTitle(row.rankChange7d, 7)}>
        <RankChange value={row.rankChange7d} />
      </td>
      <td
        className="whitespace-nowrap px-3 py-1.5 text-center text-ink"
        title={rankChangeTitle(row.rankChange30d, 30)}
      >
        <RankChange value={row.rankChange30d} />
      </td>
      <td className="whitespace-nowrap px-3 py-1.5 text-center text-ink">
        <BarValue value={row.tokenShare} max={maxima.share} text={shareLabel(row.tokenShare)} />
      </td>
    </tr>
  );
}

function CopyName({ value }: { value: string }) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);

  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.clearTimeout(timer.current);
      timer.current = window.setTimeout(() => setCopied(false), 1200);
    } catch {
      // The browser can refuse (permissions, insecure context); nothing to show.
    }
  }

  return (
    <button
      type="button"
      onClick={() => void copy()}
      title={copied ? "Copied" : `Copy ${value}`}
      aria-label={`Copy ${value}`}
      className="flex h-4 w-4 shrink-0 items-center justify-center rounded text-muted hover:bg-raised hover:text-ink"
    >
      {copied ? <CheckIcon /> : <CopyIcon />}
    </button>
  );
}

function CopyIcon() {
  return (
    <svg
      width="12"
      height="12"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden
    >
      <rect x="9" y="9" width="11" height="11" rx="2" ry="2" />
      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
    </svg>
  );
}

function CheckIcon() {
  return (
    <svg
      width="12"
      height="12"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden
    >
      <polyline points="20 6 9 17 4 12" />
    </svg>
  );
}

/** A rank movement as a signed number. A climb is accent, a fall danger; an
 *  unchanged or unknown window is blank. */
function RankChange({ value }: { value: number | null }) {
  if (value === null || value === 0) return null;
  return (
    <span className={`tabular-nums ${value > 0 ? "text-accent" : "text-danger"}`}>
      {value > 0 ? `+${value}` : value}
    </span>
  );
}

/** The rank cell's tooltip: the position and the token volume behind it. */
function rankTitle(row: ModelCatalogRow): string {
  if (row.rank === null) return "";
  const parts = [`#${row.rank} in the public top 50`];
  if (row.tokens !== null) parts.push(`${compactNumber(row.tokens)} tokens`);
  return parts.join(" · ");
}

/** A rank-change cell's tooltip. */
function rankChangeTitle(value: number | null, days: number): string {
  if (value === null) return "";
  if (value === 0) return `unchanged in ${days}d`;
  return value > 0 ? `up ${value} in ${days}d` : `down ${-value} in ${days}d`;
}

function BarValue({ value, max, text }: { value: number | null; max: number; text: string }) {
  const percent = value !== null && max > 0 ? Math.min(100, (value / max) * 100) : 0;
  return (
    <div className="relative min-w-[80px]">
      {percent > 0 && (
        <div
          aria-hidden
          className="absolute -inset-y-1 left-0 rounded-[3px] bg-gradient-to-r from-accent/35 to-accent/15"
          style={{ width: `${Math.max(percent, 2)}%` }}
        />
      )}
      <span className="relative tabular-nums">{text}</span>
    </div>
  );
}

function TrendCell({ points, tone }: { points: ProviderHistoryPoint[]; tone: string }) {
  const values = points.map((point) => point.providers);
  const title =
    points.length > 0
      ? `${points[0].day}: ${points[0].providers} → ${points[points.length - 1].day}: ${points[points.length - 1].providers} · min ${Math.min(...values)} / max ${Math.max(...values)}`
      : "No archived days yet";
  return (
    <div className={`flex items-center gap-3 ${tone}`} title={title}>
      <Sparkline points={points} />
    </div>
  );
}

function Sparkline({ points }: { points: ProviderHistoryPoint[] }) {
  const gradientId = useId();
  const [hover, setHover] = useState<number | null>(null);
  if (points.length < 2) return null;
  const values = points.map((point) => point.providers);
  const min = Math.min(...values);
  const max = Math.max(...values);
  const range = max - min || 1;
  const width = 200;
  const height = 56;
  const pad = 6;
  const step = width / (values.length - 1);
  const coords = values.map((value, index) => ({
    x: index * step,
    y: pad + (1 - (value - min) / range) * (height - pad * 2),
  }));
  const pathPoints = coords.map(({ x, y }) => `${x.toFixed(1)},${y.toFixed(1)}`);
  const line = pathPoints.join(" ");
  // A faint area under the line makes the shape readable at this size, and the
  // end dot marks the newest reading.
  const area = `M0,${height} L${pathPoints.join(" L")} L${width},${height} Z`;
  const last = coords[coords.length - 1];
  const hovered = hover !== null ? coords[hover] : null;
  const point = hover !== null ? points[hover] : null;
  const tooltipLeft = hover !== null ? Math.min(92, Math.max(8, (hover / (values.length - 1)) * 100)) : 0;

  function track(event: ReactPointerEvent<SVGSVGElement>) {
    const rect = event.currentTarget.getBoundingClientRect();
    if (rect.width === 0) return;
    const fraction = Math.min(1, Math.max(0, (event.clientX - rect.left) / rect.width));
    setHover(Math.round(fraction * (values.length - 1)));
  }

  return (
    <div className="relative min-w-0 flex-1">
      <svg
        viewBox={`0 0 ${width} ${height}`}
        preserveAspectRatio="none"
        aria-hidden
        className="h-14 w-full cursor-crosshair overflow-visible"
        onPointerMove={track}
        onPointerLeave={() => setHover(null)}
      >
        <defs>
          <linearGradient id={gradientId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="currentColor" stopOpacity="0.18" />
            <stop offset="100%" stopColor="currentColor" stopOpacity="0" />
          </linearGradient>
        </defs>
        <path d={area} fill={`url(#${gradientId})`} />
        <polyline
          points={line}
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinejoin="round"
          strokeLinecap="round"
          vectorEffect="non-scaling-stroke"
        />
        {hovered && (
          <>
            <line
              x1={hovered.x}
              y1="0"
              x2={hovered.x}
              y2={height}
              stroke="currentColor"
              strokeOpacity="0.35"
              strokeDasharray="2 3"
              vectorEffect="non-scaling-stroke"
            />
            <circle cx={hovered.x} cy={hovered.y} r="3" fill="currentColor" />
          </>
        )}
        <circle cx={last.x} cy={last.y} r="2.2" fill="currentColor" />
      </svg>
      {point && (
        <div
          className="pointer-events-none absolute -top-1 z-10 -translate-x-1/2 whitespace-nowrap rounded border border-line bg-surface px-1.5 py-0.5 text-xs text-ink shadow-lg"
          style={{ left: `${tooltipLeft}%` }}
        >
          {point.day.slice(5)} · {point.providers} {point.providers === 1 ? "provider" : "providers"}
        </div>
      )}
    </div>
  );
}

export function ageDays(created: number | null): number | null {
  if (created === null) return null;
  const days = (Date.now() / 1000 - created) / 86_400;
  return Number.isFinite(days) && days >= 0 ? days : null;
}

function ageLabel(created: number | null): string {
  const days = ageDays(created);
  if (days === null) return "";
  if (days < 60) return `${Math.round(days)}d`;
  if (days < 730) return `${Math.round(days / 30)}mo`;
  return `${(days / 365).toFixed(1)}y`;
}

function addedOn(created: number): string {
  return `Added ${new Date(created * 1000).toISOString().slice(0, 10)}`;
}

const compact = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 });

function compactNumber(value: number): string {
  return compact.format(value);
}

function shareLabel(share: number | null): string {
  if (share === null) return "";
  const percent = share * 100;
  return percent < 0.01 ? "<0.01%" : `${percent.toFixed(2)}%`;
}
