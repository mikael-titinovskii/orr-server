import { useMemo, useState } from "react";
import { deleteVirtualModel, fetchVirtualModels, saveVirtualModel } from "../../api/client";
import { useApi } from "../../api/useApi";
import { Card } from "../../components/Card";
import { Combobox } from "../../components/Combobox";
import { Field } from "../../components/Field";
import type { VirtualModel } from "../../api/types";

const emptyVirtualModels: VirtualModel[] = [];

export function VirtualModelsCard({
  keyId,
  models,
}: {
  keyId: string;
  models: string[];
}) {
  const resource = useApi((signal) => fetchVirtualModels(keyId, signal), [keyId], 15000);
  const virtuals = resource.data ?? emptyVirtualModels;
  const aliases = useMemo(() => new Set(virtuals.map((entry) => entry.model)), [virtuals]);
  const baseModels = useMemo(() => models.filter((id) => !aliases.has(id)), [models, aliases]);

  return (
    <Card>
      <div className="flex flex-col gap-1">
        <span className="text-sm text-ink">Virtual models</span>
        <span className="text-xs text-muted">
          Aliases clients can request by name. Each resolves to a base model; select the alias on the
          Routing page to pin providers, adjust speed/price, or run provider tests.
        </span>
      </div>

      <VirtualModelForm keyId={keyId} models={baseModels} onChanged={resource.reload} />

      <VirtualModelList
        keyId={keyId}
        models={baseModels}
        virtuals={virtuals}
        loaded={resource.loaded}
        onChanged={resource.reload}
      />

      <p className="mt-3 text-[11px] text-muted">
        Virtual models appear in GET /v1/models and GET /registry.json for this key, and requests naming
        them are rewritten to the base model before reaching OpenRouter. Alias traffic appears in the Log,
        Stopwatch and Expenses under the alias; the Models stats page lists only real OpenRouter models.{" "}
        <strong className="font-semibold text-ink">
          Refresh the model list to make the change take effect in clients.
        </strong>
      </p>
    </Card>
  );
}


function VirtualModelForm({
  keyId,
  models,
  onChanged,
}: {
  keyId: string;
  models: string[];
  onChanged: () => void;
}) {
  const [model, setModel] = useState("");
  const [base, setBase] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const options = useMemo(() => models.map((id) => ({ value: id, label: id })), [models]);

  const submit = () => {
    const alias = model.trim();
    if (alias === "" || base === "") return;
    setBusy(true);
    setError(null);
    void saveVirtualModel(keyId, { model: alias, base })
      .then(() => {
        setModel("");
        setBase("");
        onChanged();
      })
      .catch(() => setError("Could not save the virtual model. Use a unique alias and a real base model."))
      .finally(() => setBusy(false));
  };

  return (
    <>
      <div className="mt-4 flex flex-wrap items-end gap-3">
        <Field label="Alias" hint="The model id clients send and see in the model list">
          <input
            value={model}
            onChange={(event) => setModel(event.target.value)}
            placeholder="e.g. orr/ds-fast"
            aria-label="Virtual model alias"
            className="w-48 rounded-md border border-line bg-surface px-2.5 py-1.5 font-mono text-xs text-ink outline-none placeholder:text-muted focus:border-accent"
          />
        </Field>
        <Field label="Base model" hint="The real OpenRouter model requests are sent to">
          <Combobox
            value={base}
            onChange={setBase}
            options={options}
            ariaLabel="Base model"
            placeholder="Select a model…"
            className="w-72"
          />
        </Field>
        <button
          type="button"
          onClick={submit}
          disabled={busy || model.trim() === "" || base === ""}
          className="rounded-md bg-accent px-3 py-1.5 text-xs font-medium text-surface disabled:opacity-50"
        >
          {busy ? "Saving…" : "Add virtual model"}
        </button>
      </div>
      {error && <p className="mt-2 text-xs text-danger">{error}</p>}
    </>
  );
}

function VirtualModelList({
  keyId,
  models,
  virtuals,
  loaded,
  onChanged,
}: {
  keyId: string;
  models: string[];
  virtuals: VirtualModel[];
  loaded: boolean;
  onChanged: () => void;
}) {
  return (
    <div className="mt-3 divide-y divide-line/60 overflow-hidden rounded-md border border-line">
      {!loaded ? (
        <p className="px-3 py-4 text-sm text-muted">Loading…</p>
      ) : virtuals.length === 0 ? (
        <p className="px-3 py-4 text-sm text-muted">No virtual models for this key yet.</p>
      ) : (
        virtuals.map((entry) => (
          <VirtualModelRow
            key={entry.model}
            keyId={keyId}
            models={models}
            entry={entry}
            onChanged={onChanged}
          />
        ))
      )}
    </div>
  );
}

function VirtualModelRow({
  keyId,
  models,
  entry,
  onChanged,
}: {
  keyId: string;
  models: string[];
  entry: VirtualModel;
  onChanged: () => void;
}) {
  const [editing, setEditing] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const remove = () => {
    setError(null);
    setBusy(true);
    void deleteVirtualModel(keyId, entry.model)
      .then(onChanged)
      .catch(() => setError("Could not delete the virtual model."))
      .finally(() => setBusy(false));
  };

  if (editing) {
    return (
      <VirtualModelEditRow
        keyId={keyId}
        models={models}
        entry={entry}
        onCancel={() => setEditing(false)}
        onSaved={() => {
          setEditing(false);
          onChanged();
        }}
      />
    );
  }

  return (
    <div className="flex flex-wrap items-center gap-3 px-3 py-2">
      <span className="min-w-0 flex-1 truncate font-mono text-xs text-ink" title={entry.model}>
        {entry.model}
      </span>
      <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted" title={entry.base}>
        {entry.base}
      </span>
      {error && <span className="text-xs text-danger">{error}</span>}
      <button
        type="button"
        disabled={busy}
        onClick={() => {
          setError(null);
          setEditing(true);
        }}
        className="text-xs text-accent hover:underline disabled:opacity-50"
      >
        edit
      </button>
      <button
        type="button"
        disabled={busy}
        onClick={remove}
        className="text-xs text-danger hover:underline disabled:opacity-50"
      >
        delete
      </button>
    </div>
  );
}

function VirtualModelEditRow({
  keyId,
  models,
  entry,
  onCancel,
  onSaved,
}: {
  keyId: string;
  models: string[];
  entry: VirtualModel;
  onCancel: () => void;
  onSaved: () => void;
}) {
  const [alias, setAlias] = useState(entry.model);
  const [base, setBase] = useState(entry.base);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const options = useMemo(() => models.map((id) => ({ value: id, label: id })), [models]);

  const save = () => {
    const nextAlias = alias.trim();
    if (nextAlias === "" || base === "") return;
    setBusy(true);
    setError(null);
    void saveVirtualModel(keyId, { model: nextAlias, base }, entry.model)
      .then(onSaved)
      .catch(() => setError("Could not save the virtual model. Use a unique alias and a real base model."))
      .finally(() => setBusy(false));
  };

  return (
    <div className="flex flex-col gap-2 px-3 py-2">
      <div className="flex flex-wrap items-center gap-3">
        <input
          value={alias}
          onChange={(event) => setAlias(event.target.value)}
          aria-label={`Alias for ${entry.model}`}
          className="w-48 rounded-md border border-line bg-surface px-2.5 py-1.5 font-mono text-xs text-ink outline-none focus:border-accent"
        />
        <Combobox
          value={base}
          onChange={setBase}
          options={options}
          ariaLabel={`Base model for ${entry.model}`}
          placeholder="Select a model…"
          className="w-72"
        />
        <button
          type="button"
          onClick={save}
          disabled={busy || alias.trim() === "" || base === ""}
          className="rounded-md bg-accent px-3 py-1.5 text-xs font-medium text-surface disabled:opacity-50"
        >
          {busy ? "Saving…" : "Save"}
        </button>
        <button
          type="button"
          disabled={busy}
          onClick={onCancel}
          className="text-xs text-muted hover:text-ink disabled:opacity-50"
        >
          cancel
        </button>
      </div>
      {error && <p className="text-xs text-danger">{error}</p>}
    </div>
  );
}
