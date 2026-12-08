import { PREDICTION_DAYS, type RoutingData, type TimeWeight } from "../../api/types";
import { Segmented } from "../../components/Segmented";
import { Field, Stat } from "../../components/Field";
import { Combobox } from "../../components/Combobox";
import { RangeSlider } from "../../components/RangeSlider";
import { KeySelector } from "../../components/KeySelector";
import { Card } from "../../components/Card";
import { Chip } from "../../components/Chip";
import { usd } from "../../lib/format";
import { NUMERIC_COLUMNS, labelFor, type Column } from "./columns";
import { rangeLabel } from "./filters";
import { FavoritesRow } from "./ModelTabs";

export function HeaderCard({
  model,
  onModelChange,
  favorites,
  onToggleFavorite,
  onRefreshList,
  refreshingList,
  data,
}: {
  model: string;
  onModelChange: (model: string) => void;
  /** The starred models for this key, in the order they were added. */
  favorites: string[];
  onToggleFavorite: (model: string) => void;
  onRefreshList: () => void;
  refreshingList: boolean;
  data: RoutingData;
}) {
  const favorite = favorites.includes(model);
  return (
    <Card className="flex flex-col gap-3">
      <div className="flex flex-wrap items-end gap-x-5 gap-y-4">
        <Field label="Key">
          <KeySelector className="w-56" />
        </Field>
        <Field label="Model">
          <div className="flex items-center gap-2">
            <Combobox
              ariaLabel="Model"
              className="w-72"
              value={model}
              onChange={onModelChange}
              placeholder="Select model"
              options={data.models.map((m) => ({ value: m, label: m }))}
            />
            <button
              type="button"
              onClick={() => onToggleFavorite(model)}
              disabled={model === ""}
              aria-pressed={favorite}
              aria-label={favorite ? "Remove from favorites" : "Add to favorites"}
              title={favorite ? "Remove from favorites" : "Add to favorites"}
              className={`rounded-md border px-2 py-1.5 text-xs leading-none disabled:cursor-not-allowed disabled:opacity-50 ${
                favorite ? "border-accent/50 bg-accent/10 text-accent" : "border-line bg-surface text-muted hover:text-ink"
              }`}
            >
              {favorite ? "★" : "☆"}
            </button>
          </div>
        </Field>
        <Field label="Model list" hint="Fetch the full OpenRouter catalog into the picker">
          <button
            type="button"
            onClick={onRefreshList}
            disabled={refreshingList}
            className="rounded-md border border-line bg-raised px-2 py-1 text-xs text-muted hover:text-ink disabled:cursor-not-allowed disabled:opacity-50"
          >
            {refreshingList ? "Refreshing…" : "Refresh list"}
          </button>
        </Field>
      </div>

      <Field label="Favorites" hint="Star a model from the picker; click one here to preselect it, × to unstar">
        <FavoritesRow models={favorites} current={model} onSelect={onModelChange} onRemove={onToggleFavorite} />
      </Field>
    </Card>
  );
}

export function ControlsCard({
  weight,
  changeWeight,
  dayIndex,
  setDayIndex,
  month,
}: {
  weight: TimeWeight;
  changeWeight: (value: TimeWeight) => void;
  dayIndex: number;
  setDayIndex: (index: number) => void;
  month: number;
}) {
  return (
    <Card className="flex flex-wrap items-end gap-x-5 gap-y-4">
      <Field label="Speed / price" hint="How the ranking trades price against speed">
        <Segmented
          ariaLabel="Speed / price"
          value={weight}
          onChange={changeWeight}
          options={[
            { value: "price", label: "Price" },
            { value: "balanced", label: "Balanced" },
            { value: "performance", label: "Performance" },
          ]}
        />
      </Field>

      <Divider />

      <Field
        label={`Prediction · ${PREDICTION_DAYS[dayIndex]}m/d ${formatMonth(PREDICTION_DAYS[dayIndex])}`}
        hint="Projected cost at this daily token volume"
      >
        <div className="flex h-[30px] items-center gap-2">
          <select
            value={dayIndex}
            onChange={(e) => setDayIndex(Number(e.target.value))}
            aria-label="Daily token volume"
            className="rounded-md border border-line bg-surface px-2 py-1.5 text-xs text-ink"
          >
            {PREDICTION_DAYS.map((millions, index) => (
              <option key={millions} value={index}>
                {millions}m/d
              </option>
            ))}
          </select>
          <Stat label="1h" value={usd(month / 160, 2)} />
          <Stat label="8h" value={usd(month / 20, 2)} />
          <Stat label="20d" value={usd(month, 0)} />
        </div>
      </Field>
    </Card>
  );
}

export function PinCard({
  data,
  pinManual,
  pinned,
  selectedTag,
  onPin,
  onTestAll,
  testRunning,
  onRefresh,
  refreshing,
}: {
  data: RoutingData;
  pinManual: boolean;
  pinned: string | null;
  selectedTag: string | undefined;
  onPin: (provider: string | null) => void;
  onTestAll: () => void;
  /** True while any provider test is measuring this model, this tab's click or
   *  one another tenant started. */
  testRunning: boolean;
  onRefresh: () => void;
  refreshing: boolean;
}) {
  return (
    <Card>
      <Field label="Pin" hint="Auto lets orr choose from measurements; Manual pins the selected provider">
        <div className="flex items-center gap-3">
          <button
            type="button"
            onClick={onTestAll}
            disabled={testRunning}
            className="rounded-md border border-line bg-raised px-2 py-1 text-xs text-muted hover:text-ink disabled:cursor-not-allowed disabled:opacity-50"
          >
            Test all
          </button>
          <button
            type="button"
            onClick={onRefresh}
            disabled={refreshing}
            className="inline-flex items-center gap-1.5 rounded-md border border-line bg-raised px-2 py-1 text-xs text-muted hover:text-ink disabled:cursor-not-allowed disabled:opacity-50"
          >
            {refreshing && <span className="h-3 w-3 animate-spin rounded-full border-2 border-line border-t-accent" />}
            {refreshing ? "Refreshing…" : "Refresh providers"}
          </button>
          <Segmented
            ariaLabel="Pin mode"
            value={pinManual ? "manual" : "auto"}
            onChange={(mode) => onPin(mode === "auto" ? null : (selectedTag ?? null))}
            options={[
              { value: "auto", label: "Auto" },
              { value: "manual", label: "Manual" },
            ]}
          />
          {pinManual && pinned ? (
            <span className="inline-flex items-center gap-1 rounded-md border border-accent/40 bg-accent/10 px-2 py-1 text-xs text-ink">
              <span className="text-accent">◆</span>
              {pinned}
              <span className="text-muted">manual</span>
            </span>
          ) : (
            <span className="inline-flex items-center gap-1 rounded-md border border-line bg-surface px-2 py-1 text-xs">
              <span className="text-accent">◇</span>
              <span className="text-ink">{data.auto ?? "nothing measured"}</span>
              {data.auto && <span className="text-muted">auto · {data.autoTtl}</span>}
            </span>
          )}
        </div>
      </Field>
    </Card>
  );
}

export function FilterCard({
  rangeCol,
  onRangeCol,
  domain,
  lowValue,
  highValue,
  onRange,
  filterColumn,
  activeRanges,
  onClearRange,
  onClearAll,
}: {
  rangeCol: string;
  onRangeCol: (id: string) => void;
  domain: [number, number];
  lowValue: number;
  highValue: number;
  onRange: (low: number, high: number) => void;
  filterColumn: Column;
  activeRanges: { id: string; min: string; max: string }[];
  onClearRange: (id: string) => void;
  onClearAll: () => void;
}) {
  return (
    <Card className="flex flex-wrap items-center gap-x-4 gap-y-2">
      <span className="text-[10px] uppercase tracking-wider text-muted">Filter</span>
      <Combobox
        ariaLabel="Filter column"
        className="w-36"
        value={rangeCol}
        onChange={onRangeCol}
        options={NUMERIC_COLUMNS.map((c) => ({ value: c.id, label: c.label }))}
      />
      <RangeSlider
        domainMin={domain[0]}
        domainMax={domain[1]}
        low={lowValue}
        high={highValue}
        onChange={onRange}
        format={filterColumn.format}
        ariaLabel={filterColumn.label}
      />

      {activeRanges.length > 0 && (
        <div className="flex flex-wrap items-center gap-1">
          {activeRanges.map((r) => (
            <Chip key={r.id} label={`${labelFor(r.id)} ${rangeLabel(r.min, r.max)}`} onRemove={() => onClearRange(r.id)} />
          ))}
          <button type="button" onClick={onClearAll} className="ml-1 text-xs text-muted hover:text-ink">
            clear
          </button>
        </div>
      )}
    </Card>
  );
}

function Divider() {
  return <span aria-hidden className="hidden self-stretch border-l border-line lg:block" />;
}

function formatMonth(millions: number): string {
  const perMonth = millions * 20;
  return perMonth >= 1000 ? `${(perMonth / 1000).toFixed(perMonth % 1000 === 0 ? 0 : 1)}b/m` : `${perMonth}m/m`;
}
