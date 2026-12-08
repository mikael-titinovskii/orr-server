import { ChartFrame, type ChartTick } from "./ChartFrame";

export interface BarDatum {
  label: string;
  value: number;
  caption?: string;
}

interface BarChartProps {
  data: BarDatum[];
  format: (value: number) => string;
  /** Axis unit, drawn along the y-axis. */
  unit?: string;
  height?: number;
  ariaLabel?: string;
}

/** A hand-rolled bar chart: one flex column per bar, growing from the baseline,
 *  with labelled axes and gridlines. Hovering a bar reveals its exact value, and
 *  each bar is exposed to assistive tech as a labelled list item. The axis
 *  furniture is shared with ProjectionChart via ChartFrame. */
export function BarChart({ data, format, unit, height = 240, ariaLabel }: BarChartProps) {
  const max = Math.max(1, ...data.map((d) => d.value));
  const yTicks = [max, max / 2, 0];

  // Label roughly six days across the axis; more would collide. Bars are centred
  // in their slot, so the tick sits at the middle of each labelled bar.
  const step = Math.max(1, Math.round(data.length / 6));
  const xTicks: ChartTick[] = data
    .map((d, index) => ({ label: d.label, index }))
    .filter(({ index }) => index % step === 0)
    .map(({ label, index }) => ({ label, left: ((index + 0.5) / data.length) * 100 }));

  return (
    <ChartFrame yTicks={yTicks} format={format} unit={unit} height={height} xTicks={xTicks}>
      <div role="list" aria-label={ariaLabel} className="absolute inset-0 flex items-end gap-[3px]">
        {data.map((d, index) => {
          const pct = d.value > 0 ? Math.max(2, (d.value / max) * 100) : 0;
          const caption = d.caption ? ` (${d.caption})` : "";
          return (
            <div
              key={index}
              role="listitem"
              aria-label={`${d.label}: ${format(d.value)}${caption}`}
              className="group relative flex h-full flex-1 items-end"
            >
              {d.value > 0 && (
                <div
                  aria-hidden
                  className="w-full rounded-t bg-accent/60 transition-colors group-hover:bg-accent"
                  style={{ height: `${pct}%` }}
                />
              )}
              <div
                aria-hidden
                className="pointer-events-none absolute bottom-full left-1/2 z-10 mb-1 hidden -translate-x-1/2 whitespace-nowrap rounded border border-line bg-raised px-2 py-1 text-[11px] text-ink shadow-xl group-hover:block"
              >
                <span className="text-muted">{d.label}</span> {format(d.value)}
                {d.caption && <span className="text-muted"> · {d.caption}</span>}
              </div>
            </div>
          );
        })}
      </div>
    </ChartFrame>
  );
}
