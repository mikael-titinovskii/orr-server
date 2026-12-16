// The shapes the pages render. These mirror orr's management API but in the
// camelCase the components use, so the mapping lives in one place (client.ts)
// rather than in every column definition.

export interface KeyInfo {
  /** The salted hash. Safe to pass as `key=`; it is the identity. */
  id: string;
  /** A short hash tag for display only. */
  short: string;
  /** User-assigned name. Empty until someone names the key. */
  name: string;
  /** Palette name (`blue`, `amber`, …); empty until someone picks one. The
   *  client shows a deterministic default colour for an empty value. */
  color: string;
  /** Requests this key has served. */
  requests: number;
  /** Total spend recorded for this key, in USD. */
  spend: number;
  /** The email that owns the key. */
  owner?: string;
}

/** What to show for a key: its name, else its short hash tag. */
export function keyDisplay(key: KeyInfo): string {
  return key.name || `#${key.short}`;
}

/** The key parameter asking the API for every key the signed-in user has
 *  claimed, merged into one log. A real key id is a hex hash, so the word cannot
 *  collide with one. */
export const ALL_KEYS = "all";

export interface SessionUser {
  email: string;
  name: string;
  role: string;
  lastLoginAt: string | null;
}

/** The sign-in door the server offers. `dex` adds a provider button, but the
 *  password form stays reachable either way as the operator's fallback. */
export interface AuthConfig {
  type: "password" | "dex";
  /** Where to send the browser to begin Dex sign-in; empty in password mode. */
  dexLoginUrl: string;
}

/** The instance's traffic totals, as the stats endpoint reports them. */
export interface ApiStats {
  request_count: number;
  session_request_count: number;
  /** Requests being proxied right now — the live "handling traffic" signal. */
  in_flight: number;
  /** UTC day (YYYY-MM-DD) to USD spent. */
  daily_costs_usd: Record<string, number>;
  /** UTC day to raw prompt+completion token count. */
  daily_tokens: Record<string, number>;
  average_ttft_ms: number | null;
  average_tokens_per_second: number | null;
  latency_p50_ms: number | null;
  latency_p95_ms: number | null;
  /** When the newest recent block on one of the user's keys happened, RFC3339;
   *  absent when nothing is unresolved. The sidebar's warning dot and the tab
   *  title follow it, and forget a block the operator has already opened the
   *  Guardrails page to look at. */
  guardrail_attention_at?: string;
}

/** One model requests have recently been sent for — the dashboard's tab list. */
export interface ModelActivity {
  model: string;
  /** Requests for this model inside the activity window. */
  requests: number;
  /** When the last one finished, HH:MM:SS. */
  last: string;
  /** The same moment as a full timestamp, for comparing against a dismissal. */
  lastTs: string;
}

/** A management job, as the benchmarks and jobs endpoints report it. */
export interface ApiJob {
  id: string;
  kind: string;
  model: string;
  provider?: string;
  status: string;
  error: string | null;
}

export const TIME_WEIGHTS = ["price", "balanced", "performance"] as const;
export type TimeWeight = (typeof TIME_WEIGHTS)[number];

export interface ProviderRow {
  tag: string;
  monthCost: number | null;
  priceIn: number | null;
  priceOut: number | null;
  priceCache: number | null;
  /** Non-null means orr could not reach this provider (⊘, unpinnable); the value
   *  is the reason it is unavailable. */
  blocked: string | null;
  /** The provider's declared headquarters country code; empty when it declares
   *  none. Provider-level metadata, not a per-request destination. */
  hq: string;
  /** The countries the provider declares as datacenter locations, sorted; empty
   *  when it declares none. */
  dc: string[];
  tp: number | null;
  mtp: number | null;
  lat: number | null;
  mlat: number | null;
  gpqa: number | null;
  fuzz: number | null;
  tool: number | null;
  json: number | null;
  mApi: number | null;
  mTool: number | null;
  /** True while a benchmark is measuring this provider, whoever started it —
   *  read from the server so the row spinner survives a reload and shows on
   *  every open page, not only the tab that clicked Test all. */
  testing: boolean;
}

/** A per-key alias that resolves to a base model; its provider is controlled
 *  through the normal Routing page. */
export interface VirtualModel {
  model: string;
  base: string;
}

export interface RoutingData {
  model: string;
  models: string[];
  /** The models this key starred, in the order they were added. */
  favorites: string[];
  /** The daily token volume the API priced `monthCost` at. The table scales it
   *  to the volume the prediction selector quotes, so it must be the same basis
   *  the server used rather than a client constant. */
  predictionTokens: number;
  pin: string | null;
  pinManual: boolean;
  /** The automatic pin (orr's own choice) and how long it has left. A manual
   *  override replaces it, so nothing is reported while one is in force. */
  auto: string | null;
  autoTtl: string;
  timeWeight: "price" | "balanced" | "performance";
  /** True while a provider-order refresh is in flight for this model, whoever
   *  started it. Read from the server so the indicator survives a reload and
   *  shows up on every open page, not only the tab that clicked. */
  refreshing: boolean;
  /** True while this model's endpoint list is still missing or stale, so the
   *  price/throughput/latency columns are blank. Reading the model starts the
   *  fetch; the page re-asks shortly while this holds. */
  endpointsPending: boolean;
  /** True while this model's OpenRouter quality scores are missing or stale, so
   *  the GPQA/Fuzz/error columns are blank or old. Same deal: the read starts
   *  the fetch and the page re-asks shortly while this holds. */
  qualityPending: boolean;
  /** True while the shared provider-location catalog is missing or stale, so the
   *  HQ and DC columns are blank. Same contract: the read starts the fetch and
   *  the page re-asks shortly while this holds. */
  locationsPending: boolean;
  rows: ProviderRow[];
}

/** The degradation watchdog for one key: the per-key switch plus the
 *  instance-wide rule it applies. */
export interface DegradationData {
  enabled: boolean;
  /** Fraction of baseline below which a provider is re-benchmarked. */
  threshold: number;
  /** How far back the watchdog compares traffic, e.g. "2m". */
  window: string;
}

export interface LogRecord {
  date: string; // YYYY-MM-DD Wnn (the day and its ISO week)
  time: string; // HH:MM:SS
  ts: string; // RFC3339, for ordering and session windows
  key: string; // API key the request arrived on
  model: string;
  routeModel?: string; // base model a virtual alias was sent to
  provider: string;
  reason?: string; // reasoning effort requested
  guard?: string; // guard outcome cell, e.g. "blk out:hf .97"
  fp?: string; // guardrail infraction id, blank when no rail judged the request
  status: number;
  durationMs?: number;
  chkMs?: number; // guard check, non-classifier
  modMs?: number; // guard check, classifier share
  inTok?: number;
  outTok?: number;
  think?: number; // reasoning share of output, percent
  tp?: number; // output tokens per second
  lat?: number; // time to first token, ms
  cost?: number;
  cr?: number; // cache-read tokens
  cw?: number; // cache-write tokens
}

/** One bucket of the log's traffic chart: requests split by the table's row
 *  tone. The API builds these, so the payload stays the same size whatever the
 *  retained ring holds. */
export interface LogTrafficBucket {
  start: number; // epoch ms
  clean: number;
  flagged: number;
  error: number;
  total: number;
}

/** Nearest-rank percentiles for one metric in one bucket; null when no request
 *  in that bucket carries the metric (a gap in the line). */
export interface LogPercentiles {
  samples: number;
  p50: number | null;
  p95: number | null;
}

export interface LogPerformanceBucket {
  start: number;
  duration: LogPercentiles | null;
  ttft: LogPercentiles | null;
  mtp: LogPercentiles | null;
}

/** The charts' window and buckets, aggregated server-side over every record
 *  the filters match — not over the page on screen. */
export interface LogSeries {
  start: number;
  end: number;
  bucketMs: number;
  traffic: LogTrafficBucket[];
  performance: LogPerformanceBucket[];
}

/** One read of the request log: a page of rows plus what the page needs around
 *  it. `total` is every row the filters match across all pages, `retained` the
 *  scope before filtering, and `providers` the picker's options. */
export interface LogPage {
  records: LogRecord[];
  total: number;
  retained: number;
  providers: string[];
  series: LogSeries | null;
}

/** The Stopwatch's read: the models a session can time and the traffic since
 *  it started, folded server-side instead of downloading the log. */
export interface LogTotals {
  requests: number;
  cost: number;
  tokens: number;
  completion: number;
  think: number;
}

export interface LogSummary {
  models: string[];
  totals: LogTotals;
}

export interface SpendWindow {
  m1: number;
  m10: number;
  m60: number;
  m8h: number;
}

export interface ProviderSpend {
  provider: string;
  spend: SpendWindow;
}

export interface ModelSpend {
  model: string;
  providers: ProviderSpend[];
}

export interface DaySpend {
  day: string; // YYYY-MM-DD
  cost: number;
  tokens: number; // in millions
}

export interface ExpenseData {
  /** The account's OpenRouter monthly limit, shared by every key; 0 when none
   *  is reported. */
  budget: number;
  /** The account's month-to-date spend as OpenRouter reports it, and the billing
   *  month that figure belongs to. */
  creditSpend: number;
  creditMonth: string;
  windows: ModelSpend[];
  days: DaySpend[]; // chronological, oldest first
}

export const SPEND_WINDOWS = ["m1", "m10", "m60", "m8h"] as const;
export const SPEND_WINDOW_LABELS: Record<(typeof SPEND_WINDOWS)[number], string> = {
  m1: "1m",
  m10: "10m",
  m60: "60m",
  m8h: "8h",
};

/** The workload stops the projection prices, in tokens per day. */
export const PREDICTION_DAYS = [50, 100, 300, 500, 700, 1000] as const;

/** One guardrail verdict — a request the sidecar judged, blocked or observed.
 *  `key` scopes it to the key it arrived on and `id` fingerprints the infraction
 *  (surface + rail + judged text), which is what an individual allow targets. */
export interface GuardEvent {
  time: string; // RFC3339
  phase: string; // input | tool_result | output
  rail: string;
  model: string;
  provider: string;
  key?: string;
  /** The signed-in owner the key is claimed by, when it is claimed. */
  user?: string;
  id?: string;
  action: "blocked" | "observed" | "unavailable";
  status: number;
  text?: string; // the sample the rail judged, truncated
  label?: string; // classifier verdict, e.g. "MALICIOUS 0.973"
  reason?: string; // the rule's own explanation of what it objects to
}

/** A live allow window. An empty `key` covers every key and an empty `id` every
 *  infraction, so the pair ("", "") is the global window the CLI opens. */
export interface GuardAllow {
  until: string; // RFC3339
  key?: string;
  id?: string;
}

export interface GuardrailsData {
  events: GuardEvent[];
  allows: GuardAllow[];
  /** Every verdict the read's filters match, across all pages. */
  total: number;
}

/** The windows offered for a key-scoped allow, per the CLI's 5m–1h range. */
export const GUARD_ALLOW_DURATIONS = ["5m", "15m", "30m", "1h"] as const;
export type GuardAllowDuration = (typeof GUARD_ALLOW_DURATIONS)[number];

/** One guardrail rule as the Rule sets page lists it. */
export interface RuleSetRule {
  id: string;
  reason: string;
  /** input | output | tool_call | tool_result. */
  surface: string;
  /** The canonical tool a tool_* rule is scoped to; empty otherwise. */
  tool: string;
  enabled: boolean;
}

/** A guardrail rule set: its surfaces and every rule it holds. */
export interface RuleSet {
  name: string;
  enabled: boolean;
  surfaces: string[];
  rules: RuleSetRule[];
}

/** The compiled-in guardrail engine: its settings and rule sets. */
export interface RuleSetsData {
  mode: string;
  action: string;
  ruleSets: RuleSet[];
}

/** One configured model as the Models page lists it: the metadata OpenRouter
 *  publishes plus the number of providers that serve it. A null field is data
 *  the catalog did not answer, not a zero. */
/** One UTC day of a model's provider count, as the community endpoint archive
 *  recorded it. */
export interface ProviderHistoryPoint {
  /** YYYY-MM-DD. */
  day: string;
  providers: number;
}

/** One model on the Models page. Once OpenRouter's daily ranking is loaded the
 *  page only lists models in its public top 50, so the token fields are the
 *  reason a row is there. */
export interface ModelCatalogRow {
  id: string;
  name: string;
  /** How many providers OpenRouter currently lists, or the archive's newest
   *  count when the proxy has not fetched that model's endpoint list yet. */
  providers: number | null;
  /** The provider-count trend, oldest day first; days the model was absent from
   *  the catalog have no point. */
  providerHistory: ProviderHistoryPoint[];
  /** Unix seconds when the model entered OpenRouter's catalog; null when the
   *  catalog published none. */
  created: number | null;
  /** Tokens carried on the most recent completed UTC day; null when the model
   *  was outside the public top 50. */
  tokens: number | null;
  /** Share of that day's public OpenRouter token traffic, 0..1. */
  tokenShare: number | null;
  /** Position in that day's public top 50; null outside it. */
  rank: number | null;
  /** Rank change over the previous 7 days; positive means it climbed. */
  rankChange7d: number | null;
  /** Rank change over the previous 30 days; positive means it climbed. */
  rankChange30d: number | null;
}

/** The Models page payload: the ranked models, plus which background feeds are
 *  still filling in. */
export interface ModelCatalogData {
  models: ModelCatalogRow[];
  catalogPending: boolean;
  providersPending: boolean;
  historyPending: boolean;
  usagePending: boolean;
  /** The UTC day the token share describes; empty until it lands. */
  usageDay: string;
}
