import { Fragment } from "react";
import { Pager } from "../../components/Pager";
import type { GuardAllow, GuardEvent } from "../../api/types";
import { KeyTag, type KeyMeta } from "./KeyTag";
import {
  ACTION_HINTS,
  PAGE_SIZES,
  actionTone,
  infractionWindow,
  keyWindow,
  phaseLabel,
  revealInvisible,
  untilText,
  verdictStamp,
  allowScope,
} from "./guardrailsView";

// The header cell classes, shared by every column. The header sticks while the
// body scrolls inside the bounded pane the section keeps.
const TH = "sticky top-0 z-10 bg-raised px-2 py-1.5 text-left font-normal";

/** The live allow windows, key- or infraction-scoped. Hidden when there are none. */
export function OpenWindows({
  allows,
  keyMeta,
  busy,
  onRevoke,
}: {
  allows: GuardAllow[];
  keyMeta: KeyMeta;
  busy: boolean;
  onRevoke: (allow: GuardAllow) => void;
}) {
  if (allows.length === 0) return null;
  return (
    <section className="rounded-lg border border-line">
      <h2 className="border-b border-line px-3 py-1.5 text-[10px] uppercase tracking-wider text-muted">
        Open windows
      </h2>
      <ul className="divide-y divide-line">
        {allows.map((allow, index) => (
          <li key={`${allow.key ?? ""}:${allow.id ?? ""}:${index}`} className="flex items-center gap-3 px-3 py-1.5 text-xs">
            <span className="text-ink">{allowScope(allow)}</span>
            {allow.key ? <KeyTag id={allow.key} keyMeta={keyMeta} /> : <span className="text-muted">every key</span>}
            <span className="ml-auto tabular-nums text-muted">expires in {untilText(allow.until)}</span>
            <button
              type="button"
              disabled={busy}
              onClick={() => onRevoke(allow)}
              className="rounded border border-line px-2 py-0.5 text-muted enabled:hover:border-danger enabled:hover:text-danger disabled:opacity-40"
            >
              Close
            </button>
          </li>
        ))}
      </ul>
    </section>
  );
}

/** The verdicts in view: one row per infraction with the fields an operator
 *  scans by, newest first, each expandable to its rule's reason and the judged
 *  text. The pager is the API's page, not a slice of the rows received. */
export function Infractions({
  events,
  allows,
  total,
  start,
  page,
  pageCount,
  pageSize,
  filtered,
  allKeys,
  keyId,
  keyMeta,
  busy,
  pending,
  expanded,
  onToggle,
  onAllowOne,
  onPage,
  onPageSize,
}: {
  events: GuardEvent[];
  /** The live allow windows in view, used to show a row already covered. */
  allows: GuardAllow[];
  /** Every verdict the filters match, across all pages. */
  total: number;
  start: number;
  page: number;
  pageCount: number;
  pageSize: number;
  /** Whether a search or filter is narrowing the read. */
  filtered: boolean;
  allKeys: boolean;
  keyId: string;
  keyMeta: KeyMeta;
  busy: boolean;
  pending: string | null;
  expanded: string | null;
  onToggle: (id: string | null) => void;
  onAllowOne: (event: GuardEvent) => void;
  onPage: (page: number) => void;
  onPageSize: (size: number) => void;
}) {
  const columnCount = allKeys ? 9 : 8;
  const empty = filtered
    ? "No infractions match."
    : allKeys
      ? "Nothing has been flagged on your keys."
      : keyId
        ? "Nothing has been flagged on this key."
        : "Select a key.";

  return (
    <section className="overflow-hidden rounded-lg border border-line">
      <h2 className="flex items-center justify-between border-b border-line px-3 py-1.5 text-[10px] uppercase tracking-wider text-muted">
        <span>Recent infractions</span>
        <span className="tabular-nums normal-case">{total}</span>
      </h2>

      <div className="max-h-[65vh] overflow-auto">
        <table className="w-full border-collapse text-xs leading-tight whitespace-nowrap">
          <InfractionHeader allKeys={allKeys} />
          <tbody>
            {events.length === 0 ? (
              <tr>
                <td colSpan={columnCount} className="px-3 py-8 text-center text-xs text-muted">
                  {empty}
                </td>
              </tr>
            ) : (
              events.map((event, index) => (
                <InfractionRow
                  key={`${event.key ?? ""}:${event.time}:${event.id ?? index}`}
                  event={event}
                  index={index}
                  allows={allows}
                  allKeys={allKeys}
                  keyMeta={keyMeta}
                  busy={busy}
                  pending={pending}
                  expanded={expanded}
                  onToggle={onToggle}
                  onAllowOne={onAllowOne}
                />
              ))
            )}
          </tbody>
        </table>
      </div>

      <div className="border-t border-line px-3 py-2">
        <Pager
          summary={
            total === 0 ? "0 rows" : `${start + 1}–${Math.min(start + pageSize, total)} of ${total}`
          }
          page={page}
          pageCount={pageCount}
          pageSize={pageSize}
          pageSizes={PAGE_SIZES}
          onPage={onPage}
          onPageSize={onPageSize}
        />
      </div>
    </section>
  );
}

function InfractionHeader({ allKeys }: { allKeys: boolean }) {
  return (
    <thead>
      <tr className="border-b border-line bg-raised text-xs text-muted">
        <th title="Local time the verdict was recorded" className={`${TH} w-32`}>
          Time
        </th>
        {allKeys && (
          <th title="The key the request arrived on" className={`${TH} w-32`}>
            Key
          </th>
        )}
        <th
          title="Blocked — the request failed with 403. Observed — the answer was delivered and flagged. Unavailable — the check could not answer."
          className={`${TH} w-24`}
        >
          Outcome
        </th>
        <th title="The part of the exchange the check read" className={`${TH} w-24`}>
          Surface
        </th>
        <th title="The rule set and rule that fired" className={TH}>
          Rule
        </th>
        <th
          title="Infraction id — the same surface, rail and text share it, so a repeated verdict shows the same id"
          className={`${TH} w-40`}
        >
          Fingerprint
        </th>
        <th title="Model requested" className={TH}>
          Model
        </th>
        <th title="Endpoint the request was routed to" className={`${TH} w-36`}>
          Provider
        </th>
        <th className="sticky top-0 z-10 w-64 bg-raised px-2 py-1.5 text-right font-normal">Actions</th>
      </tr>
    </thead>
  );
}

function InfractionRow({
  event,
  index,
  allows,
  allKeys,
  keyMeta,
  busy,
  pending,
  expanded,
  onToggle,
  onAllowOne,
}: {
  event: GuardEvent;
  index: number;
  allows: GuardAllow[];
  allKeys: boolean;
  keyMeta: KeyMeta;
  busy: boolean;
  pending: string | null;
  expanded: string | null;
  onToggle: (id: string | null) => void;
  onAllowOne: (event: GuardEvent) => void;
}) {
  const key = event.key ?? "";
  const rowId = `${key}:${event.time}:${event.id ?? index}`;
  const isOpen = expanded === rowId;
  const keyOpen = keyWindow(allows, key);
  const covered = infractionWindow(allows, event.id, key);
  const stamp = verdictStamp(event.time);
  const stripe = index % 2 === 1 ? "bg-raised/30" : "";

  return (
    <Fragment>
      <tr className={`${stripe} hover:bg-line/60`}>
        <td className="px-2 py-1 tabular-nums text-muted" title={stamp.title}>
          {stamp.text}
        </td>
        {allKeys && (
          <td className="px-2 py-1">
            <KeyTag id={key} keyMeta={keyMeta} />
          </td>
        )}
        <td className={`px-2 py-1 ${actionTone(event.action)}`} title={ACTION_HINTS[event.action]}>
          {event.action}
        </td>
        <td className="px-2 py-1 text-ink">{phaseLabel(event.phase)}</td>
        <td className="px-2 py-1 font-mono text-[11px] text-ink">{event.rail}</td>
        <td
          className="px-2 py-1 font-mono text-[11px] text-muted"
          title="The same surface, rail and text share this id, so a repeated verdict keeps it"
        >
          {event.id ?? ""}
        </td>
        <td className="px-2 py-1 text-ink">{event.model}</td>
        <td className="px-2 py-1 text-muted">{event.provider}</td>
        <td className="px-2 py-1">
          <div className="flex items-center justify-end gap-2">
            {keyOpen ? (
              <span
                className="rounded border border-accent/40 px-2 py-0.5 text-accent"
                title="This key is open to every infraction until the window expires."
              >
                Key allowed · {untilText(keyOpen.until)}
              </span>
            ) : event.id ? (
              covered ? (
                <span
                  className="rounded border border-accent/40 px-2 py-0.5 text-accent"
                  title="This infraction is allowed; the client's retry passes until the window expires."
                >
                  Allowed · {untilText(covered.until)}
                </span>
              ) : (
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => onAllowOne(event)}
                  className="rounded border border-line px-2 py-0.5 text-muted enabled:hover:border-accent enabled:hover:text-ink disabled:opacity-40"
                  title="Let this exact flagged text through — the same request's retry passes. A regenerated answer will not match."
                >
                  {pending === event.id ? "Allowing…" : "Allow"}
                </button>
              )
            ) : null}
            <button
              type="button"
              onClick={() => onToggle(isOpen ? null : rowId)}
              className="rounded border border-line px-2 py-0.5 text-muted hover:text-ink"
            >
              {isOpen ? "Hide" : "Details"}
            </button>
          </div>
        </td>
      </tr>
      {isOpen && (
        <tr className="bg-surface/50">
          <td colSpan={allKeys ? 9 : 8} className="border-t border-line px-3 py-2">
            <InfractionDetail event={event} />
          </td>
        </tr>
      )}
    </Fragment>
  );
}

/** One verdict in full: the rule's reason, the verdict and status, and the text
 *  it judged. Invisible characters are written out as escapes, since the
 *  character itself renders as nothing. */
function InfractionDetail({ event }: { event: GuardEvent }) {
  const stamp = verdictStamp(event.time);
  return (
    <div className="rounded border border-line bg-surface p-2">
      <dl className="mb-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-[11px]">
        <dt className="text-muted">Recorded</dt>
        <dd className="text-ink">{stamp.title}</dd>
        {event.reason && (
          <>
            <dt className="text-muted">Reason</dt>
            <dd className="text-ink">{event.reason}</dd>
          </>
        )}
        <dt className="text-muted">Verdict</dt>
        <dd className={actionTone(event.action)}>
          {event.action}
          {event.label ? ` · ${event.label}` : ""} — HTTP {event.status}
        </dd>
        {event.id && (
          <>
            <dt className="text-muted">Fingerprint</dt>
            <dd
              className="font-mono text-muted"
              title="Infraction id — the same surface, rail and text share it, so a repeated verdict shows the same id"
            >
              {event.id}
            </dd>
          </>
        )}
      </dl>
      {event.text && (
        <>
          <p className="mb-1 text-[10px] uppercase tracking-wider text-muted">Judged text</p>
          <pre className="max-h-64 overflow-auto rounded border border-line bg-raised p-2 text-[11px] whitespace-pre-wrap text-ink">
            {revealInvisible(event.text)}
          </pre>
        </>
      )}
    </div>
  );
}
