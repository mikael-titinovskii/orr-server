import { useEffect, useState } from "react";
import { useKeys, useSession, useStopwatch, type StopwatchRow } from "../../state/app";
import { fetchLogSummary } from "../../api/client";
import type { LogSummary } from "../../api/types";
import { useApi } from "../../api/useApi";
import { blankZero, clockTime } from "../../lib/format";
import { Field } from "../../components/Field";
import { KeySelector } from "../../components/KeySelector";
import { Combobox } from "../../components/Combobox";
import { modelOptions, stopwatchScope } from "./session";


const MAX_ROWS = 7;

/** Compact duration: 12.3s under a minute, then mmmss and hmm. */
function formatElapsed(ms: number): string {
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  const hours = Math.floor(ms / 3_600_000);
  const mins = Math.floor(ms / 60_000) % 60;
  const secs = Math.floor(ms / 1000) % 60;
  if (hours > 0) return `${hours}h${String(mins).padStart(2, "0")}m`;
  return `${mins}m${String(secs).padStart(2, "0")}s`;
}

/** Share of the row's output tokens spent on reasoning; blank when the provider
 *  reported none. */
function thinkPercent(row: StopwatchRow): string {
  if (row.completion <= 0 || row.think <= 0) return "";
  return `${Math.min(100, Math.round((row.think / row.completion) * 100))}%`;
}

/** The page's two reads in one place: the traffic since the session started and
 *  the models the picker offers, both from the log summary. */
function useStopwatchRead(keyId: string, model: string, startedAt: number) {
  const summary = useApi<LogSummary>(
    (signal) => fetchLogSummary({ key: keyId, model, since: startedAt }, signal),
    [keyId, model, startedAt],
    2000,
  );
  // The models this key has sent requests for are the only ones a session can
  // measure, so they are what the picker offers.
  const models = modelOptions(summary.data?.models ?? [], model);
  return { summary, models };
}

/** Times a session and accumulates the traffic that lands while it runs. Both
 *  halves are scoped to the signed-in user, the selected key and the selected
 *  model, so a key or model keeps its own sessions and its own reading. */
export function Stopwatch() {
  const { keyId } = useKeys();
  const { user } = useSession();
  const { stopwatchFor, toggleStopwatch, setStopwatchTotals, stopwatchModels, selectStopwatchModel } = useStopwatch();
  const model = stopwatchModels[keyId] ?? "";
  // The scope is a session list's whole identity; "" for the model times every
  // model of the key.
  const scope = stopwatchScope(user?.email ?? "", keyId, model);
  const stopwatch = stopwatchFor(scope);
  const [now, setNow] = useState(() => Date.now());
  const current = stopwatch.rows.at(-1);

  // A running session's totals are measured from the traffic after it started;
  // a stopped one keeps the totals it already had. The read is an aggregate, so
  // the page no longer downloads the log to count it.
  const startedAt = stopwatch.running && current ? current.startedAt : 0;
  const { summary, models } = useStopwatchRead(keyId, model, startedAt);

  useEffect(() => {
    if (!stopwatch.running || !summary.data) return;
    setStopwatchTotals(scope, summary.data.totals);
  }, [summary.data, stopwatch.running, setStopwatchTotals, scope]);

  useEffect(() => {
    if (!stopwatch.running) return;
    const timer = setInterval(() => setNow(Date.now()), 100);
    return () => clearInterval(timer);
  }, [stopwatch.running]);

  // The terminal dashboard starts and stops on "s"; keep that here, on the scope
  // the page is showing.
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      const typing = event.target instanceof HTMLInputElement || event.target instanceof HTMLTextAreaElement;
      if (event.key === "s" && !typing && !event.metaKey && !event.ctrlKey && !event.altKey) {
        event.preventDefault();
        toggleStopwatch(scope);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [toggleStopwatch, scope]);

  const elapsed = current ? (current.stoppedAt ?? now) - current.startedAt : 0;
  const rows = [...stopwatch.rows].reverse().slice(0, MAX_ROWS);

  return (
    <div className="flex max-w-3xl flex-col gap-4">
      <section className="rounded-lg border border-line bg-raised/60 p-4">
        <div className="flex flex-wrap items-end gap-x-5 gap-y-4">
          <Field label="Key">
            <KeySelector className="w-56" />
          </Field>
          <Field label="Model" hint="A session counts only this model's requests">
            <Combobox
              ariaLabel="Model"
              className="w-72"
              value={model}
              onChange={(value) => selectStopwatchModel(keyId, value)}
              placeholder="All models"
              options={[{ value: "", label: "All models" }, ...models.map((value) => ({ value, label: value }))]}
            />
          </Field>
        </div>

        <div className="mt-4 flex flex-wrap items-center gap-x-6 gap-y-3">
          <div>
            <h2 className="text-xs uppercase tracking-wider text-muted">Elapsed</h2>
            <div className="mt-1 flex items-baseline gap-3">
              <span className="tabular-nums text-4xl text-ink">{current ? formatElapsed(elapsed) : "0.0s"}</span>
              {stopwatch.running && (
                <span className="inline-flex items-center gap-1.5 text-[11px] text-accent">
                  <span className="inline-block h-2 w-2 animate-spin rounded-full border-2 border-accent/30 border-t-accent" />
                  running
                </span>
              )}
            </div>
          </div>

          <button
            type="button"
            onClick={() => toggleStopwatch(scope)}
            className={`ml-auto rounded-md border px-4 py-2 text-sm ${
              stopwatch.running
                ? "border-danger/50 bg-danger/10 text-danger hover:bg-danger/20"
                : "border-accent/50 bg-accent/10 text-accent hover:bg-accent/20"
            }`}
          >
            {stopwatch.running ? "Stop" : "Start"}
          </button>
        </div>

        <div className="mt-4 flex flex-wrap items-baseline gap-x-6 gap-y-2 text-xs">
          <span className="text-muted">
            spent <span className="tabular-nums text-ink">${(current?.cost ?? 0).toFixed(4)}</span>
          </span>
          <span className="text-muted">
            tokens <span className="tabular-nums text-ink">{blankZero(current?.tokens ?? 0) || "—"}</span>
          </span>
          <span className="text-muted">
            think <span className="tabular-nums text-ink">{current ? thinkPercent(current) || "—" : "—"}</span>
          </span>
        </div>

        <p className="mt-4 text-[11px] text-muted">
          Press <span className="text-ink">s</span> or use the button. Spend and tokens are measured from the{" "}
          {model === "" ? "requests" : <span className="text-ink">{model}</span>} that complete while it runs. Each key
          and model keeps its own sessions; they are held in memory, so a reload clears them.
        </p>
      </section>

      <SessionTable rows={rows} now={now} total={stopwatch.rows.length} />
    </div>
  );
}

/** The recent-session table plus the "showing N of M" note. */
function SessionTable({ rows, now, total }: { rows: StopwatchRow[]; now: number; total: number }) {
  return (
    <>
      <section className="overflow-hidden rounded-lg border border-line">
        <table className="w-full table-fixed border-collapse text-sm">
          <colgroup>
            <col className="w-24" />
            <col className="w-24" />
            <col className="w-28" />
            <col />
            <col className="w-20" />
          </colgroup>
          <thead>
            <tr className="border-b border-line bg-raised text-xs text-muted">
              <th className="px-3 py-2 text-left font-normal">Started</th>
              <th className="px-3 py-2 text-right font-normal">Time</th>
              <th className="px-3 py-2 text-right font-normal">Spent</th>
              <th className="px-3 py-2 text-right font-normal">Tok</th>
              <th className="px-3 py-2 text-right font-normal">Think%</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={row.id} className={`hover:bg-line ${row.stoppedAt === null ? "text-ink" : "text-muted"}`}>
                <td className="px-3 py-1.5 text-left tabular-nums">{clockTime(row.startedAt)}</td>
                <td className="px-3 py-1.5 text-right tabular-nums text-ink">
                  {formatElapsed((row.stoppedAt ?? now) - row.startedAt)}
                </td>
                <td className="px-3 py-1.5 text-right tabular-nums text-ink">${row.cost.toFixed(4)}</td>
                <td className="px-3 py-1.5 text-right tabular-nums">{blankZero(row.tokens)}</td>
                <td className="px-3 py-1.5 text-right tabular-nums">{thinkPercent(row)}</td>
              </tr>
            ))}
            {rows.length === 0 && (
              <tr>
                <td colSpan={5} className="px-3 py-6 text-center text-muted">
                  No sessions yet.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </section>

      {total > MAX_ROWS && (
        <p className="text-[11px] text-muted">
          Showing the newest {MAX_ROWS} of {total} sessions.
        </p>
      )}
    </>
  );
}
