import { useEffect, useMemo, useRef, useState } from "react";
import { fetchModelCatalog } from "../../api/client";
import { useApi, type Resource } from "../../api/useApi";
import { Card } from "../../components/Card";
import { group } from "../../lib/format";
import type { ModelCatalogData, ModelCatalogRow } from "../../api/types";
import { nextSort, sortModels, type Sort, type SortKey } from "./sort";
import { ModelRow, ageDays } from "./ModelRow";

/** The models in OpenRouter's latest public daily top 50, with the provider
 *  trend and age that answer "is this model growing or fading?". Provider
 *  history comes from the dthinkr/openrouter-uptime archive; the token share
 *  from OpenRouter's rankings dataset. */

export function Models() {
  const resource = useApi((signal) => fetchModelCatalog(signal), [], 15000);
  usePendingRefetch(resource);
  if (resource.data === null) {
    return resource.error ? <p className="text-sm text-muted">The API is unreachable.</p> : <ModelsLoading />;
  }
  return <ModelsView data={resource.data} />;
}

/** The first-load skeleton: the same card and table shape, pulsing in a wave so
 *  the page has a loading state instead of appearing out of nowhere. */
function ModelsLoading() {
  const widths = ["80%", "45%", "90%", "35%", "25%", "30%", "30%", "55%"];
  return (
    <div className="flex flex-col gap-4" role="status" aria-busy="true">
      <span className="sr-only">Loading models…</span>
      <Card className="flex flex-wrap items-center gap-x-6 gap-y-3">
        <div className="flex flex-col gap-1.5">
          <div className="h-2.5 w-16 animate-pulse rounded bg-raised" />
          <div className="h-4 w-10 animate-pulse rounded bg-raised" />
        </div>
        <div className="flex flex-col gap-1.5">
          <div className="h-2.5 w-28 animate-pulse rounded bg-raised" />
          <div className="h-4 w-10 animate-pulse rounded bg-raised" />
        </div>
        <div className="ml-auto h-9 w-56 animate-pulse rounded-md bg-raised" />
      </Card>
      <div className="overflow-hidden rounded-lg border border-line">
        <div className="grid grid-cols-8 gap-4 border-b border-line bg-raised px-3 py-2">
          {widths.map((width, index) => (
            <div key={index} className="h-2.5 animate-pulse rounded bg-line" style={{ width }} />
          ))}
        </div>
        {Array.from({ length: 9 }, (_, row) => (
          <div
            key={row}
            className="grid grid-cols-8 items-center gap-4 border-b border-line/60 px-3 py-3 last:border-0"
          >
            {widths.map((width, col) => (
              <div
                key={col}
                className={`animate-pulse rounded bg-raised ${col === 2 ? "h-8" : "h-3"}`}
                style={{ width, animationDelay: `${(row * 60 + col * 40) % 600}ms` }}
              />
            ))}
          </div>
        ))}
      </div>
    </div>
  );
}

/** The catalog, the archive, and the token ranking all fill lazily on the first
 *  read. Ask again on a bounded doubling timer instead of waiting out the 15 s
 *  poll; once nothing is pending, the effect stops re-arming. */

function usePendingRefetch(resource: Resource<ModelCatalogData>) {
  const attempts = useRef(0);
  const { data, reload } = resource;
  useEffect(() => {
    const pending = data ? data.catalogPending || data.usagePending || data.historyPending : false;
    if (!pending) {
      attempts.current = 0;
      return;
    }
    if (attempts.current >= 4) return;
    const delay = Math.min(1000 * 2 ** attempts.current, 8000);
    const timer = window.setTimeout(() => {
      attempts.current += 1;
      reload();
    }, delay);
    return () => window.clearTimeout(timer);
  }, [data, reload]);
}

const COLUMNS: { key: SortKey; label: string; align: "left" | "right" | "center"; hint: string }[] = [
  { key: "name", label: "Model", align: "left", hint: "The OpenRouter model id and its display name" },
  {
    key: "providers",
    label: "Providers",
    align: "center",
    hint: "Providers OpenRouter currently lists; blank while the proxy has not fetched that model's endpoint list",
  },
  {
    key: "trend",
    label: "Providers trend",
    align: "center",
    hint: "Provider count across the archived window: the last day minus the first. Blank until two days are known",
  },
  { key: "age", label: "Model age", align: "center", hint: "When the model entered OpenRouter's catalog" },
  {
    key: "rank",
    label: "Rank",
    align: "center",
    hint: "Position in the daily public top 50",
  },
  {
    key: "rankChange7d",
    label: "Rank change 7d",
    align: "center",
    hint: "Rank movement over the previous 7 days; positive means it climbed",
  },
  {
    key: "rankChange30d",
    label: "Rank change 30d",
    align: "center",
    hint: "Rank movement over the previous 30 days; positive means it climbed",
  },
  {
    key: "share",
    label: "Share",
    align: "center",
    hint: "Share of that day's public OpenRouter token traffic; only the public top 50 have a row",
  },
];

const COLUMN_WIDTHS: Record<SortKey, string> = {
  name: "w-[12.5%]",
  providers: "w-[12.5%]",
  trend: "w-[12.5%]",
  age: "w-[12.5%]",
  rank: "w-[12.5%]",
  rankChange7d: "w-[12.5%]",
  rankChange30d: "w-[12.5%]",
  share: "w-[12.5%]",
};

function ModelsView({ data }: { data: ModelCatalogData }) {
  const [query, setQuery] = useState("");
  const [sort, setSort] = useState<Sort>({ key: "providers", dir: "desc" });
  const needle = query.trim().toLowerCase();

  const visible = useMemo(
    () =>
      data.models.filter(
        (row) => needle === "" || row.id.toLowerCase().includes(needle) || row.name.toLowerCase().includes(needle),
      ),
    [data.models, needle],
  );
  const rows = useMemo(() => sortModels(visible, sort), [visible, sort]);
  // Bars are scaled per column over the rows currently in view, so filtering
  // rescales the picture rather than leaving invisible slivers.
  const maxima = useMemo(
    () => ({
      providers: maxOf(visible, (row) => row.providers),
      age: maxOf(visible, (row) => ageDays(row.created)),
      share: maxOf(visible, (row) => row.tokenShare),
    }),
    [visible],
  );
  const counted = data.models.filter((row) => row.providers !== null).length;
  const pendingNotes = [
    data.catalogPending ? "Metadata is still loading." : "",
    data.usagePending ? "OpenRouter's token ranking is still loading; the table is unfiltered." : "",
    data.historyPending ? "Provider history is still filling in." : "",
  ].filter(Boolean);

  return (
    <div className="flex flex-col gap-4">
      <Card className="flex flex-wrap items-center gap-x-6 gap-y-3">
        <Stat label="Models" value={compactCount(data.models.length)} />
        <Stat label="With provider counts" value={compactCount(counted)} />
        <input
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          placeholder="Filter models…"
          aria-label="Filter models"
          className="ml-auto w-56 rounded-md border border-line bg-surface px-2 py-1.5 text-base text-ink outline-none placeholder:text-muted focus:border-accent"
        />
        {pendingNotes.map((note) => (
          <p key={note} className="w-full text-sm text-muted">
            {note}
          </p>
        ))}
      </Card>

      <div className="w-full overflow-x-auto rounded-lg border border-line">
        <table className="w-full min-w-[1200px] table-fixed border-collapse text-base">
          <thead>
            <tr className="border-b border-line bg-raised text-xs uppercase tracking-wider text-muted">
              {COLUMNS.map((column) => (
                <th
                  key={column.key}
                  className={`whitespace-nowrap px-3 py-2 font-normal ${
                    column.align === "center" ? "text-center" : "text-left"
                  } ${COLUMN_WIDTHS[column.key]}`}
                >
                  <button
                    type="button"
                    onClick={() => setSort((current) => nextSort(current, column.key))}
                    className={sort.key === column.key ? "text-ink" : "hover:text-ink"}
                    title={column.hint}
                  >
                    {column.label}
                    {sort.key === column.key ? (sort.dir === "asc" ? " ▲" : " ▼") : ""}
                  </button>
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <ModelRow key={row.id} row={row} maxima={maxima} />
            ))}
            {rows.length === 0 && (
              <tr>
                <td colSpan={COLUMNS.length} className="px-3 py-3 text-muted">
                  {data.usagePending ? "Waiting for OpenRouter's token ranking…" : "No models match."}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      <p className="text-xs text-muted">
        Provider history:{" "}
        <a
          href="https://github.com/dthinkr/openrouter-uptime"
          target="_blank"
          rel="noreferrer"
          className="underline hover:text-ink"
        >
          dthinkr/openrouter-uptime
        </a>{" "}
        (MIT). Token share: Source: OpenRouter (openrouter.ai/rankings), as of {data.usageDay || "…"}. Only models in
        the public top 50 of each day have a share.
      </p>
    </div>
  );
}

/** A one-click clipboard copy of the canonical model name. It acknowledges the
 *  copy for a moment, and stays silent when the browser refuses clipboard
 *  access (an insecure origin, or a denied permission). */

/** The daily leaderboard position plus its seven-day movement. A climb is
 *  accent, a fall danger; an unchanged rank shows only the position. */

/** The rank cell's tooltip: the position, the seven-day movement, and the raw
 *  token volume that produced the rank. */

/** A right-aligned value with a faint bar behind it, scaled to its column's
 *  largest row. The bar fills from the left; the number stays legible on top. */

/** A sparkline over the archived days plus the window's change. A flat or
 *  missing window still draws when there are two points; the delta is blank
 *  when nothing changed or the model has only one day. */

/** Age in days, blank for an unknown or future created date. */

/** Age as a compact span: days under two months, months under two years, then
 *  years. Blank for an unknown created date. */

/** The largest value a column's bar scales against; 0 when no row has one. */

function maxOf(rows: ModelCatalogRow[], pick: (row: ModelCatalogRow) => number | null): number {
  let max = 0;
  for (const row of rows) {
    const value = pick(row);
    if (value !== null && value > max) max = value;
  }
  return max;
}

/** Share as a percentage; blank when the model had no ranked row. */

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex flex-col gap-1">
      <span className="text-xs uppercase tracking-wider text-muted">{label}</span>
      <span className="text-base text-ink">{value}</span>
    </div>
  );
}

function compactCount(value: number): string {
  return value >= 1000 ? `${(value / 1000).toFixed(1).replace(/\.0$/, "")}k` : group(value);
}
