import type { ReactNode } from "react";

export interface ChartTick {
  label: string;
  /** Horizontal position as a percentage of the plot width. */
  left: number;
}

interface ChartFrameProps {
  /** Y-axis values, top to bottom, drawn as labels and gridlines. */
  yTicks: number[];
  format: (value: number) => string;
  /** Axis unit, drawn rotated along the y-axis. */
  unit?: string;
  height?: number;
  /** X-axis labels with their percentage positions. */
  xTicks: ChartTick[];
  /** Accessible description of the plot area. */
  ariaLabel?: string;
  /** The plot body, positioned inside the framed plot area. */
  children: ReactNode;
}

/** The shared chart furniture: rotated unit label, y-axis ticks and gridlines,
 *  the plot area, and the x-axis tick row. BarChart and ProjectionChart differ
 *  only in the body they pass as children. */
export function ChartFrame({
  yTicks,
  format,
  unit,
  height = 240,
  xTicks,
  ariaLabel,
  children,
}: ChartFrameProps) {
  return (
    <div className="flex flex-col gap-1">
      <div className="flex gap-2" style={{ height }}>
        {unit && (
          <span className="w-4 shrink-0 self-center text-center text-[10px] uppercase tracking-wider text-muted [writing-mode:vertical-rl] rotate-180">
            {unit}
          </span>
        )}
        <div className="flex w-14 shrink-0 flex-col justify-between text-right text-[11px] leading-none tabular-nums text-muted">
          {yTicks.map((tick, index) => (
            <span key={index}>{format(tick)}</span>
          ))}
        </div>
        <div className="relative flex-1" role={ariaLabel ? "img" : undefined} aria-label={ariaLabel}>
          <div className="absolute inset-0 flex flex-col justify-between" aria-hidden>
            {yTicks.map((_, index) => (
              <div key={index} className="border-t border-line/70" />
            ))}
          </div>
          {children}
        </div>
      </div>

      <div className="flex gap-2">
        {unit && <span className="w-4 shrink-0" />}
        <span className="w-14 shrink-0" />
        <div className="relative h-4 flex-1 text-[9px] text-muted">
          {xTicks.map((tick, index) => (
            <span
              key={index}
              className="absolute top-0 -translate-x-1/2 whitespace-nowrap"
              style={{ left: `${tick.left}%` }}
            >
              {tick.label}
            </span>
          ))}
        </div>
      </div>
    </div>
  );
}
