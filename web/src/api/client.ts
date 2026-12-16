// Typed access to orr's management API (the `/api/v2/*` surface on the Go
// side). The Vite dev server proxies `/api` to the API process, so these paths
// are same-origin in the browser and stay correct when one origin serves both
// the bundle and the API.
//
// The API speaks snake_case; the pages speak camelCase. Every conversion lives
// here so a column definition never has to know which side it came from.

import {
  TIME_WEIGHTS,
  type ApiJob,
  type ApiStats,
  type DaySpend,
  type DegradationData,
  type ExpenseData,
  type GuardAllow,
  type GuardrailsData,
  type KeyInfo,
  type AuthConfig,
  type LogPage,
  type LogSeries,
  type LogSummary,
  type ModelActivity,
  type ModelCatalogData,
  type RuleSetsData,
  type ProviderRow,
  type RoutingData,
  type SessionUser,
  type TimeWeight,
  type VirtualModel,
} from "./types";

// The view types live in types.ts; re-exported here so existing imports keep
// working.
export type { ApiJob, ApiStats, ModelActivity, TimeWeight } from "./types";

/** A failed request, carrying the status and path a caller may want to show. */
export class ApiError extends Error {
  readonly status: number;
  readonly path: string;

  constructor(status: number, path: string) {
    super(`${path} responded ${status}`);
    this.name = "ApiError";
    this.status = status;
    this.path = path;
  }
}

export interface RequestOptions {
  method?: string;
  /** JSON-encoded as the request body when present. */
  body?: unknown;
  signal?: AbortSignal;
  /** Parse the response as JSON (default true). Set false for a body-less reply. */
  parse?: boolean;
}

/** The one request core every call in this file goes through: fetch, throw on a
 *  non-2xx with the status and path, then parse JSON when asked. */
export async function request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const { method = "GET", body, signal, parse = true } = opts;
  const headers: Record<string, string> = { Accept: "application/json" };
  let payload: string | undefined;
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    payload = JSON.stringify(body);
  }
  const response = await fetch(path, { method, headers, body: payload, signal });
  if (!response.ok) throw new ApiError(response.status, path);
  if (!parse) return undefined as unknown as T;
  return (await response.json()) as T;
}

function getJSON<T>(path: string, signal?: AbortSignal): Promise<T> {
  return request<T>(path, { signal });
}

function putJSON<T>(path: string, body: unknown): Promise<T> {
  return request<T>(path, { method: "PUT", body });
}

async function postJSON<T>(path: string, body: unknown): Promise<T> {
  return request<T>(path, { method: "POST", body });
}

/** Appends named query parameters, skipping empty ones. The one place a query
 *  string is built, so no caller hand-writes `?key=` or `?model=`. */
function withParams(path: string, params: Record<string, string | undefined>): string {
  const parts: string[] = [];
  for (const [name, value] of Object.entries(params)) {
    if (value !== undefined && value !== "") parts.push(`${encodeURIComponent(name)}=${encodeURIComponent(value)}`);
  }
  if (parts.length === 0) return path;
  return `${path}${path.includes("?") ? "&" : "?"}${parts.join("&")}`;
}

/** Adds the key a scoped read belongs to. Every key-scoped endpoint takes it, so
 *  the client is already shaped for per-key tenancy. */
function withKey(path: string, key: string): string {
  return withParams(path, { key });
}

// The sidebar's live counters belong to the signed-in user, not to one key: the
// API sums every key they have claimed, so the indicator follows all of their
// traffic and nobody else's.
export function fetchUserStats(signal?: AbortSignal): Promise<ApiStats> {
  return getJSON<ApiStats>("/api/v2/user-stats", signal);
}

// --- session (password or Dex) ---------------------------------------------

interface RawSessionUser {
  email: string;
  name: string;
  role: string;
  last_login_at: string | null;
}

function sessionUser(raw: RawSessionUser): SessionUser {
  return { email: raw.email, name: raw.name, role: raw.role, lastLoginAt: raw.last_login_at };
}

/** Which sign-in door the server presents. Public: the login page needs it
 *  before anyone is signed in. */
export async function fetchAuthConfig(signal?: AbortSignal): Promise<AuthConfig> {
  const body = await getJSON<{ type: string; dex_login_url?: string }>("/api/v2/auth", signal);
  return {
    type: body.type === "dex" ? "dex" : "password",
    dexLoginUrl: body.dex_login_url ?? "",
  };
}

export async function fetchSession(signal?: AbortSignal): Promise<SessionUser | null> {
  const body = await getJSON<{ user: RawSessionUser | null }>("/api/v2/session", signal);
  return body.user ? sessionUser(body.user) : null;
}

export async function signIn(email: string, password: string): Promise<SessionUser> {
  const body = await postJSON<{ user: RawSessionUser }>("/api/v2/session", { email, password });
  return sessionUser(body.user);
}

export async function signOut(): Promise<void> {
  await request<void>("/api/v2/session", { method: "DELETE", parse: false });
}

/** Claim a key the person pasted into Settings → Keys. The server reduces it to
 *  its stable prefix; the raw key is only used for that. */
export async function claimKey(key: string, name: string): Promise<void> {
  await postJSON("/api/v2/keys/claim", { key, name });
}

/** Revoke a claimed key: its later requests are refused with 403 until it is
 *  claimed again. Historical request records are kept. */
export async function revokeKey(key: string): Promise<void> {
  await request<void>(withParams("/api/v2/keys", { key }), { method: "DELETE", parse: false });
}

interface RawKey {
  id: string;
  short: string;
  name: string;
  color: string;
  requests: number;
  spend: number;
  owner?: string;
}

export async function fetchKeys(signal?: AbortSignal): Promise<KeyInfo[]> {
  const body = await getJSON<{ keys: RawKey[] }>("/api/v2/keys", signal);
  return body.keys.map((key) => ({
    id: key.id,
    short: key.short,
    name: key.name,
    color: key.color,
    requests: key.requests,
    spend: key.spend,
    owner: key.owner,
  }));
}

/** Rename and/or recolour a key the signed-in user owns. Both values are sent;
 *  an empty colour leaves the stored one alone, and an empty name clears it. */
export async function renameKey(key: string, name: string, color: string): Promise<void> {
  await putJSON(withParams("/api/v2/keys", { key }), { name, color });
}

// --- log -------------------------------------------------------------------

interface RawLogRecord {
  date: string;
  time: string;
  ts: string;
  key: string;
  model: string;
  route_model?: string;
  provider: string;
  reason?: string;
  guard?: string;
  fp?: string;
  status: number;
  duration_ms?: number;
  chk_ms?: number;
  mod_ms?: number;
  in_tok?: number;
  out_tok?: number;
  think?: number;
  tp?: number;
  lat_ms?: number;
  cost?: number;
  cr?: number;
  cw?: number;
}

interface RawLogTrafficBucket {
  start: number;
  clean: number;
  flagged: number;
  error: number;
  total: number;
}

interface RawLogPercentiles {
  samples: number;
  p50: number;
  p95: number;
}

interface RawLogSeries {
  start: number;
  end: number;
  bucket_ms: number;
  traffic: RawLogTrafficBucket[] | null;
  performance:
    | {
        start: number;
        duration: RawLogPercentiles | null;
        ttft: RawLogPercentiles | null;
        mtp: RawLogPercentiles | null;
      }[]
    | null;
}

interface RawLogPage {
  records: RawLogRecord[] | null;
  total: number;
  retained: number;
  providers: string[] | null;
  series: RawLogSeries | null;
}

/** The page and narrowing one log read asks for. `qkeys` carries the ids of
 *  the keys whose display name matched the search — names live only in the
 *  browser, so the server cannot resolve them itself. */
export interface LogRead {
  key: string;
  limit: number;
  offset?: number;
  query?: string;
  outcome?: string;
  provider?: string;
  qkeys?: string;
  /** The browser's UTC offset in minutes east, so the chart's buckets land on
   *  the local clock the labels are drawn against. */
  tz?: number;
}

function logSeries(raw: RawLogSeries): LogSeries {
  return {
    start: raw.start,
    end: raw.end,
    bucketMs: raw.bucket_ms,
    traffic: raw.traffic ?? [],
    performance: (raw.performance ?? []).map((bucket) => ({
      start: bucket.start,
      duration: bucket.duration,
      ttft: bucket.ttft,
      mtp: bucket.mtp,
    })),
  };
}

export async function fetchLog(read: LogRead, signal?: AbortSignal): Promise<LogPage> {
  const query = read.query?.trim();
  const body = await getJSON<RawLogPage>(
    withParams("/api/v2/log", {
      key: read.key,
      limit: String(read.limit),
      offset: read.offset ? String(read.offset) : undefined,
      q: query ? query : undefined,
      outcome: read.outcome && read.outcome !== "all" ? read.outcome : undefined,
      provider: read.provider && read.provider !== "all" ? read.provider : undefined,
      qkeys: read.qkeys,
      tz: read.tz ? String(read.tz) : undefined,
    }),
    signal,
  );
  return {
    records: (body.records ?? []).map((record) => ({
    date: record.date,
    time: record.time,
    ts: record.ts,
    key: record.key,
    model: record.model,
    routeModel: record.route_model,
    provider: record.provider,
    reason: record.reason,
    guard: record.guard,
    fp: record.fp,
    status: record.status,
    durationMs: record.duration_ms,
    chkMs: record.chk_ms,
    modMs: record.mod_ms,
    inTok: record.in_tok,
    outTok: record.out_tok,
    think: record.think,
    tp: record.tp,
    lat: record.lat_ms,
    cost: record.cost,
    cr: record.cr,
    cw: record.cw,
    })),
    total: body.total,
    retained: body.retained,
    providers: body.providers ?? [],
    series: body.series ? logSeries(body.series) : null,
  };
}

// --- log summary -----------------------------------------------------------

interface RawLogSummary {
  models: string[] | null;
  totals: { requests: number; cost: number; tokens: number; completion: number; think: number };
}

/** The Stopwatch's read: the models a session can time and the traffic since
 *  it started, folded server-side instead of downloading the log. */
export async function fetchLogSummary(
  read: { key: string; model?: string; since?: number },
  signal?: AbortSignal,
): Promise<LogSummary> {
  const body = await getJSON<RawLogSummary>(
    withParams("/api/v2/log/summary", {
      key: read.key,
      model: read.model || undefined,
      since: read.since ? new Date(read.since).toISOString() : undefined,
    }),
    signal,
  );
  return { models: body.models ?? [], totals: body.totals };
}

// --- expenses --------------------------------------------------------------

interface RawExpenses {
  budget: number;
  credit_spend: number;
  credit_month: string;
  days: { day: string; cost: number; tokens: number }[];
  windows: { model: string; providers: { provider: string; spend: ExpenseData["windows"][number]["providers"][number]["spend"] }[] }[];
}

export async function fetchExpenses(key: string, signal?: AbortSignal): Promise<ExpenseData> {
  const body = await getJSON<RawExpenses>(withKey("/api/v2/expenses", key), signal);
  // The API reports raw token counts; the page works in millions.
  const days: DaySpend[] = body.days.map((day) => ({
    day: day.day,
    cost: day.cost,
    tokens: day.tokens / 1e6,
  }));
  return {
    budget: body.budget,
    creditSpend: body.credit_spend,
    creditMonth: body.credit_month,
    windows: body.windows,
    days,
  };
}

// --- routing ---------------------------------------------------------------

interface RawRoutingRow {
  tag: string;
  month_cost: number | null;
  price_in: number | null;
  price_out: number | null;
  price_cache: number | null;
  blocked: string | null;
  hq: string | null;
  dc: string[] | null;
  tp: number | null;
  mtp: number | null;
  lat: number | null;
  mlat: number | null;
  gpqa: number | null;
  fuzz: number | null;
  tool: number | null;
  json: number | null;
  m_api: number | null;
  m_tool: number | null;
  testing: boolean;
}

interface RawRouting {
  model: string;
  models: string[];
  favorites: string[] | null;
  prediction_tokens: number;
  pin: string | null;
  pin_manual: boolean;
  auto: string | null;
  auto_ttl: string;
  time_weight: string;
  refreshing: boolean;
  endpoints_pending: boolean;
  quality_pending: boolean;
  locations_pending: boolean;
  rows: RawRoutingRow[];
}

function timeWeight(value: string): TimeWeight {
  return (TIME_WEIGHTS as readonly string[]).includes(value) ? (value as TimeWeight) : "balanced";
}

export async function fetchRouting(key: string, model: string, signal?: AbortSignal): Promise<RoutingData> {
  const body = await getJSON<RawRouting>(withKey(withParams("/api/v2/routing", { model }), key), signal);
  const rows: ProviderRow[] = body.rows.map((row) => ({
    tag: row.tag,
    monthCost: row.month_cost,
    priceIn: row.price_in,
    priceOut: row.price_out,
    priceCache: row.price_cache,
    blocked: row.blocked,
    hq: row.hq ?? "",
    dc: row.dc ?? [],
    tp: row.tp,
    mtp: row.mtp,
    lat: row.lat,
    mlat: row.mlat,
    gpqa: row.gpqa,
    fuzz: row.fuzz,
    tool: row.tool,
    json: row.json,
    mApi: row.m_api,
    mTool: row.m_tool,
    testing: row.testing,
  }));
  return {
    model: body.model,
    models: body.models,
    favorites: body.favorites ?? [],
    predictionTokens: body.prediction_tokens,
    pin: body.pin,
    pinManual: body.pin_manual,
    auto: body.auto,
    autoTtl: body.auto_ttl,
    timeWeight: timeWeight(body.time_weight),
    refreshing: body.refreshing,
    endpointsPending: body.endpoints_pending,
    qualityPending: body.quality_pending,
    locationsPending: body.locations_pending,
    rows,
  };
}

/** Pin a model to a provider, or clear the manual override with null. The pin
 *  belongs to the selected key's scope. */
export async function setPin(key: string, model: string, provider: string | null): Promise<void> {
  const path = withKey(withParams("/api/v2/pin", { model }), key);
  if (provider === null) {
    await request<void>(path, { method: "DELETE", parse: false });
    return;
  }
  await putJSON(path, { provider });
}

export async function setTimeWeight(key: string, value: TimeWeight): Promise<void> {
  await putJSON(withKey("/api/v2/weight", key), { value });
}

/** The degradation watchdog for the selected key: its switch and the
 *  instance-wide threshold/window the settings page shows beside it. */
export async function fetchDegradation(key: string, signal?: AbortSignal): Promise<DegradationData> {
  const body = await getJSON<{ degradation: boolean; degradation_threshold: number; degradation_window: string }>(
    withKey("/api/v2/degradation", key),
    signal,
  );
  return { enabled: body.degradation, threshold: body.degradation_threshold, window: body.degradation_window };
}

export async function setDegradation(key: string, enabled: boolean): Promise<void> {
  await putJSON(withKey("/api/v2/degradation", key), { enabled });
}

/** Star or unstar one model for the selected key. Favorites are persisted in the
 *  database, so they survive leaving the page and a restart. */
export async function setFavorite(key: string, model: string, favorite: boolean): Promise<void> {
  await putJSON(withKey("/api/v2/favorites", key), { model, favorite });
}

/** The key's GET /v1/models shortlist. Empty means every upstream model is
 *  advertised, which is the default. */
export async function fetchClientModels(key: string, signal?: AbortSignal): Promise<string[]> {
  const body = await getJSON<{ models: string[] | null }>(withKey("/api/v2/client-models", key), signal);
  return body.models ?? [];
}

/** Add or remove one model from the key's client shortlist and return the
 *  resulting list. */
export async function setClientModel(key: string, model: string, enabled: boolean): Promise<string[]> {
  const body = await putJSON<{ models: string[] }>(withKey("/api/v2/client-models", key), { model, enabled });
  return body.models;
}

interface RawVirtualModel {
  model?: string;
  base?: string;
}

function virtualModels(raw: RawVirtualModel[] | null | undefined): VirtualModel[] {
  return (raw ?? []).map((entry) => ({
    model: entry.model ?? "",
    base: entry.base ?? "",
  }));
}

/** The key's virtual aliases. */
export async function fetchVirtualModels(key: string, signal?: AbortSignal): Promise<VirtualModel[]> {
  const body = await getJSON<{ models: RawVirtualModel[] | null }>(withKey("/api/v2/virtual-models", key), signal);
  return virtualModels(body.models);
}

/** Create or update one virtual alias and return the resulting list. Pass
 *  previous to rename an existing alias in place. */
export async function saveVirtualModel(key: string, entry: VirtualModel, previous?: string): Promise<VirtualModel[]> {
  const payload = previous ? { ...entry, previous } : entry;
  const body = await putJSON<{ models: RawVirtualModel[] }>(withKey("/api/v2/virtual-models", key), payload);
  return virtualModels(body.models);
}

/** Delete one virtual alias and return the resulting list. */
export async function deleteVirtualModel(key: string, model: string): Promise<VirtualModel[]> {
  const body = await request<{ models: RawVirtualModel[] }>(
    withKey(withParams("/api/v2/virtual-models", { model }), key),
    { method: "DELETE" },
  );
  return virtualModels(body.models);
}

// --- recent activity -------------------------------------------------------

interface RawModelActivity {
  model: string;
  requests: number;
  last: string;
  last_ts: string;
}

/** The models requests have recently been sent for, most recent first. This is
 *  the dashboard's model tab list — not the configured catalog, which is mostly
 *  models nobody has asked for. */
export async function fetchActiveModels(key: string, signal?: AbortSignal): Promise<ModelActivity[]> {
  const body = await getJSON<{ models: RawModelActivity[] }>(withKey("/api/v2/active-models", key), signal);
  return body.models.map((entry) => ({
    model: entry.model,
    requests: entry.requests,
    last: entry.last,
    lastTs: entry.last_ts,
  }));
}

// --- provider tests --------------------------------------------------------

export function fetchJob(id: string, signal?: AbortSignal): Promise<ApiJob> {
  return getJSON<ApiJob>(`/api/v2/jobs/${encodeURIComponent(id)}`, signal);
}

/** Waits for a management job to settle. A benchmark is bounded by its own
 *  budget, which grows with the number of providers, so this is only a safety
 *  net for a job that goes missing rather than the real limit. */
async function waitForJob(id: string, timeoutMs: number, signal?: AbortSignal): Promise<string> {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    const job = await fetchJob(id, signal);
    if (job.status !== "running") return job.status;
    if (Date.now() > deadline) return "timeout";
    await new Promise((resolve) => setTimeout(resolve, 700));
  }
}

/** Runs a provider measurement and resolves with the job's final status.
 *  Without a provider it measures every provider of the model — the dashboard's
 *  batch test; with one it is the single-provider test. */
export async function startTest(key: string, model: string, provider?: string, signal?: AbortSignal): Promise<string> {
  const path = withKey(withParams("/api/v2/benchmarks", { model, provider }), key);
  const job = await request<ApiJob>(path, { method: "POST", signal });
  return waitForJob(job.id, 300_000, signal);
}

/** Re-fetches one model's ranked provider list, bypassing the proxy's
 *  once-a-day catalog schedule — the dashboard's `r`. Resolves with the job's
 *  final status so the caller can reload once the new order has committed. */
export async function refreshProviders(key: string, model: string, signal?: AbortSignal): Promise<string> {
  const path = withKey(withParams("/api/v2/refresh", { model }), key);
  const job = await request<ApiJob>(path, { method: "POST", signal });
  return waitForJob(job.id, 60_000, signal);
}

/** Fetches the full OpenRouter catalog into the picker through the API, adding
 *  any model orr has not seen yet. The catalog is shared, not key-scoped, so no
 *  key is sent. Returns how many rows the refresh added. */
export async function refreshModelList(signal?: AbortSignal): Promise<{ added: number; models: string[] }> {
  return request<{ added: number; models: string[] }>("/api/v2/models/refresh", { method: "POST", signal });
}

// --- model catalog (the Models page) ---------------------------------------

interface RawModelCatalogRow {
  id: string;
  name: string;
  providers: number | null;
  provider_history: { day: string; providers: number }[] | null;
  created: number | null;
  tokens: number | null;
  token_share: number | null;
  rank: number | null;
  rank_change_7d: number | null;
  rank_change_30d: number | null;
}

/** The models in OpenRouter's latest public daily top 50, with their provider
 *  trend and age. Provider history comes from dthinkr/openrouter-uptime; the
 *  token share comes from OpenRouter's rankings dataset (CC BY 4.0). */
export async function fetchModelCatalog(signal?: AbortSignal): Promise<ModelCatalogData> {
  const body = await getJSON<{
    models: RawModelCatalogRow[];
    catalog_pending: boolean;
    providers_pending: boolean;
    history_pending: boolean;
    usage_pending: boolean;
    usage_day: string;
  }>("/api/v2/models/catalog", signal);
  return {
    models: body.models.map((row) => ({
      id: row.id,
      name: row.name,
      providers: row.providers,
      providerHistory: (row.provider_history ?? []).map((point) => ({ day: point.day, providers: point.providers })),
      created: row.created,
      tokens: row.tokens,
      tokenShare: row.token_share,
      rank: row.rank,
      rankChange7d: row.rank_change_7d,
      rankChange30d: row.rank_change_30d,
    })),
    catalogPending: body.catalog_pending,
    providersPending: body.providers_pending,
    historyPending: body.history_pending,
    usagePending: body.usage_pending,
    usageDay: body.usage_day,
  };
}


// --- rule sets (guardrail rule engines) ------------------------------------

/** The compiled-in guardrail rule sets and their rules. Instance-global, so no
 *  key is sent. */
export async function fetchRuleSets(signal?: AbortSignal): Promise<RuleSetsData> {
  // The API's list is snake_case (`rule_sets`); the view speaks camelCase.
  const body = await getJSON<{
    mode: string;
    action: string;
    rule_sets: RuleSetsData["ruleSets"] | null;
  }>("/api/v2/rulesets", signal);
  return { mode: body.mode, action: body.action, ruleSets: body.rule_sets ?? [] };
}

// --- guardrails ------------------------------------------------------------

/** The recent verdicts and the live allow windows, scoped to the keys the
 *  signed-in user has claimed; the Guardrails page shows the selected key's rows
 *  or — with `ALL_KEYS` — every claimed key's. The local CLI's global window is
 *  not returned here. */
export interface GuardrailRead {
  /** `all` spans every key the signed-in user has claimed; a key id narrows to
   *  that key. */
  key: string;
  limit?: number;
  offset?: number;
  query?: string;
  /** blocked | observed | unavailable; empty or `all` means no filter. */
  action?: string;
  /** input | tool_result | output; empty or `all` means no filter. */
  phase?: string;
}

export async function fetchGuardrails(read: GuardrailRead, signal?: AbortSignal): Promise<GuardrailsData> {
  // Go marshals a nil slice as `null`, so either list can arrive absent even
  // though the view type treats both as present. The page is narrow; `total`
  // says how many verdicts the filters match across every page.
  const body = await getJSON<{
    verdicts: GuardrailsData["events"] | null;
    allows: GuardAllow[] | null;
    total: number;
  }>(
    withParams("/api/v2/guardrails", {
      key: read.key,
      limit: read.limit === undefined ? undefined : String(read.limit),
      offset: read.offset ? String(read.offset) : undefined,
      q: read.query,
      action: read.action === "all" ? undefined : read.action,
      phase: read.phase === "all" ? undefined : read.phase,
    }),
    signal,
  );
  return { events: body.verdicts ?? [], allows: body.allows ?? [], total: body.total };
}

/** Open a window on a key the signed-in user owns (`duration` in the 5m–1h
 *  range), or on a single infraction (`id` with its `key`, which the server
 *  holds for a short fixed span). A window always names a key; the global window
 *  is the local CLI's alone. */
export async function allowGuardrail(input: { key?: string; id?: string; duration?: string }): Promise<GuardAllow> {
  return postJSON<GuardAllow>("/api/v2/guardrails/allow", input);
}

/** Close the key-scoped window named by `key`/`id`. */
export async function revokeGuardrail(input: { key?: string; id?: string }): Promise<void> {
  await request<void>(withParams("/api/v2/guardrails/allow", { key: input.key, id: input.id }), {
    method: "DELETE",
    parse: false,
  });
}
