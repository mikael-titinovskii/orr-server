import { createContext, useCallback, useContext, useEffect, useMemo, useState, type Context, type ReactNode } from "react";
import {
  fetchKeys,
  fetchSession,
  fetchUserStats,
  renameKey as renameKeyRequest,
  signIn as signInRequest,
  signOut as signOutRequest,
  type ApiStats,
} from "../api/client";
import { useApi } from "../api/useApi";
import type { KeyInfo, SessionUser } from "../api/types";

type Density = "comfortable" | "compact";

/** What the management API is currently telling us. `status` is the poll's own
 *  health, so a page can say the API is unreachable instead of showing nothing. */
export interface Live {
  status: "connecting" | "live" | "down";
  stats: ApiStats | null;
}

/** One stopwatch session. Metrics accrue from requests that complete while the
 *  row runs, and freeze when it is stopped. */
export interface StopwatchRow {
  id: number;
  startedAt: number;
  stoppedAt: number | null; // null while running
  cost: number;
  tokens: number;
  completion: number;
  think: number;
}

export interface StopwatchTotals {
  cost: number;
  tokens: number;
  completion: number;
  think: number;
}

interface Stopwatch {
  running: boolean;
  rows: StopwatchRow[];
}

export interface SessionState {
  user: SessionUser | null;
  authReady: boolean;
  signIn: (email: string, password: string) => Promise<void>;
  signOut: () => void;
}

export interface KeysState {
  keys: KeyInfo[];
  keyId: string;
  setKeyId: (id: string) => void;
  /** Name a key and set its palette colour; an empty colour keeps the stored
   *  one. Clearing the name is done by passing an empty string. */
  renameKey: (id: string, name: string, color: string) => void;
  keysError: boolean;
  reloadKeys: () => void;
}

export interface StopwatchState {
  /** The sessions kept for one scope — the signed-in user, a key, a model —
   *  empty until that scope is timed. */
  stopwatchFor: (scope: string) => Stopwatch;
  toggleStopwatch: (scope: string) => void;
  /** Overwrite the running row's totals from measured traffic. */
  setStopwatchTotals: (scope: string, totals: StopwatchTotals) => void;
  /** The model the Stopwatch page times, per key; "" times every model. Lives
   *  here because the sessions do, so returning to the page shows the model
   *  whose rows it is displaying rather than the aggregate. */
  stopwatchModels: Record<string, string>;
  selectStopwatchModel: (keyId: string, model: string) => void;
}

export interface ModelPrefsState {
  dismissedModels: Record<string, number>;
  dismissModel: (keyId: string, model: string) => void;
  selectedModels: Record<string, string>;
  selectModel: (keyId: string, model: string) => void;
}

export interface DensityState {
  density: Density;
  setDensity: (density: Density) => void;
}

export interface GuardrailSeenState {
  /** The newest attention block the signed-in user has already looked at, as
   *  epoch ms; 0 until they open the Guardrails page with one waiting. */
  seenAt: number;
  /** Acknowledge the block the API reported at `at` (RFC3339). */
  markSeen: (at: string) => void;
}

/** The whole app state as one object. Kept for compatibility with consumers that
 *  still read several concerns at once; new code should read the narrow hook it
 *  needs (useKeys, useLiveStats, …) so the 2-second stats poll does not re-render
 *  it. */
export interface AppState extends SessionState, KeysState, StopwatchState, ModelPrefsState, DensityState {
  live: Live;
}

// One context per concern, so a change to one does not notify the others. The
// 2-second stats poll updates only LiveStatsContext.
const SessionContext = createContext<SessionState | null>(null);
const KeysContext = createContext<KeysState | null>(null);
const LiveStatsContext = createContext<Live | null>(null);
const StopwatchContext = createContext<StopwatchState | null>(null);
const ModelPrefsContext = createContext<ModelPrefsState | null>(null);
const DensityContext = createContext<DensityState | null>(null);
const GuardrailSeenContext = createContext<GuardrailSeenState | null>(null);

// --- per-concern stores (the logic each provider runs) ---------------------

function useSessionStore(): SessionState {
  // Mock session. Polled slowly so a sign-out in another tab is noticed; the
  // login gate waits for the first read before deciding who is signed in.
  const [user, setUser] = useState<SessionUser | null>(null);
  const [authReady, setAuthReady] = useState(false);
  useEffect(() => {
    let stopped = false;
    const load = async () => {
      try {
        const current = await fetchSession();
        if (!stopped) {
          setUser(current);
          setAuthReady(true);
        }
      } catch {
        if (!stopped) setAuthReady(true);
      }
    };
    void load();
    const timer = window.setInterval(load, 60_000);
    return () => {
      stopped = true;
      window.clearInterval(timer);
    };
  }, []);

  // The key list is refetched when the signed-in user changes (its poll deps),
  // so signing in or out re-reads it without an explicit reload here.
  const signIn = useCallback(async (email: string, password: string) => {
    setUser(await signInRequest(email, password));
  }, []);

  const signOut = useCallback(() => {
    void signOutRequest().finally(() => setUser(null));
  }, []);

  return useMemo(() => ({ user, authReady, signIn, signOut }), [user, authReady, signIn, signOut]);
}

/** The key picker's choice, kept in the browser so a reload opens on the key
 *  that was last selected rather than on the first of the list. */
const SELECTED_KEY_STORAGE = "orr.key.selected";

function loadSelectedKey(): string {
  try {
    return window.localStorage.getItem(SELECTED_KEY_STORAGE) ?? "";
  } catch {
    return "";
  }
}

function saveSelectedKey(id: string): void {
  try {
    window.localStorage.setItem(SELECTED_KEY_STORAGE, id);
  } catch {
    // Not worth surfacing — this visit still honours the choice.
  }
}

function useKeysStore(userEmail: string | undefined): KeysState {
  const [keyId, setKeyId] = useState(loadSelectedKey);

  // Remember each selection. The stored id is only a hint: if that key is gone
  // (revoked, or claimed by someone else) or the signed-in person does not own
  // it, the reconcile below drops it for the first key they do.
  useEffect(() => {
    if (keyId !== "") saveSelectedKey(keyId);
  }, [keyId]);

  // Keys decide which scope every page reads, so they are fetched here rather
  // than by the Keys page alone. The first one is selected once it arrives.
  const keys = useApi((signal) => fetchKeys(signal), [userEmail], 30_000);
  const reloadKeys = keys.reload;

  // Reconcile the selection with the list during render: keep the remembered key
  // when it is still in the list, and otherwise fall back to the first (the list
  // has just arrived, the key was revoked, or it belongs to someone else).
  // Adjusting state during render is React's endorsed way to react to a changed
  // input without an extra paint.
  const list = keys.data;
  if (list) {
    const stillSelected = keyId !== "" && list.some((key) => key.id === keyId);
    if (!stillSelected) {
      const next = list[0]?.id ?? "";
      if (next !== keyId) setKeyId(next);
    }
  }

  const renameKey = useCallback(
    (id: string, name: string, color: string) => {
      void renameKeyRequest(id, name, color).then(reloadKeys).catch(() => undefined);
    },
    [reloadKeys],
  );

  return useMemo(
    () => ({
      keys: keys.data ?? [],
      keyId,
      setKeyId,
      renameKey,
      keysError: keys.error,
      reloadKeys,
    }),
    [keys.data, keys.error, keyId, renameKey, reloadKeys],
  );
}

function useLiveStatsStore(): Live {
  // Stats drive the traffic indicator next to the app name, so they are polled
  // quickly. They belong to the signed-in user, not to the key a page happens to
  // have selected: the read sums every key the user has claimed, so the
  // indicator follows all of their traffic and never the instance's.
  const [live, setLive] = useState<Live>({ status: "connecting", stats: null });
  useEffect(() => {
    const controller = new AbortController();
    let stopped = false;
    const poll = async () => {
      try {
        const stats = await fetchUserStats(controller.signal);
        if (!stopped) setLive({ status: "live", stats });
      } catch {
        if (!stopped) setLive((current) => (current.status === "down" ? current : { ...current, status: "down" }));
      }
    };
    void poll();
    const timer = window.setInterval(poll, 2000);
    return () => {
      stopped = true;
      controller.abort();
      window.clearInterval(timer);
    };
  }, []);
  return useMemo(() => live, [live]);
}

/** A scope with no session yet. Shared, so an unused scope is a stable value
 *  rather than a new object on every render. */
const NO_SESSIONS: Stopwatch = { running: false, rows: [] };

/** One session row stopped at `now`, leaving the rest of the session alone. */
function stoppedAt(session: Stopwatch, now: number): Stopwatch {
  if (!session.running || session.rows.length === 0) return session;
  const rows = session.rows.slice();
  rows[rows.length - 1] = { ...rows[rows.length - 1], stoppedAt: now };
  return { running: false, rows };
}

function useStopwatchStore(): StopwatchState {
  // One session list per scope: the signed-in user, the key, and the model being
  // timed. Scoping by all three keeps a key's rows off the next key's and the
  // model's off its neighbours', and stops one person's rows showing up for the
  // next person to sign in on the same browser. Rows are not persisted — a
  // reload clears them.
  const [sessions, setSessions] = useState<Record<string, Stopwatch>>({});
  const [stopwatchModels, setStopwatchModels] = useState<Record<string, string>>({});

  const stopwatchFor = useCallback((scope: string) => sessions[scope] ?? NO_SESSIONS, [sessions]);

  // One instrument, many histories: starting a scope freezes whatever else was
  // running, because wall-clock time cannot be spent on two things at once. The
  // frozen rows stay with their own scope.
  const toggleStopwatch = useCallback((scope: string) => {
    setSessions((all) => {
      const current = all[scope] ?? NO_SESSIONS;
      if (current.running) return { ...all, [scope]: stoppedAt(current, Date.now()) };
      const next: Record<string, Stopwatch> = {};
      for (const [id, session] of Object.entries(all)) next[id] = session.running ? stoppedAt(session, Date.now()) : session;
      const row: StopwatchRow = {
        id: current.rows.length + 1,
        startedAt: Date.now(),
        stoppedAt: null,
        cost: 0,
        tokens: 0,
        completion: 0,
        think: 0,
      };
      next[scope] = { running: true, rows: [...current.rows, row] };
      return next;
    });
  }, []);

  const setStopwatchTotals = useCallback((scope: string, totals: StopwatchTotals) => {
    setSessions((all) => {
      const current = all[scope] ?? NO_SESSIONS;
      if (!current.running || current.rows.length === 0) return all;
      const rows = current.rows.slice();
      rows[rows.length - 1] = { ...rows[rows.length - 1], ...totals };
      return { ...all, [scope]: { ...current, rows } };
    });
  }, []);

  const selectStopwatchModel = useCallback((id: string, model: string) => {
    setStopwatchModels((current) => ({ ...current, [id]: model }));
  }, []);

  return useMemo(
    () => ({ stopwatchFor, toggleStopwatch, setStopwatchTotals, stopwatchModels, selectStopwatchModel }),
    [stopwatchFor, toggleStopwatch, setStopwatchTotals, stopwatchModels, selectStopwatchModel],
  );
}

function useModelPrefsStore(): ModelPrefsState {
  // Models an operator cleared from the "in play" row, keyed "key:model". The
  // value is when it was cleared, so a model that receives traffic again comes
  // back on its own rather than staying hidden forever. It lives here, not in
  // the page, because the row is rebuilt on every model and key change.
  const [dismissedModels, setDismissedModels] = useState<Record<string, number>>({});
  // The model the Routing page shows, per key. It lives here rather than in the
  // page because leaving the page unmounts it, and an explicit choice would
  // otherwise be dropped for the first model of the catalog every time.
  const [selectedModels, setSelectedModels] = useState<Record<string, string>>({});

  const dismissModel = useCallback((id: string, model: string) => {
    setDismissedModels((current) => ({ ...current, [`${id}:${model}`]: Date.now() }));
  }, []);
  const selectModel = useCallback((id: string, model: string) => {
    setSelectedModels((current) => ({ ...current, [id]: model }));
  }, []);

  return useMemo(
    () => ({ dismissedModels, dismissModel, selectedModels, selectModel }),
    [dismissedModels, dismissModel, selectedModels, selectModel],
  );
}

function useDensityStore(): DensityState {
  const [density, setDensity] = useState<Density>("comfortable");
  return useMemo(() => ({ density, setDensity }), [density]);
}

const GUARDRAIL_SEEN_KEY = "orr.guardrails.seen";

/**
 * Remembers which attention block the signed-in user has already opened the
 * Guardrails page for. It is per person in localStorage, not per tab: the alert
 * is about something they have looked at, and a reload should not resurrect it.
 * The API reports the block's own time, so a newer block still warns.
 */
function useGuardrailSeenStore(userEmail: string | undefined): GuardrailSeenState {
  const storageKey = userEmail ? `${GUARDRAIL_SEEN_KEY}:${userEmail}` : "";
  const [seenAt, setSeenAt] = useState(0);

  useEffect(() => {
    const stored = storageKey ? Number(window.localStorage.getItem(storageKey) ?? "") : 0;
    setSeenAt(Number.isFinite(stored) && stored > 0 ? stored : 0);
  }, [storageKey]);

  const markSeen = useCallback(
    (at: string) => {
      const ms = new Date(at).getTime();
      if (!Number.isFinite(ms) || ms <= 0) return;
      if (storageKey) {
        const stored = Number(window.localStorage.getItem(storageKey) ?? "") || 0;
        if (ms > stored) window.localStorage.setItem(storageKey, String(ms));
      }
      setSeenAt((current) => (ms > current ? ms : current));
    },
    [storageKey],
  );

  return useMemo(() => ({ seenAt, markSeen }), [seenAt, markSeen]);
}

// --- provider --------------------------------------------------------------

export function AppStateProvider({ children }: { children: ReactNode }) {
  const session = useSessionStore();
  const keys = useKeysStore(session.user?.email);
  const live = useLiveStatsStore();
  const stopwatch = useStopwatchStore();
  const modelPrefs = useModelPrefsStore();
  const density = useDensityStore();
  const guardrailSeen = useGuardrailSeenStore(session.user?.email);

  return (
    <SessionContext.Provider value={session}>
      <KeysContext.Provider value={keys}>
        <LiveStatsContext.Provider value={live}>
          <StopwatchContext.Provider value={stopwatch}>
            <ModelPrefsContext.Provider value={modelPrefs}>
              <DensityContext.Provider value={density}>
                <GuardrailSeenContext.Provider value={guardrailSeen}>{children}</GuardrailSeenContext.Provider>
              </DensityContext.Provider>
            </ModelPrefsContext.Provider>
          </StopwatchContext.Provider>
        </LiveStatsContext.Provider>
      </KeysContext.Provider>
    </SessionContext.Provider>
  );
}

// --- consumers -------------------------------------------------------------

function useRequired<T>(context: Context<T | null>, name: string): T {
  const value = useContext(context);
  if (!value) throw new Error(`${name} must be used inside <AppStateProvider>`);
  return value;
}

export function useSession(): SessionState {
  return useRequired(SessionContext, "useSession");
}

export function useKeys(): KeysState {
  return useRequired(KeysContext, "useKeys");
}

export function useLiveStats(): Live {
  return useRequired(LiveStatsContext, "useLiveStats");
}

export function useStopwatch(): StopwatchState {
  return useRequired(StopwatchContext, "useStopwatch");
}

export function useModelPrefs(): ModelPrefsState {
  return useRequired(ModelPrefsContext, "useModelPrefs");
}

export function useDensity(): DensityState {
  return useRequired(DensityContext, "useDensity");
}

export function useGuardrailSeen(): GuardrailSeenState {
  return useRequired(GuardrailSeenContext, "useGuardrailSeen");
}

/** Whether the Guardrails nav entry, tab title and icon should warn: the API
 *  reports a recent unresolved block whose time is newer than the one the
 *  operator acknowledged by opening the page. */
export function useGuardrailAttention(): boolean {
  const live = useLiveStats();
  const { seenAt } = useGuardrailSeen();
  const at = live.stats?.guardrail_attention_at;
  if (!at) return false;
  const when = new Date(at).getTime();
  return Number.isFinite(when) && when > seenAt;
}

/** The whole app state as one object. Read the narrow hook you need where one
 *  concern is enough, so the stats poll does not re-render the caller. */
export function useAppState(): AppState {
  const session = useSession();
  const keys = useKeys();
  const stopwatch = useStopwatch();
  const modelPrefs = useModelPrefs();
  const density = useDensity();
  const live = useLiveStats();
  return useMemo(
    () => ({ ...session, ...keys, ...stopwatch, ...modelPrefs, ...density, live }),
    [session, keys, stopwatch, modelPrefs, density, live],
  );
}
