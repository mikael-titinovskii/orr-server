import type { ModelActivity } from "../../api/types";

/** The models requests have recently been sent for — the dashboard's model
 *  tabs. The picker above lists every configured model, which is mostly models
 *  nobody has asked for; this row is what is actually in play, and one click
 *  switches the table to it. It sits under that picker, because choosing a model
 *  is what it is for. */
export function ModelTabs({
  models,
  current,
  onSelect,
  onDismiss,
  known,
}: {
  models: ModelActivity[];
  current: string;
  onSelect: (model: string) => void;
  onDismiss: (model: string) => void;
  /** False until the activity list has been read once, so an empty row is not
   *  reported before the first answer arrives. */
  known: boolean;
}) {
  const tabs = models;

  return (
    <div className="rounded-lg border border-line bg-raised/60 p-3">
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="pr-1 text-[10px] tracking-wider text-muted uppercase">In play</span>
        {tabs.map((entry) => {
          const active = entry.model === current;
          const detail =
            entry.requests > 0
              ? `${entry.model} · ${entry.requests} request${entry.requests === 1 ? "" : "s"} · last ${entry.last}`
              : `${entry.model} · no recent requests`;
          return (
            <span
              key={entry.model}
              className={`inline-flex items-center gap-1 rounded-md border py-1 pl-2 pr-1 text-xs transition-colors ${
                active ? "border-accent/50 bg-accent/15 text-ink" : "border-line bg-raised text-muted"
              }`}
            >
              <button
                type="button"
                onClick={() => onSelect(entry.model)}
                title={detail}
                className="inline-flex items-center gap-1.5 hover:text-ink"
              >
                <span>{entry.model}</span>
                {entry.requests > 0 && <span className="text-[10px] tabular-nums">{entry.requests}</span>}
              </button>
              <button
                type="button"
                onClick={() => onDismiss(entry.model)}
                title="Clear from this row — it comes back if requests resume"
                aria-label={`Clear ${entry.model}`}
                className="rounded px-1 text-muted hover:bg-line hover:text-danger"
              >
                ×
              </button>
            </span>
          );
        })}
        {tabs.length === 0 && known && (
          <span className="px-1 text-[11px] text-muted">No requests in the last 10 minutes.</span>
        )}
      </div>
    </div>
  );
}

/** The models an operator has starred, per key, in the order they were added.
 *  It sits in the routing header; clicking one preselects it, exactly as the
 *  picker would, and the × unstars it. */
export function FavoritesRow({
  models,
  current,
  onSelect,
  onRemove,
}: {
  models: string[];
  current: string;
  onSelect: (model: string) => void;
  onRemove: (model: string) => void;
}) {
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {models.map((model) => {
        const active = model === current;
        return (
          <span
            key={model}
            className={`inline-flex items-center gap-1 rounded-md border py-1 pl-2 pr-1 text-xs transition-colors ${
              active ? "border-accent/50 bg-accent/15 text-ink" : "border-line bg-raised text-muted"
            }`}
          >
            <button
              type="button"
              onClick={() => onSelect(model)}
              title={`Show ${model}`}
              className="inline-flex items-center gap-1.5 hover:text-ink"
            >
              <span className="text-accent">★</span>
              <span>{model}</span>
            </button>
            <button
              type="button"
              onClick={() => onRemove(model)}
              title="Remove from favorites"
              aria-label={`Remove ${model} from favorites`}
              className="rounded px-1 text-muted hover:bg-line hover:text-danger"
            >
              ×
            </button>
          </span>
        );
      })}
      {models.length === 0 && (
        <span className="px-1 text-[11px] text-muted">No favorites yet — star a model to add it here.</span>
      )}
    </div>
  );
}
