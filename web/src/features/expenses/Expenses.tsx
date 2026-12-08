import { useMemo, useState } from "react";
import { Field } from "../../components/Field";
import { KeySelector } from "../../components/KeySelector";
import { Segmented } from "../../components/Segmented";
import { Card } from "../../components/Card";
import { Section } from "../../components/Section";
import { ResourceView } from "../../components/ResourceView";
import { BarChart, type BarDatum } from "../../components/BarChart";
import { ProjectionChart } from "../../components/ProjectionChart";
import { fetchExpenses } from "../../api/client";
import { useApi } from "../../api/useApi";
import {
  SPEND_WINDOWS,
  SPEND_WINDOW_LABELS,
  type DaySpend,
  type ExpenseData,
} from "../../api/types";
import { useKeys } from "../../state/app";
import { compactTokens, usd } from "../../lib/format";
import { dayLabel, dayOfMonthLabel, daysInMonth, monthKey, shiftMonth, summarize, type MonthStats } from "../../lib/month";

type Metric = "cost" | "tokens";

export function Expenses() {
  const { keyId } = useKeys();
  const resource = useApi((signal) => fetchExpenses(keyId, signal), [keyId], 5000);
  return (
    <ResourceView resource={resource} loading="Loading expenses…" error="The API is unreachable.">
      {(data) => <ExpensesView key={keyId} data={data} />}
    </ResourceView>
  );
}

function ExpensesView({ data }: { data: ExpenseData }) {
  const [metric, setMetric] = useState<Metric>("cost");

  const days = data.days;
  const latest = days[days.length - 1]?.day ?? "";
  const curKey = monthKey(latest);
  const prevKey = shiftMonth(curKey, -1);
  const cur = useMemo(() => summarize(days, curKey), [days, curKey]);
  const prev = useMemo(() => summarize(days, prevKey), [days, prevKey]);

  // The limit and the spend below it are the selected key's own: the per-key
  // credits poll runs with the token the traffic arrived on. A figure from an
  // earlier billing cycle cannot speak for this one, so the spend is used only
  // when the polled month matches.
  const keyLimit = data.budget > 0 ? data.budget : null;
  const keySpend = keyLimit !== null && data.creditMonth === curKey ? data.creditSpend : null;
  const used = keyLimit !== null && keySpend !== null ? (keySpend / keyLimit) * 100 : 0;
  const elapsed = cur.days;
  const projected = elapsed > 0 ? (cur.cost / elapsed) * daysInMonth(curKey) : 0;

  const bars = days.map((d) => ({
    label: dayLabel(d.day),
    value: metric === "cost" ? d.cost : d.tokens,
    caption: metric === "cost" ? compactTokens(d.tokens) : usd(d.cost),
  }));
  const recent = [...days].reverse().slice(0, 14);

  // Cumulative spend over the current month, in day order, for the projection.
  const monthDays = days.filter((d) => monthKey(d.day) === curKey);
  const cumulative = monthDays.reduce<number[]>((acc, d) => {
    acc.push((acc[acc.length - 1] ?? 0) + d.cost);
    return acc;
  }, []);
  const totalDays = daysInMonth(curKey);

  return (
    <div className="flex flex-col gap-4">
      <Card>
        <Field label="Key">
          <KeySelector className="w-56" />
        </Field>
      </Card>

      <SummaryCard
        cur={cur}
        used={used}
        elapsed={elapsed}
        curKey={curKey}
        projected={projected}
        budget={keyLimit}
        keySpend={keySpend}
      />

      <div className="grid gap-4 lg:grid-cols-3">
        <SpendWindows windows={data.windows} />
        <MonthsPanel cur={cur} prev={prev} recent={recent} />
      </div>

      <DailySpend bars={bars} metric={metric} onChange={setMetric} />

      <Projection
        cumulative={cumulative}
        totalDays={totalDays}
        projected={projected}
        curKey={curKey}
      />
    </div>
  );
}

/** The month-to-date summary: the key's totals and projection, plus the
 *  account's monthly limit and spend when OpenRouter reports one. */
function SummaryCard({
  cur,
  used,
  elapsed,
  curKey,
  projected,
  budget,
  keySpend,
}: {
  cur: MonthStats;
  used: number;
  elapsed: number;
  curKey: string;
  projected: number;
  /** The selected key's OpenRouter monthly limit, or null when none is reported. */
  budget: number | null;
  /** The key's spend this billing month, or null when the polled figure
   *  belongs to another cycle. */
  keySpend: number | null;
}) {
  return (
    <section className="rounded-lg border border-line bg-raised/60 p-4">
      <div className="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-2">
        <h2 className="text-xs uppercase tracking-wider text-muted">Expenses</h2>
        <div className="flex flex-wrap items-baseline gap-x-6 gap-y-1 text-xs">
          <span className="text-muted">
            median/day <span className="tabular-nums text-ink">{usd(cur.medCost)}</span>
          </span>
          <span className="text-muted">
            projected month <span className="tabular-nums text-ink">{usd(projected, 0)}</span>
          </span>
          <span className="text-muted">
            {elapsed}/{daysInMonth(curKey)} days
          </span>
        </div>
      </div>

      <div className="mt-3 flex flex-wrap items-baseline gap-3">
        <span className="tabular-nums text-2xl text-ink">{usd(cur.cost, 0)}</span>
        {budget !== null && <span className="text-xs text-muted">this key</span>}
      </div>

      {budget !== null && (
        <div className="mt-3">
          <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-xs">
            <span className="uppercase tracking-wider text-muted">OpenRouter</span>
            {keySpend !== null ? (
              <>
                <span className="tabular-nums text-ink">{usd(keySpend)}</span>
                <span className="text-muted">/ {usd(budget, 0)}</span>
                <span className="text-muted">{used.toFixed(0)}%</span>
              </>
            ) : (
              <span className="text-muted">limit {usd(budget, 0)} — this month's spend not reported yet</span>
            )}
          </div>
          {keySpend !== null && (
            <div className="relative mt-2 h-3 overflow-hidden rounded bg-surface">
              <div className="h-full rounded bg-accent" style={{ width: `${Math.min(100, used)}%` }} />
              {[25, 50, 75].map((tick) => (
                <span key={tick} className="absolute top-0 h-full w-px bg-line" style={{ left: `${tick}%` }} />
              ))}
            </div>
          )}
        </div>
      )}
    </section>
  );
}

/** Per-model spend over the rolling 1m/10m/60m/8h windows. */
function SpendWindows({ windows }: { windows: ExpenseData["windows"] }) {
  return (
    <Section title="Spend windows" className="rounded-lg border border-line bg-raised/60 p-4 lg:col-span-2">
      <table className="mt-3 w-full table-fixed border-collapse text-sm leading-tight">
        <colgroup>
          <col className="w-72" />
          {SPEND_WINDOWS.map((key) => (
            <col key={key} className="w-24" />
          ))}
        </colgroup>
        <thead>
          <tr className="text-xs text-muted">
            <th className="border-b border-line pb-1 text-left font-normal">Provider</th>
            {SPEND_WINDOWS.map((key) => (
              <th key={key} className="border-b border-l border-line pb-1 text-center font-normal">
                {SPEND_WINDOW_LABELS[key]}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {windows.map((group) => (
            <GroupRows key={group.model} model={group.model} providers={group.providers} />
          ))}
        </tbody>
      </table>
    </Section>
  );
}

/** This and last month's totals, plus the last two weeks of daily spend. */
function MonthsPanel({ cur, prev, recent }: { cur: MonthStats; prev: MonthStats; recent: DaySpend[] }) {
  return (
    <section className="rounded-lg border border-line bg-raised/60 p-4">
      <Section title="Months">
        <table className="mt-3 w-full table-fixed border-collapse text-sm leading-tight">
          <colgroup>
            <col className="w-20" />
            <col className="w-24" />
            <col className="w-24" />
            <col className="w-24" />
          </colgroup>
          <thead>
            <tr className="text-xs text-muted">
              <th className="border-b border-line pb-1 text-left font-normal">Month</th>
              <th className="border-b border-l border-line pb-1 pr-2 text-right font-normal">Cost</th>
              <th className="border-b border-l border-line pb-1 pr-2 text-right font-normal">Tokens</th>
              <th className="border-b border-l border-line pb-1 pr-2 text-right font-normal">Med/day</th>
            </tr>
          </thead>
          <tbody>
            <MonthRow label="This m" stats={cur} />
            <MonthRow label="Last m" stats={prev} />
          </tbody>
        </table>
      </Section>

      <Section title="Recent days" className="mt-5">
        <table className="mt-2 w-full table-fixed border-collapse text-sm leading-tight">
          <colgroup>
            <col className="w-20" />
            <col className="w-24" />
            <col className="w-24" />
          </colgroup>
          <tbody>
            {recent.map((d) => (
              <tr key={d.day} className="text-muted hover:bg-line">
                <td className="py-0.5 text-left">{dayLabel(d.day)}</td>
                <td className="border-l border-line py-0.5 pr-2 text-right tabular-nums text-ink">{usd(d.cost)}</td>
                <td className="border-l border-line py-0.5 pr-2 text-right tabular-nums">{compactTokens(d.tokens)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </Section>
    </section>
  );
}

/** The daily bar chart, switchable between cost and tokens. */
function DailySpend({
  bars,
  metric,
  onChange,
}: {
  bars: BarDatum[];
  metric: Metric;
  onChange: (metric: Metric) => void;
}) {
  return (
    <section className="rounded-lg border border-line bg-raised/60 p-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-xs uppercase tracking-wider text-muted">Daily spend</h2>
        <Segmented
          ariaLabel="Chart metric"
          value={metric}
          onChange={onChange}
          options={[
            { value: "cost", label: "Cost" },
            { value: "tokens", label: "Tokens" },
          ]}
        />
      </div>
      <div className="mt-4">
        <BarChart
          data={bars}
          format={(v) => (metric === "cost" ? usd(v) : compactTokens(v))}
          unit={metric === "cost" ? "USD / day" : "m tok / day"}
          ariaLabel="Daily spend chart"
        />
      </div>
    </section>
  );
}

/** The key's cumulative month spend and where its current pace lands. The
 *  account's monthly limit is not drawn here: it counts every key's traffic,
 *  while this line is one key's. */
function Projection({
  cumulative,
  totalDays,
  projected,
  curKey,
}: {
  cumulative: number[];
  totalDays: number;
  projected: number;
  curKey: string;
}) {
  return (
    <section className="rounded-lg border border-line bg-raised/60 p-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-xs uppercase tracking-wider text-muted">Projection</h2>
        {projected > 0 && <span className="text-xs text-ink">Projected {usd(projected, 0)}</span>}
      </div>
      <div className="mt-4">
        <ProjectionChart
          actual={cumulative}
          totalDays={totalDays}
          projectedFinal={projected}
          format={(v) => usd(v, 0)}
          dayLabel={(day) => dayOfMonthLabel(curKey, day)}
          unit="USD / month"
        />
      </div>
      <div className="mt-2 flex flex-wrap items-center gap-4 text-[11px] text-muted">
        <span className="inline-flex items-center gap-1">
          <span className="inline-block h-2 w-3 rounded-sm bg-accent/60" /> actual
        </span>
        <span className="inline-flex items-center gap-1">
          <span className="inline-block h-0 w-3 border-t-2 border-dashed border-accent/70" /> projected
        </span>
      </div>
    </section>
  );
}

function GroupRows({
  model,
  providers,
}: {
  model: string;
  providers: ExpenseData["windows"][number]["providers"];
}) {
  return (
    <>
      <tr>
        <td colSpan={SPEND_WINDOWS.length + 1} className="border-b border-line pt-3 pb-1 text-left text-ink">
          {model}
        </td>
      </tr>
      {providers.map((p) => (
        <tr key={p.provider} className="hover:bg-line">
          <td className="py-1 pl-4 text-left text-muted">{p.provider}</td>
          {SPEND_WINDOWS.map((key) => {
            const value = p.spend[key];
            return (
              <td key={key} className="border-l border-line py-1 text-center tabular-nums text-ink">
                {value > 0 ? usd(value, 4) : ""}
              </td>
            );
          })}
        </tr>
      ))}
    </>
  );
}

function MonthRow({ label, stats }: { label: string; stats: MonthStats }) {
  const empty = stats.cost <= 0 && stats.tokens <= 0;
  return (
    <tr className="hover:bg-line">
      <td className="py-0.5 text-left text-muted">{label}</td>
      <td className="border-l border-line py-0.5 pr-2 text-right tabular-nums text-ink">{empty ? "" : usd(stats.cost, 0)}</td>
      <td className="border-l border-line py-0.5 pr-2 text-right tabular-nums text-ink">
        {empty ? "" : compactTokens(stats.tokens)}
      </td>
      <td className="border-l border-line py-0.5 pr-2 text-right tabular-nums text-ink">{empty ? "" : usd(stats.medCost, 0)}</td>
    </tr>
  );
}

