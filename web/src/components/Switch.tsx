interface SwitchProps {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label?: string;
  disabled?: boolean;
}

/** A reusable on/off toggle. Controlled; the caller owns the state. */
export function Switch({ checked, onChange, label, disabled }: SwitchProps) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={`inline-flex items-center gap-2 ${disabled ? "cursor-not-allowed opacity-50" : "cursor-pointer"}`}
    >
      <span className={`relative h-4 w-7 shrink-0 rounded-full transition-colors ${checked ? "bg-accent" : "bg-line"}`}>
        <span
          className={`absolute top-0.5 left-0.5 h-3 w-3 rounded-full bg-surface transition-transform ${
            checked ? "translate-x-3" : ""
          }`}
        />
      </span>
      {label && <span className={checked ? "text-ink" : "text-muted"}>{label}</span>}
    </button>
  );
}
