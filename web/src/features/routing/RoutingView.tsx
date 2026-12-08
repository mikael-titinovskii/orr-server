import { useEffect, useMemo, useState } from "react";
import { PREDICTION_DAYS, type ModelActivity, type ProviderRow, type RoutingData, type TimeWeight } from "../../api/types";
import { ApiError, refreshModelList, refreshProviders, setPin, setTimeWeight, startTest } from "../../api/client";
import { useDensity } from "../../state/app";
import { COLUMNS, NUMERIC_COLUMNS, defaultDirFor, labelFor, type SortDir, type SortKey } from "./columns";
import { columnBounds, columnDomain, filterRows, sortRows, toNumber } from "./filters";
import { useServerState } from "./serverState";
import { defaultSort, loadSort, saveSort } from "./sortPrefs";
import { ModelTabs } from "./ModelTabs";
import { ControlsCard, FilterCard, HeaderCard, PinCard } from "./RoutingCards";
import { RoutingTable } from "./RoutingTable";

function flip(dir: SortDir): SortDir {
  return dir === "asc" ? "desc" : "asc";
}

/** The column-range filter: one column selected, a low/high string pair per
 *  column, and the rows that survive every active range. It lives in a hook so
 *  the view keeps only the layout, and so the ranges reset with the view. */
function useColumnFilter(rows: ProviderRow[], dayFactor: number) {
  const [ranges, setRanges] = useState<Record<string, { min: string; max: string } | undefined>>({});
  const [rangeCol, setRangeCol] = useState(NUMERIC_COLUMNS[0].id);

  const filterColumn = NUMERIC_COLUMNS.find((c) => c.id === rangeCol) ?? NUMERIC_COLUMNS[0];
  const domain = useMemo<[number, number]>(
    () => columnDomain(rows, filterColumn, dayFactor),
    [rows, filterColumn, dayFactor],
  );
  const lowValue = toNumber(ranges[rangeCol]?.min ?? "") ?? domain[0];
  const highValue = toNumber(ranges[rangeCol]?.max ?? "") ?? domain[1];

  function clearRange(id: string) {
    setRanges((cur) => ({ ...cur, [id]: { min: "", max: "" } }));
  }

  function handleRange(low: number, high: number) {
    if (low <= domain[0] && high >= domain[1]) {
      clearRange(rangeCol);
      return;
    }
    setRanges((cur) => ({ ...cur, [rangeCol]: { min: String(low), max: String(high) } }));
  }

  const activeRanges = Object.entries(ranges).flatMap(([id, r]) =>
    r && (r.min.trim() !== "" || r.max.trim() !== "") ? [{ id, ...r }] : [],
  );
  const filtered = useMemo(() => filterRows(rows, COLUMNS, ranges, dayFactor), [rows, ranges, dayFactor]);

  return {
    rangeCol,
    setRangeCol,
    filterColumn,
    domain,
    lowValue,
    highValue,
    handleRange,
    clearRange,
    activeRanges,
    filtered,
    clearAll: () => setRanges({}),
  };
}

/** The routing table for one model and key: the provider rows, the sort/filter
 *  controls, the pin and speed/price controls, and the provider test actions. */
export function RoutingView({
  keyId,
  data,
  model,
  onModelChange,
  onChanged,
  favorites,
  onToggleFavorite,
  activity,
  activityKnown,
  onDismiss,
}: {
  keyId: string;
  data: RoutingData;
  model: string;
  onModelChange: (model: string) => void;
  onChanged: () => void;
  /** The starred models for this key, in the order they were added. */
  favorites: string[];
  onToggleFavorite: (model: string) => void;
  activity: ModelActivity[];
  /** False until the activity list has been read once, so an empty row is not
   *  reported before the first answer arrives. */
  activityKnown: boolean;
  onDismiss: (model: string) => void;
}) {
  const { density } = useDensity();
  const sort = useSort(keyId);
  const [selected, setSelected] = useState(data.rows[0]?.tag ?? "");
  const [dayIndex, setDayIndex] = useState(2);
  const controls = useRoutingControls(keyId, model, data, onChanged);
  const test = useTestRunner(keyId, model, data, onChanged);
  const refresh = useRefreshRunner(keyId, model, onChanged);
  const refreshList = useModelListRefresh(onChanged);

  const testRunning = Object.values(test.testing).some(Boolean);

  const dayTokens = PREDICTION_DAYS[dayIndex] * 1_000_000;
  // The API prices monthCost at a reference day and reports it; scale that to
  // the day the selector quotes. A zero basis means the server priced nothing,
  // so the factor is moot — leave it at 1 rather than divide by zero.
  const dayFactor = data.predictionTokens > 0 ? dayTokens / data.predictionTokens : 1;

  const filter = useColumnFilter(data.rows, dayFactor);

  const bounds = useMemo(() => columnBounds(filter.filtered, COLUMNS, dayFactor), [filter.filtered, dayFactor]);
  const rows = useMemo(
    () => sortRows(filter.filtered, COLUMNS, sort.keys, dayFactor),
    [filter.filtered, sort.keys, dayFactor],
  );

  const selectedRow = data.rows.find((r) => r.tag === selected) ?? rows.at(0);
  const month = (selectedRow?.monthCost ?? 0) * dayFactor;
  const pad = "py-0";
  const padX = density === "compact" ? "px-2" : "px-2.5";

  return (
    <div className="flex flex-col gap-4">
      <HeaderCard
        model={model}
        onModelChange={onModelChange}
        favorites={favorites}
        onToggleFavorite={onToggleFavorite}
        data={data}
        onRefreshList={() => void refreshList.run()}
        refreshingList={refreshList.busy}
      />

      <ModelTabs models={activity} current={model} onSelect={onModelChange} onDismiss={onDismiss} known={activityKnown} />

      <ControlsCard
        weight={controls.weight.value}
        changeWeight={controls.changeWeight}
        dayIndex={dayIndex}
        setDayIndex={setDayIndex}
        month={month}
      />

      {controls.writeError && <p className="text-xs text-danger">The last routing change could not be saved.</p>}

      {test.refusal && <p className="text-xs text-danger">{test.refusal}</p>}

      <PinCard
        data={data}
        pinManual={controls.pinManual.value}
        pinned={controls.pinned.value}
        selectedTag={selectedRow?.tag}
        onPin={controls.changePin}
        onTestAll={() => void test.run(data.rows.map((row) => row.tag))}
        testRunning={testRunning}
        onRefresh={() => void refresh.run()}
        refreshing={refresh.busy || data.refreshing}
      />

      <FilterCard
        rangeCol={filter.rangeCol}
        onRangeCol={filter.setRangeCol}
        domain={filter.domain}
        lowValue={filter.lowValue}
        highValue={filter.highValue}
        onRange={filter.handleRange}
        filterColumn={filter.filterColumn}
        activeRanges={filter.activeRanges}
        onClearRange={filter.clearRange}
        onClearAll={filter.clearAll}
      />

      <RoutingTable
        rows={rows}
        bounds={bounds}
        dayFactor={dayFactor}
        selectedTag={selectedRow?.tag}
        pinManual={controls.pinManual.value}
        pinnedTag={controls.pinned.value}
        autoTag={data.auto}
        testing={test.testing}
        pad={pad}
        padX={padX}
        sort={sort.keys}
        onSelect={setSelected}
        onChangePin={controls.changePin}
        onTest={(tag) => void test.run([tag])}
        onSort={sort.click}
        onSortShift={sort.shiftClick}
        onRemoveSort={sort.remove}
      />

      <p className="text-[11px] text-muted">
        Click a header to sort · Shift-click a header to add a secondary sort (numbered, with × to remove) · double-click a row to pin it
      </p>

      {sort.keys.length > 1 && <SortSummary sort={sort.keys} onFlip={sort.flip} onRemove={sort.remove} onClear={sort.reset} />}
    </div>
  );
}

/** The multi-key sort list and the header gestures that build it. A plain click
 *  sorts by one column (toggling if it already is); a shift-click adds or removes
 *  a secondary key, cycling its direction. The list opens on the key's stored
 *  choice and is written back on every change: the view is keyed on the key and
 *  model, so a remount (a model switch) and a reload both re-read the same
 *  per-key preference instead of falling back to the default. */
function useSort(keyId: string) {
  const [keys, setKeys] = useState<SortKey[]>(() => loadSort(keyId));

  useEffect(() => {
    saveSort(keyId, keys);
  }, [keyId, keys]);

  const click = (id: string) =>
    setKeys((cur) => {
      const index = cur.findIndex((s) => s.id === id);
      if (cur.length === 1 && index === 0) return [{ id, dir: flip(cur[0].dir) }];
      return [{ id, dir: index >= 0 ? cur[index].dir : defaultDirFor(id) }];
    });

  const shiftClick = (id: string) =>
    setKeys((cur) => {
      const index = cur.findIndex((s) => s.id === id);
      if (index >= 0) return cur.map((s, i) => (i === index ? { ...s, dir: flip(s.dir) } : s));
      return [...cur, { id, dir: defaultDirFor(id) }];
    });

  const remove = (id: string) =>
    setKeys((cur) => {
      const next = cur.filter((s) => s.id !== id);
      return next.length ? next : defaultSort();
    });

  const flipKey = (id: string) => setKeys((cur) => cur.map((s) => (s.id === id ? { ...s, dir: flip(s.dir) } : s)));
  const reset = () => setKeys(defaultSort());

  return { keys, click, shiftClick, remove, flip: flipKey, reset };
}

/** The four server-owned routing controls. Each writes through to the API and
 *  then refetches, so the table settles on what the proxy actually stored rather
 *  than on the click. `pin_manual` follows the pin — the proxy has no separate
 *  endpoint for it — so its write is a no-op and the value is applied with the
 *  pin. */
function useRoutingControls(keyId: string, model: string, data: RoutingData, onChanged: () => void) {
  const weight = useServerState<TimeWeight>(data.timeWeight, (value) => setTimeWeight(keyId, value).then(onChanged));
  const pinned = useServerState(data.pin, (provider) => setPin(keyId, model, provider).then(onChanged));
  const pinManual = useServerState(data.pinManual, () => Promise.resolve());

  const changeWeight = (value: TimeWeight) => weight.set(value);
  const changePin = (provider: string | null) => {
    pinned.set(provider);
    pinManual.set(provider !== null);
  };

  const writeError = weight.error || pinned.error || pinManual.error;
  return { weight, pinned, pinManual, changeWeight, changePin, writeError };
}

/** Measures providers through the API and reloads the table. One tag is the
 *  single-provider test; several is the batch test, which the proxy runs
 *  concurrently and reports once. The server's `testing` rows carry the run
 *  across a reload and to every other tenant; the local set covers only this
 *  tab, for the moment between the click and the job showing up in the payload.
 *  The server's instance-wide limits can also refuse the click, which is
 *  reported here rather than swallowed. */
function useTestRunner(keyId: string, model: string, data: RoutingData, onChanged: () => void) {
  const [testing, setTesting] = useState<Record<string, boolean>>({});
  const [refusal, setRefusal] = useState("");
  const serverTesting = useMemo(() => {
    const map: Record<string, boolean> = {};
    for (const row of data.rows) {
      if (row.testing) map[row.tag] = true;
    }
    return map;
  }, [data.rows]);
  const running = useMemo(() => ({ ...serverTesting, ...testing }), [serverTesting, testing]);

  async function run(tags: string[]) {
    if (tags.length === 0 || tags.some((tag) => running[tag])) return;
    setRefusal("");
    setTesting((cur) => {
      const next = { ...cur };
      for (const tag of tags) next[tag] = true;
      return next;
    });
    try {
      await startTest(keyId, model, tags.length === 1 ? tags[0] : undefined);
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) setRefusal("Another run is already measuring this model.");
      else if (err instanceof ApiError && err.status === 429) {
        setRefusal("Too many benchmark runs are in flight, or this model just ran. Try again in a few seconds.");
      }
      // The reload below still shows whatever the proxy recorded meanwhile.
    }
    onChanged();
    setTesting((cur) => {
      const next = { ...cur };
      for (const tag of tags) delete next[tag];
      return next;
    });
  }

  return { testing: running, run, refusal };
}

/** Re-fetches the model's ranked provider list through the API and reloads the
 *  table, so a provider that appeared or vanished since the catalog's last
 *  daily refresh shows up without waiting for the next request. The busy flag
 *  here covers only this tab's own click; the payload's `refreshing` carries the
 *  server's view of the job, so a reload or another tenant sees the same run. */
function useRefreshRunner(keyId: string, model: string, onChanged: () => void) {
  const [busy, setBusy] = useState(false);

  async function run() {
    if (busy || keyId === "" || model === "") return;
    setBusy(true);
    try {
      await refreshProviders(keyId, model);
    } catch {
      // The reload below still shows whatever the proxy recorded meanwhile.
    }
    onChanged();
    setBusy(false);
  }

  return { busy, run };
}

/** Fetches the full OpenRouter catalog into the picker through the API, then
 *  reloads the routing view so the model list reflects the additions. */
function useModelListRefresh(onChanged: () => void) {
  const [busy, setBusy] = useState(false);

  async function run() {
    if (busy) return;
    setBusy(true);
    try {
      await refreshModelList();
    } catch {
      // The reload below still shows whatever the catalog already held.
    }
    onChanged();
    setBusy(false);
  }

  return { busy, run };
}

function SortSummary({
  sort,
  onFlip,
  onRemove,
  onClear,
}: {
  sort: SortKey[];
  onFlip: (id: string) => void;
  onRemove: (id: string) => void;
  onClear: () => void;
}) {
  return (
    <div className="flex flex-wrap items-center gap-1 text-xs text-muted">
      sorted by
      {sort.map((s, i) => (
        <span key={s.id} className="inline-flex items-center gap-1 rounded border border-line bg-surface px-1.5 py-0.5">
          <span className="text-accent">{i + 1}</span>
          <button type="button" onClick={() => onFlip(s.id)} className="text-ink" title="Toggle direction">
            {labelFor(s.id)} {s.dir === "asc" ? "▲" : "▼"}
          </button>
          <button type="button" onClick={() => onRemove(s.id)} className="text-muted hover:text-ink" title="Remove">
            ×
          </button>
        </span>
      ))}
      <button type="button" onClick={onClear} className="ml-1 hover:text-ink">
        clear
      </button>
    </div>
  );
}
