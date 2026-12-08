import { useRef, type PointerEvent as ReactPointerEvent } from "react";

interface RangeSliderProps {
  domainMin: number;
  domainMax: number;
  low: number;
  high: number;
  onChange: (low: number, high: number) => void;
  format?: (value: number) => string;
  ariaLabel?: string;
}

/** A dual-handle range slider: two knobs on one track, like a price filter. */
export function RangeSlider({ domainMin, domainMax, low, high, onChange, format = String, ariaLabel }: RangeSliderProps) {
  const trackRef = useRef<HTMLDivElement>(null);
  const dragging = useRef<"low" | "high" | null>(null);
  const span = domainMax - domainMin || 1;
  // Round to a precision that reads well for the column's scale, so knobs land on
  // whole numbers for large ranges and keep decimals only where they matter.
  const decimals = span >= 100 ? 0 : span >= 10 ? 1 : span >= 1 ? 2 : 3;
  const step = 1 / 10 ** decimals;
  const pageStep = span / 10;
  const round = (value: number) => Number(value.toFixed(decimals));

  const pct = (value: number) => Math.max(0, Math.min(100, ((value - domainMin) / span) * 100));

  function valueAt(clientX: number): number {
    const rect = trackRef.current?.getBoundingClientRect();
    if (!rect || rect.width === 0) return low;
    const ratio = Math.max(0, Math.min(1, (clientX - rect.left) / rect.width));
    return round(domainMin + ratio * span);
  }

  function move(handle: "low" | "high", event: ReactPointerEvent<HTMLButtonElement>) {
    if (dragging.current !== handle) return;
    const value = valueAt(event.clientX);
    if (handle === "low") onChange(Math.min(value, high), high);
    else onChange(low, Math.max(value, low));
  }

  function endDrag(event: ReactPointerEvent<HTMLButtonElement>) {
    dragging.current = null;
    if (event.currentTarget.hasPointerCapture(event.pointerId)) event.currentTarget.releasePointerCapture(event.pointerId);
  }

  function onLowKey(event: React.KeyboardEvent) {
    const clamp = (value: number) => round(Math.max(domainMin, Math.min(value, high)));
    if (event.key === "ArrowLeft") onChange(clamp(low - step), high);
    else if (event.key === "ArrowRight") onChange(round(Math.min(low + step, high)), high);
    else if (event.key === "Home") onChange(domainMin, high);
    else if (event.key === "End") onChange(high, high);
    else if (event.key === "PageUp") onChange(clamp(low + pageStep), high);
    else if (event.key === "PageDown") onChange(clamp(low - pageStep), high);
    else return;
    event.preventDefault();
  }

  function onHighKey(event: React.KeyboardEvent) {
    const clamp = (value: number) => round(Math.max(low, Math.min(value, domainMax)));
    if (event.key === "ArrowRight") onChange(low, round(Math.min(domainMax, high + step)));
    else if (event.key === "ArrowLeft") onChange(low, clamp(high - step));
    else if (event.key === "Home") onChange(low, low);
    else if (event.key === "End") onChange(low, domainMax);
    else if (event.key === "PageUp") onChange(low, clamp(high + pageStep));
    else if (event.key === "PageDown") onChange(low, clamp(high - pageStep));
    else return;
    event.preventDefault();
  }

  const handleCls = "absolute top-1/2 h-3.5 w-3.5 -translate-x-1/2 -translate-y-1/2 cursor-ew-resize touch-none rounded-full border border-surface bg-accent shadow";

  return (
    <div className="flex items-center gap-3">
      <span className="w-10 text-right text-xs tabular-nums text-ink">{format(low)}</span>
      <div ref={trackRef} className="relative h-5 w-44 select-none">
        <div className="absolute top-1/2 h-1 w-full -translate-y-1/2 rounded bg-line" />
        <div
          className="absolute top-1/2 h-1 -translate-y-1/2 rounded bg-accent"
          style={{ left: `${pct(low)}%`, width: `${pct(high) - pct(low)}%` }}
        />
        <button
          type="button"
          role="slider"
          aria-label={`${ariaLabel ?? "filter"} minimum`}
          aria-orientation="horizontal"
          aria-valuemin={domainMin}
          aria-valuemax={domainMax}
          aria-valuenow={low}
          aria-valuetext={format(low)}
          style={{ left: `${pct(low)}%` }}
          className={handleCls}
          onPointerDown={(e) => {
            dragging.current = "low";
            e.currentTarget.setPointerCapture(e.pointerId);
          }}
          onPointerMove={(e) => move("low", e)}
          onPointerUp={endDrag}
          onKeyDown={onLowKey}
        />
        <button
          type="button"
          role="slider"
          aria-label={`${ariaLabel ?? "filter"} maximum`}
          aria-orientation="horizontal"
          aria-valuemin={domainMin}
          aria-valuemax={domainMax}
          aria-valuenow={high}
          aria-valuetext={format(high)}
          style={{ left: `${pct(high)}%` }}
          className={handleCls}
          onPointerDown={(e) => {
            dragging.current = "high";
            e.currentTarget.setPointerCapture(e.pointerId);
          }}
          onPointerMove={(e) => move("high", e)}
          onPointerUp={endDrag}
          onKeyDown={onHighKey}
        />
      </div>
      <span className="w-10 text-xs tabular-nums text-ink">{format(high)}</span>
    </div>
  );
}
