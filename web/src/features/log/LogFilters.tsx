import { Card } from "../../components/Card";
import { Combobox } from "../../components/Combobox";
import { KeySelector } from "../../components/KeySelector";
import { Segmented } from "../../components/Segmented";
import type { Outcome } from "./columns";

/** The log's filter bar: key, free-text search, outcome, provider, and the
 *  filtered/total count. */
export function LogFilters({
  query,
  onQuery,
  outcome,
  onOutcome,
  provider,
  onProvider,
  providers,
  allKeys,
  onAllKeys,
  shown,
  total,
}: {
  query: string;
  onQuery: (value: string) => void;
  outcome: Outcome;
  onOutcome: (value: Outcome) => void;
  provider: string;
  onProvider: (value: string) => void;
  providers: string[];
  allKeys: boolean;
  onAllKeys: (value: boolean) => void;
  shown: number;
  total: number;
}) {
  return (
    <Card className="flex flex-wrap items-center gap-x-4 gap-y-2">
      <KeySelector className="w-44" allKeys={{ selected: allKeys, onChange: onAllKeys }} />

      <div className="relative">
        <input
          value={query}
          onChange={(e) => onQuery(e.target.value)}
          placeholder="Search key, model, provider, guard, code…"
          aria-label="Search the log"
          className="w-80 rounded-md border border-line bg-surface px-2 py-1.5 pr-7 text-xs text-ink outline-none placeholder:text-muted focus:border-accent"
        />
        {query !== "" && (
          <button
            type="button"
            onClick={() => onQuery("")}
            title="Clear search"
            className="absolute top-1/2 right-1.5 -translate-y-1/2 text-xs text-muted hover:text-ink"
          >
            ×
          </button>
        )}
      </div>

      <Segmented
        ariaLabel="Outcome filter"
        value={outcome}
        onChange={onOutcome}
        options={[
          { value: "all", label: "All" },
          { value: "error", label: "Errors" },
          { value: "flagged", label: "Flagged" },
          { value: "clean", label: "Clean" },
        ]}
      />

      <Combobox
        ariaLabel="Provider filter"
        className="w-52"
        value={provider}
        onChange={onProvider}
        options={[{ value: "all", label: "All providers" }, ...providers.map((p) => ({ value: p, label: p }))]}
      />

      <span className="ml-auto text-[11px] text-muted tabular-nums">
        {shown} of {total} requests
      </span>
    </Card>
  );
}
