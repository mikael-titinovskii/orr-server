import { useMemo, useState } from "react";
import { fetchClientModels, fetchRouting, setClientModel } from "../../api/client";
import { useApi } from "../../api/useApi";
import { Card } from "../../components/Card";
import { Field } from "../../components/Field";
import { KeySelector } from "../../components/KeySelector";
import { Switch } from "../../components/Switch";
import { useKeys } from "../../state/app";
import { VirtualModelsCard } from "./VirtualModels";

/** Client models: the per-key shortlist that decides what GET /v1/models
 *  advertises. With no models chosen the upstream list is passed through, so a
 *  key that never uses this setting sees exactly what it saw before. */
export function ClientModels() {
  const { keyId } = useKeys();
  const catalog = useApi((signal) => fetchRouting(keyId, "", signal), [keyId], 15000);
  const resource = useApi((signal) => fetchClientModels(keyId, signal), [keyId], 15000);

  return (
    <div className="flex max-w-3xl flex-col gap-4">
      <Card>
        <Field label="Key" hint="The shortlist belongs to the key clients present">
          <KeySelector className="w-56" />
        </Field>
      </Card>

      {keyId === "" ? (
        <p className="text-sm text-muted">Select a key to configure its client models.</p>
      ) : !catalog.data || !resource.data ? (
        <p className="text-sm text-muted">
          {catalog.error || resource.error ? "The API is unreachable." : "Loading…"}
        </p>
      ) : (
        <>
          <ShortlistCard
            keyId={keyId}
            models={catalog.data.models}
            selected={resource.data}
            onChanged={resource.reload}
          />
          <VirtualModelsCard keyId={keyId} models={catalog.data.models} />
        </>
      )}
    </div>
  );
}

/** The list itself. Chosen models sort first, so the current answer stays in
 *  view while models are added; the toggle applies immediately and rolls back
 *  if the write fails. */
function ShortlistCard({
  keyId,
  models,
  selected,
  onChanged,
}: {
  keyId: string;
  models: string[];
  selected: string[];
  onChanged: () => void;
}) {
  const [query, setQuery] = useState("");
  const [pending, setPending] = useState<string[] | null>(null);
  const [writeError, setWriteError] = useState(false);
  const effective = pending ?? selected;
  const chosen = useMemo(() => new Set(effective), [effective]);

  const ordered = useMemo(
    () =>
      [...models].sort(
        (a, b) => Number(chosen.has(b)) - Number(chosen.has(a)) || a.localeCompare(b),
      ),
    [models, chosen],
  );
  const needle = query.trim().toLowerCase();
  const visible = needle ? ordered.filter((model) => model.toLowerCase().includes(needle)) : ordered;

  const toggle = (model: string, enabled: boolean) => {
    setWriteError(false);
    const next = enabled ? [...effective, model] : effective.filter((existing) => existing !== model);
    setPending(next);
    void setClientModel(keyId, model, enabled)
      .then(() => {
        setPending(null);
        onChanged();
      })
      .catch(() => {
        setPending(null);
        setWriteError(true);
      });
  };

  return (
    <Card>
      <div className="flex flex-wrap items-end gap-3">
        <div className="flex min-w-0 flex-col gap-1">
          <span className="text-sm text-ink">Client model list</span>
          <span className="text-xs text-muted">
            {effective.length === 0
              ? "No shortlist: clients receive every model OpenRouter advertises."
              : `${effective.length} shortlisted · clients receive these upstream models; virtual models stay advertised`}
          </span>
        </div>
        <input
          type="search"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          placeholder="Filter models…"
          aria-label="Filter models"
          className="ml-auto w-56 rounded-md border border-line bg-surface px-2 py-1.5 text-xs text-ink outline-none placeholder:text-muted focus:border-accent"
        />
      </div>

      {writeError && <p className="mt-2 text-xs text-danger">The change could not be saved.</p>}

      <div className="mt-3 max-h-[30vh] divide-y divide-line/60 overflow-auto rounded-md border border-line">
        {visible.length === 0 ? (
          <p className="px-3 py-4 text-sm text-muted">
            {models.length === 0 ? "No models are configured yet." : "No models match the filter."}
          </p>
        ) : (
          visible.map((model) => (
            <label key={model} className="flex cursor-pointer items-center gap-3 px-3 py-2">
              <span className="min-w-0 flex-1 truncate font-mono text-xs text-ink">{model}</span>
              <Switch checked={chosen.has(model)} onChange={(enabled) => toggle(model, enabled)} />
            </label>
          ))
        )}
      </div>

      <p className="mt-3 text-[11px] text-muted">
        The filter applies to this key only. Requests for a model outside the shortlist are still
        routed; only the advertised list changes.
      </p>
    </Card>
  );
}
