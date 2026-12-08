import { useEffect, useId, useMemo, useRef, useState } from "react";

export interface ComboOption {
  value: string;
  label: string;
  hint?: string;
  /** A leading swatch class, e.g. a key's colour dot; omitted for no dot. */
  swatch?: string;
}

interface ComboboxProps {
  value: string;
  onChange: (value: string) => void;
  options: ComboOption[];
  ariaLabel?: string;
  placeholder?: string;
  className?: string;
}

/** A searchable single-select. Type to filter, arrows to move, Enter to pick. */
export function Combobox({ value, onChange, options, ariaLabel, placeholder, className }: ComboboxProps) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [highlight, setHighlight] = useState(0);
  const rootRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const listboxId = useId();

  const selected = options.find((o) => o.value === value);
  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return options;
    return options.filter((o) => `${o.label} ${o.hint ?? ""}`.toLowerCase().includes(q));
  }, [options, query]);

  const optionId = (index: number) => `${listboxId}-opt-${index}`;
  const activeOption = filtered.at(highlight);

  useEffect(() => {
    if (!open) return;
    const onDoc = (event: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(event.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", onDoc);
    return () => document.removeEventListener("mousedown", onDoc);
  }, [open]);

  useEffect(() => {
    if (open) inputRef.current?.focus();
  }, [open]);

  function openMenu() {
    setQuery("");
    setHighlight(0);
    setOpen(true);
  }

  function choose(option: ComboOption) {
    onChange(option.value);
    setOpen(false);
    buttonRef.current?.focus();
  }

  function onKeyDown(event: React.KeyboardEvent) {
    if (event.key === "ArrowDown") {
      event.preventDefault();
      setHighlight((h) => Math.min(h + 1, filtered.length - 1));
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      setHighlight((h) => Math.max(h - 1, 0));
    } else if (event.key === "Enter") {
      event.preventDefault();
      const option = filtered.at(highlight);
      if (option) choose(option);
    } else if (event.key === "Escape") {
      event.preventDefault();
      setOpen(false);
      buttonRef.current?.focus();
    }
  }

  return (
    <div ref={rootRef} className={`relative ${className ?? ""}`}>
      <button
        ref={buttonRef}
        type="button"
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-label={ariaLabel}
        onClick={() => (open ? setOpen(false) : openMenu())}
        className="flex w-full items-center justify-between gap-2 rounded-md border border-line bg-surface px-2.5 py-1.5 text-xs text-ink"
      >
        <span className="flex min-w-0 items-center gap-2">
          {selected?.swatch && <span aria-hidden className={`h-2 w-2 shrink-0 rounded-full ${selected.swatch}`} />}
          <span className="truncate">{selected?.label ?? placeholder ?? ""}</span>
        </span>
        <span className="shrink-0 text-muted">▾</span>
      </button>

      {open && (
        <div className="absolute z-20 mt-1 w-full min-w-64 rounded-md border border-line bg-raised p-1 shadow-xl">
          <input
            ref={inputRef}
            role="combobox"
            aria-label={ariaLabel ?? "Search options"}
            aria-autocomplete="list"
            aria-expanded
            aria-controls={listboxId}
            aria-activedescendant={activeOption ? optionId(highlight) : undefined}
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setHighlight(0);
            }}
            onKeyDown={onKeyDown}
            placeholder="Search…"
            className="mb-1 w-full rounded border border-line bg-surface px-2 py-1 text-xs text-ink outline-none"
          />
          <ul id={listboxId} role="listbox" aria-label={ariaLabel} className="max-h-64 overflow-auto">
            {filtered.map((option, index) => (
              // The combobox input owns keyboard navigation (aria-activedescendant
              // + arrow keys), so the options themselves are click targets only.
              // eslint-disable-next-line jsx-a11y/click-events-have-key-events
              <li
                key={option.value}
                id={optionId(index)}
                role="option"
                aria-selected={option.value === value}
                onMouseEnter={() => setHighlight(index)}
                onClick={() => choose(option)}
                className={`flex cursor-pointer items-center justify-between gap-3 rounded px-2 py-1 text-xs ${
                  index === highlight ? "bg-surface text-ink" : "text-muted hover:text-ink"
                }`}
              >
                <span className="flex min-w-0 items-center gap-2">
                  {option.swatch && <span aria-hidden className={`h-2 w-2 shrink-0 rounded-full ${option.swatch}`} />}
                  <span className="truncate">{option.label}</span>
                </span>
                {option.hint && <span className="shrink-0 text-muted">{option.hint}</span>}
              </li>
            ))}
            {filtered.length === 0 && <li className="px-2 py-1 text-xs text-muted">No match</li>}
          </ul>
        </div>
      )}
    </div>
  );
}
