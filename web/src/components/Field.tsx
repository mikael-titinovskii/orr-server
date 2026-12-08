import type { ReactNode } from "react";

/** A labelled control in a toolbar: small caption above the control. */
export function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-1.5" title={hint}>
      <span className="text-[10px] uppercase tracking-wider text-muted">{label}</span>
      {children}
    </div>
  );
}

/** A compact caption + value box, used for the prediction figures. */
export function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex items-baseline gap-1.5 rounded-md border border-line bg-surface px-2 py-1 text-xs">
      <span className="text-muted">{label}</span>
      <span className="tabular-nums text-ink">{value}</span>
    </div>
  );
}
