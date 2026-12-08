import { useState } from "react";
import { ChartFrame, type ChartTick } from "./ChartFrame";

interface ProjectionChartProps {
  /** Cumulative spend after each elapsed day of the month; index 0 is day 1. */
  actual: number[];
  /** Calendar length of the month. */
  totalDays: number;
  /** Where the month lands if the current burn rate holds. */
  projectedFinal: number;
  format: (value: number) => string;
  /** Label for a day-of-month (1-based). */
  dayLabel: (day: number) => string;
  unit?: string;
  height?: number;
}

/** Cumulative month spend with the rest of the month projected from the current
 *  daily rate. Drawn in a stretched 0–100 viewBox so the geometry fills any
 *  width; labels are HTML so they never scale. The axis furniture is shared with
 *  BarChart via ChartFrame. */
export function ProjectionChart({
  actual,
  totalDays,
  projectedFinal,
  format,
  dayLabel,
  unit,
  height = 240,
}: ProjectionChartProps) {
  const today = actual.length;
  const spent = today > 0 ? actual[today - 1] : 0;
  const yMax = Math.max(projectedFinal, spent, 1) * 1.08;

  const [hover, setHover] = useState<number | null>(null);

  const x = (day: number) => (totalDays > 1 ? ((day - 1) / (totalDays - 1)) * 100 : 0);
  const y = (value: number) => 100 - (value / yMax) * 100;

  // Cumulative value on a given day: recorded up to today, then the projection.
  function valueAt(day: number): number {
    if (day <= today) return actual[day - 1];
    if (totalDays <= today) return spent;
    return spent + (projectedFinal - spent) * ((day - today) / (totalDays - today));
  }

  const linePoints = actual.map((value, index) => `${x(index + 1).toFixed(2)},${y(value).toFixed(2)}`).join(" ");
  const areaPoints = today > 0 ? `${x(1).toFixed(2)},100 ${linePoints} ${x(today).toFixed(2)},100` : "";

  const yTicks = [yMax, yMax / 2, 0];
  const step = Math.max(1, Math.round(totalDays / 7));
  const xTicks: ChartTick[] = Array.from({ length: totalDays }, (_, i) => i + 1)
    .filter((day) => day % step === 0)
    .map((day) => ({ label: dayLabel(day), left: x(day) }));

  return (
    <ChartFrame yTicks={yTicks} format={format} unit={unit} height={height} xTicks={xTicks}>
      <div
        className="absolute inset-0"
        onMouseMove={(e) => {
          const rect = e.currentTarget.getBoundingClientRect();
          const ratio = (e.clientX - rect.left) / rect.width;
          setHover(Math.min(totalDays, Math.max(1, Math.round(ratio * (totalDays - 1)) + 1)));
        }}
        onMouseLeave={() => setHover(null)}
      >
        <svg
          className="absolute inset-0 h-full w-full overflow-visible"
          viewBox="0 0 100 100"
          preserveAspectRatio="none"
          aria-hidden
        >
          {today > 0 && (
            <>
              <polygon points={areaPoints} className="fill-accent/15" />
              <polyline
                points={linePoints}
                fill="none"
                className="stroke-accent"
                strokeWidth="1.5"
                vectorEffect="non-scaling-stroke"
              />
              {/* projected run to month end */}
              <line
                x1={x(today)}
                y1={y(spent)}
                x2={x(totalDays)}
                y2={y(projectedFinal)}
                className="stroke-accent/70"
                strokeWidth="1.5"
                strokeDasharray="5 4"
                vectorEffect="non-scaling-stroke"
              />
            </>
          )}
        </svg>
        {today > 0 && (
          <span
            className="absolute h-2 w-2 -translate-x-1/2 -translate-y-1/2 rounded-full bg-accent"
            style={{ left: `${x(today)}%`, top: `${y(spent)}%` }}
          />
        )}
        {hover !== null && (
          <>
            <span
              className="pointer-events-none absolute inset-y-0 w-px bg-accent/40"
              style={{ left: `${x(hover)}%` }}
            />
            <span
              className="pointer-events-none absolute h-2 w-2 -translate-x-1/2 -translate-y-1/2 rounded-full border border-accent bg-surface"
              style={{ left: `${x(hover)}%`, top: `${y(valueAt(hover))}%` }}
            />
            <span
              className="pointer-events-none absolute z-10 -translate-x-1/2 -translate-y-[140%] whitespace-nowrap rounded border border-line bg-raised px-2 py-1 text-[11px] text-ink shadow-xl"
              style={{ left: `${x(hover)}%`, top: `${y(valueAt(hover))}%` }}
            >
              <span className="text-muted">{dayLabel(hover)}</span> {format(valueAt(hover))}
              {hover > today && <span className="text-muted"> · projected</span>}
            </span>
          </>
        )}
      </div>
    </ChartFrame>
  );
}
