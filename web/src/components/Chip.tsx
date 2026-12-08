export type ChipTone = "neutral" | "accent" | "danger";

interface ChipProps {
  label: string;
  /** When present, the chip shows a remove button that calls this. */
  onRemove?: () => void;
  tone?: ChipTone;
}

const TONES: Record<ChipTone, string> = {
  neutral: "border-line bg-raised text-ink",
  accent: "border-accent/50 bg-accent/10 text-accent",
  danger: "border-danger/50 bg-danger/10 text-danger",
};

/** A small removable tag, e.g. a model pill in the routing row. */
export function Chip({ label, onRemove, tone = "neutral" }: ChipProps) {
  return (
    <span className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-xs ${TONES[tone]}`}>
      <span className="truncate">{label}</span>
      {onRemove && (
        <button
          type="button"
          aria-label={`Remove ${label}`}
          onClick={onRemove}
          className="leading-none text-muted hover:text-ink"
        >
          ×
        </button>
      )}
    </span>
  );
}
