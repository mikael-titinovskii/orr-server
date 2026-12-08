import { useCallback, useEffect, useMemo, useState } from "react";
import { Card } from "../../components/Card";
import { Combobox } from "../../components/Combobox";
import { KeySelector } from "../../components/KeySelector";
import { ResourceView } from "../../components/ResourceView";
import { Segmented } from "../../components/Segmented";
import { useGuardrailSeen, useKeys, useLiveStats } from "../../state/app";
import { allowGuardrail, fetchGuardrails, revokeGuardrail } from "../../api/client";
import { useApi, type Resource } from "../../api/useApi";
import { useDebounced } from "../../lib/useDebounced";
import { useClampedPage } from "../../lib/useClampedPage";
import { keyColor } from "../../lib/keyColors";
import {
  ALL_KEYS,
  keyDisplay,
  GUARD_ALLOW_DURATIONS,
  type GuardAllow,
  type GuardAllowDuration,
  type GuardEvent,
  type GuardrailsData,
} from "../../api/types";
import { loadAllKeys, saveAllKeys } from "./guardrailPrefs";
import { Infractions, OpenWindows } from "./Infractions";
import { keyLabel, type KeyMeta } from "./KeyTag";
import { ACTION_OPTIONS, PHASE_OPTIONS, type GuardAction, type GuardPhase } from "./guardrailsView";

// The page for the blocks the guardrails engine raises. A block fails the
// request with 403 and the client loses that turn, so this is where an operator
// sees what fired, lets a false positive through, and gets the work moving
// again. Two scopes: allow one infraction (the same flagged text is let through
// on its retry), or open the key for a few minutes.
//
// A proxied request carries a key, not a session, so there is no session scope
// to allow on. The infraction is the finest scope, the key the next one.
//
// The verdict list is paged by the API, not sliced here: every verdict carries
// the text the rail judged, so the page is bounded and the search runs over
// the retained window on the server rather than only the rows on screen.

export function Guardrails() {
  const { keys, keyId } = useKeys();
  // The combined view is this page's own choice, so the shared key selection
  // other pages read is left untouched — the same arrangement the Log uses.
  const [allKeys, setAllKeys] = useState(loadAllKeys);
  const { markSeen } = useGuardrailSeen();
  const attentionAt = useLiveStats().stats?.guardrail_attention_at;

  // Opening this page is the acknowledgement: the dot, the tab title and the
  // yellow icon clear for the block they were warning about, and a newer block
  // warns again. Staying here keeps acknowledging, since the verdicts are on
  // screen — the page's own list is the alarm once it is open.
  useEffect(() => {
    if (attentionAt) markSeen(attentionAt);
  }, [attentionAt, markSeen]);

  const [duration, setDuration] = useState<GuardAllowDuration>("15m");
  const [expanded, setExpanded] = useState<string | null>(null);

  // The read's filters. Search is server-side, so the typed query is settled
  // briefly before it becomes a request and a scope change.
  const [query, setQuery] = useState("");
  const settledQuery = useDebounced(query, 250);
  const [action, setAction] = useState<GuardAction>("all");
  const [phase, setPhase] = useState<GuardPhase>("all");
  const [pageSize, setPageSize] = useState(25);
  const [page, setPage] = useState(1);

  const chosen = keys.find((key) => key.id === keyId);
  const keyName = chosen ? keyDisplay(chosen) : keyId;
  // The key an "Allow key" window opens on; in the combined view there is no
  // single key to open, so that action is unavailable.
  const activeKeyId = allKeys ? "" : keyId;
  // An empty target is "no key selected": the API's empty key means every
  // claimed key, so the page must not ask at all rather than widen.
  const targetKey = allKeys ? ALL_KEYS : keyId;

  // A new filter, key or page size starts again from page one; go back to page
  // one now rather than painting the old page against the new scope.
  const scope = JSON.stringify([targetKey, settledQuery, action, phase, pageSize]);
  const [scopeAtRender, setScopeAtRender] = useState(scope);
  if (scopeAtRender !== scope) {
    setScopeAtRender(scope);
    setPage(1);
    setExpanded(null);
  }

  const resource = useApi<GuardrailsData>(
    (signal) =>
      targetKey === ""
        ? Promise.resolve({ events: [], allows: [], total: 0 })
        : fetchGuardrails(
            {
              key: targetKey,
              limit: pageSize,
              offset: (page - 1) * pageSize,
              query: settledQuery,
              action,
              phase,
            },
            signal,
          ),
    [scope, page],
    5000,
  );

  const { pageCount, current, start } = useClampedPage(page, resource.data?.total ?? 0, pageSize, setPage);
  const filtered = settledQuery.trim() !== "" || action !== "all" || phase !== "all";

  const chooseAllKeys = useCallback((value: boolean) => {
    setAllKeys(value);
    saveAllKeys(value);
  }, []);

  const keyMeta = useMemo(
    () =>
      Object.fromEntries(
        keys.map(
          (key) => [key.id, { label: keyDisplay(key), color: keyColor(key), short: key.short }] as const,
        ),
      ) as KeyMeta,
    [keys],
  );

  const { status, busy, pending, allowOne, allowKey, revoke } = useAllowActions({
    resource,
    activeKeyId,
    keyName,
    duration,
    keyMeta,
  });

  return (
    <div className="flex flex-col gap-5">
      <GuardrailToolbar
        allKeys={allKeys}
        onAllKeys={chooseAllKeys}
        query={query}
        onQuery={setQuery}
        action={action}
        onAction={setAction}
        phase={phase}
        onPhase={setPhase}
        duration={duration}
        onDuration={setDuration}
        onAllowKey={allowKey}
        busy={busy}
        activeKeyId={activeKeyId}
        keyName={keyName}
      />

      <p className="text-xs text-muted">
        A block fails the request with 403. Allow one infraction to let the client's retry through, or open the key
        for a few minutes.
      </p>

      {status && <p className="text-xs text-muted">{status}</p>}

      <ResourceView resource={resource} loading="Loading guardrails…" error="The API is unreachable.">
        {(data) => (
          <>
            <OpenWindows allows={data.allows} keyMeta={keyMeta} busy={busy} onRevoke={revoke} />
            <Infractions
              events={data.events}
              allows={data.allows}
              total={data.total}
              start={start}
              page={current}
              pageCount={pageCount}
              pageSize={pageSize}
              filtered={filtered}
              allKeys={allKeys}
              keyId={keyId}
              keyMeta={keyMeta}
              busy={busy}
              pending={pending}
              expanded={expanded}
              onToggle={setExpanded}
              onAllowOne={allowOne}
              onPage={setPage}
              onPageSize={setPageSize}
            />
          </>
        )}
      </ResourceView>
    </div>
  );
}

/** The filter bar and the key-scoped allow action. */
function GuardrailToolbar({
  allKeys,
  onAllKeys,
  query,
  onQuery,
  action,
  onAction,
  phase,
  onPhase,
  duration,
  onDuration,
  onAllowKey,
  busy,
  activeKeyId,
  keyName,
}: {
  allKeys: boolean;
  onAllKeys: (value: boolean) => void;
  query: string;
  onQuery: (value: string) => void;
  action: GuardAction;
  onAction: (value: GuardAction) => void;
  phase: GuardPhase;
  onPhase: (value: GuardPhase) => void;
  duration: GuardAllowDuration;
  onDuration: (value: GuardAllowDuration) => void;
  onAllowKey: () => void;
  busy: boolean;
  activeKeyId: string;
  keyName: string;
}) {
  return (
    <Card className="flex flex-wrap items-center gap-x-4 gap-y-2">
      <KeySelector className="w-44" allKeys={{ selected: allKeys, onChange: onAllKeys }} />

      <div className="relative">
        <input
          value={query}
          onChange={(e) => onQuery(e.target.value)}
          placeholder="Search key, rule, model, provider, id…"
          aria-label="Search infractions"
          className="w-72 rounded-md border border-line bg-surface px-2 py-1.5 pr-7 text-xs text-ink outline-none placeholder:text-muted focus:border-accent"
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

      <Segmented ariaLabel="Outcome filter" value={action} onChange={onAction} options={ACTION_OPTIONS} />

      <Combobox
        ariaLabel="Surface filter"
        className="w-40"
        value={phase}
        onChange={(value) => onPhase(value as GuardPhase)}
        options={PHASE_OPTIONS}
      />

      <div className="ml-auto flex items-center gap-2">
        <Segmented
          ariaLabel="Allow window"
          value={duration}
          onChange={onDuration}
          options={GUARD_ALLOW_DURATIONS.map((value) => ({ value, label: value }))}
        />
        <button
          type="button"
          disabled={busy || !activeKeyId}
          onClick={onAllowKey}
          className="rounded-md border border-line bg-surface px-3 py-1.5 text-xs text-ink enabled:hover:border-accent disabled:opacity-40"
          title={
            activeKeyId
              ? `Allow every blocked verdict on ${keyName} for ${duration}`
              : "All keys selected — pick one key to allow it"
          }
        >
          Allow key
        </button>
      </div>
    </Card>
  );
}

/** The allow actions and their shared in-flight state. The row that was clicked
 *  shows `pending`; every other control is disabled while `busy`. */
function useAllowActions({
  resource,
  activeKeyId,
  keyName,
  duration,
  keyMeta,
}: {
  resource: Resource<GuardrailsData>;
  activeKeyId: string;
  keyName: string;
  duration: GuardAllowDuration;
  keyMeta: KeyMeta;
}) {
  const [status, setStatus] = useState("");
  const [busy, setBusy] = useState(false);
  const [pending, setPending] = useState<string | null>(null);

  async function run(action: () => Promise<unknown>, done: string, infraction?: string) {
    setBusy(true);
    setPending(infraction ?? null);
    setStatus("");
    try {
      await action();
      setStatus(done);
      resource.reload();
    } catch (err) {
      setStatus(err instanceof Error ? err.message : "The request failed");
    } finally {
      setBusy(false);
      setPending(null);
    }
  }

  const allowOne = (event: GuardEvent) => {
    const key = event.key ?? "";
    void run(
      () => allowGuardrail({ key, id: event.id }),
      `Allowed this infraction on ${keyLabel(keyMeta, key)} until it expires — the client's retry will go through.`,
      event.id,
    );
  };

  const allowKey = () => {
    void run(
      () => allowGuardrail({ key: activeKeyId, duration }),
      `${keyName} allowed for ${duration}.`,
    );
  };

  const revoke = (allow: GuardAllow) => {
    void run(() => revokeGuardrail({ key: allow.key ?? "", id: allow.id ?? "" }), "Window closed.");
  };

  return { status, busy, pending, allowOne, allowKey, revoke };
}
