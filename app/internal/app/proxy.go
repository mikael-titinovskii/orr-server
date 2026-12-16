package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/loop"
	"github.com/mikael-titinovskii/orr-server/internal/sse"
)

const maxRequestBodyBytes = 64 << 20

var errRequestBodyTooLarge = errors.New("request body exceeds 64 MiB")

type proxy struct {
	cfg              config
	upstream         *url.URL
	client           *http.Client
	guardrailsClient *http.Client
	verdicts         *verdictLog
	stats            *stats
	// scopes holds one stats instance per API key, with stats itself as the
	// default ("") scope. The request path reads the key's own scope; the TUI,
	// benchmarks and the instance-level key list read the default one.
	scopes   *statsSet
	routing  *routingState
	registry *modelRegistry
	// refreshGate is the instance-wide single slot the catalog and provider-order
	// refreshes share, so repeated clicks cannot fan out into a burst of
	// OpenRouter requests. See refreshGate.
	refreshGate    *refreshGate
	trackEndpoints bool
	dailyMu        sync.Mutex
	dailyReady     map[string]chan struct{}
	dailyWG        sync.WaitGroup
	dailyClosed    bool
	recoveryWanted map[string]bool
	// degradationMu guards the watchdog's cooldown and scan throttle, which the
	// request path and the dashboard both touch.
	degradationMu      sync.Mutex
	degradationLast    map[string]time.Time
	degradationChecked map[string]time.Time
	// degradationWanted carries the provider a degradation run must re-measure: set
	// by the launcher, and also by a conviction that arrives while another run holds
	// the model. The run drops that provider's pooled rounds before its pings and
	// consumes the cooldown; a conviction it was too late to answer is dropped and
	// re-derived by the next scan.
	degradationWanted map[string]string
	rateLimitMu       sync.Mutex
	rateLimitRuns     map[rateLimitKey]int
	// guardrailAllowMu guards the operator windows the dashboard's Guardrails
	// page opens: while one covers a request's key and infraction, a blocked
	// verdict is recorded instead of enforced.
	guardrailAllowMu sync.Mutex
	guardrailAllows  []guardrailAllow
	// Test seams for the daily benchmark coordinator. Production uses
	// testProvider and dailyBenchmarkGate when these are unset.
	dailyTestProvider func(context.Context, string, string, int) (providerTestSample, error)
	dailyGate         time.Duration
	// claimed is the in-memory allow-set: a key must be claimed in Settings
	// before it may proxy.
	claimedMu sync.RWMutex
	claimed   map[string]bool
	// creditPolled throttles the per-key credit poll. The raw token exists only
	// on the request that carried it, so the key's OpenRouter limit is refreshed
	// from that traffic instead of being stored.
	creditPollMu sync.Mutex
	creditPolled map[string]time.Time
	now          func() time.Time
	// leadership gates serving on the database lease. nil means there is nothing
	// to wait for: the test suite drives the proxy directly, and a single
	// process would be the only writer anyway.
	leadership *leaderGate
}

type rateLimitKey struct {
	model    string
	provider string
}

// providerTestSample is one provider's benchmark outcome: median throughput,
// median time to first token, median total latency, and how many rounds
// succeeded.
type providerTestSample struct {
	tps     float64
	ttft    time.Duration
	latency time.Duration
	samples int
}

func newProxy(cfg config) (*proxy, error) {
	u, err := url.Parse(strings.TrimRight(cfg.Upstream, "/"))
	if err != nil {
		return nil, err
	}
	if u.Scheme == "http" && cfg.OpenRouterAPIKey != "" {
		log.Printf("warning: forwarding the OpenRouter API key over plain http to %s", u.Host)
	}
	routing := newRoutingState(cfg.Models, cfg.PinTTL)
	if cfg.db != nil {
		routing.setPersistModels(cfg.db.SaveModels)
	}
	defaultStats := newStats()
	p := &proxy{
		cfg:                cfg,
		upstream:           u,
		stats:              defaultStats,
		scopes:             newStatsSet(defaultStats),
		routing:            routing,
		registry:           newModelRegistry(&http.Client{Timeout: 20 * time.Second}, cfg.Upstream, cfg.openRouterKey(), cfg.Listen, cfg.PublicURL, cfg.RegistryProviderID, registryTTL),
		refreshGate:        newRefreshGate(),
		guardrailsClient:   &http.Client{Timeout: 2 * time.Second},
		dailyReady:         make(map[string]chan struct{}),
		recoveryWanted:     make(map[string]bool),
		degradationLast:    make(map[string]time.Time),
		degradationChecked: make(map[string]time.Time),
		degradationWanted:  make(map[string]string),
		rateLimitRuns:      make(map[rateLimitKey]int),
		claimed:            make(map[string]bool),
		creditPolled:       make(map[string]time.Time),
		now:                time.Now,
		client: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			MaxIdleConns:          100,
			MaxIdleConnsPerHost:   100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			ExpectContinueTimeout: time.Second,
		}},
	}
	// Virtual aliases read their base model's endpoints, quality, and benchmark
	// pool, while pins and refusals stay keyed by the alias itself.
	p.routing.virtualBase = func(keyID, model string) (string, bool) {
		entry, ok := p.keyStats(keyID).virtualModel(model)
		if !ok {
			return "", false
		}
		return entry.Base, true
	}
	// The registry document answers for the key its fetch names, so a client
	// shortlist also narrows what kimi-code imports; an unnamed fetch uses the
	// instance scope.
	p.registry.shortlist = func(r *http.Request) []string {
		return p.keyStats(p.registryKeyID(r)).clientModelsSnapshot()
	}
	p.registry.virtuals = func(r *http.Request) []virtualModel {
		return p.keyStats(p.registryKeyID(r)).virtualModelsSnapshot()
	}
	return p, nil
}

// setClock points the proxy, routing, and stats clocks at the same source so
// tests control every time-dependent decision from one place instead of
// keeping three fields in sync by hand.
func (p *proxy) setClock(now func() time.Time) {
	p.now = now
	p.routing.now = now
	p.stats.now = now
	p.scopes.setClock(now)
}

// scopedKey is the routing/stats scope a request belongs to. A key the
// instance does not serve falls back to the default scope; a claimed key gets
// its own.
func (p *proxy) scopedKey(keyID string) string {
	if keyID == "" || !p.isClaimed(keyID) {
		return ""
	}
	return keyID
}

// keyStats is the stats scope of the key a request arrived on. A key the
// instance does not serve — no key at all, or one that has not been claimed —
// falls back to the default scope, so its record still reaches the instance
// log without creating a tenant.
func (p *proxy) keyStats(keyID string) *stats {
	keyID = p.scopedKey(keyID)
	if keyID == "" {
		return p.stats
	}
	return p.scopes.get(keyID)
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/health" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
		return
	}
	// Readiness is leadership: a standby keeps a warm database handle but must
	// stay out of the Service's endpoints until it holds the lease.
	if r.URL.Path == "/ready" {
		w.Header().Set("Content-Type", "application/json")
		if !p.leadership.serving() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"status":"standby"}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok"}`)
		return
	}
	if !p.leadership.serving() && !p.leadership.await(r.Context(), handoverWait) {
		writeStandby(w)
		return
	}
	if r.URL.Path == "/registry.json" {
		p.registry.ServeJSON(w, r)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/v1/") {
		if p.cfg.WebDir != "" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			serveWebDir(p.cfg.WebDir, w, r)
			return
		}
		writeError(w, http.StatusNotFound, "only /v1/* routes are supported")
		return
	}
	// Reject dot segments: the raw path is appended to the upstream path, so
	// "/v1/../key" would otherwise reach upstream endpoints outside /v1.
	if containsDotSegment(r.URL.Path) {
		writeError(w, http.StatusBadRequest, "invalid path")
		return
	}

	record, err := p.forward(w, r)
	p.keyStats(record.KeyID).record(record)
	if event, ok := guardrailEventFor(record); ok {
		// The audit line names who the infraction belongs to, not only the key
		// hash: a key is resolved to its claimed owner here, where a verdict is
		// rare enough that one read is cheap.
		owner := p.keyOwner(record.KeyID)
		event.User = owner
		if p.verdicts != nil {
			if err := p.verdicts.write(event); err != nil {
				log.Printf("guardrails: write verdict log: %v", err)
			}
		}
		if record.GuardBlocked {
			log.Printf("guardrails blocked %s %s phase=%s rail=%s model=%s provider=%s key=%s user=%s sample=%q", record.Method, record.Path, record.GuardPhase, record.GuardRail, record.Model, record.Provider, shortID(record.KeyID), owner, previewLine(record.GuardText))
		} else if record.GuardObserved {
			log.Printf("guardrails would block %s %s phase=%s rail=%s model=%s provider=%s key=%s user=%s sample=%q", record.Method, record.Path, record.GuardPhase, record.GuardRail, record.Model, record.Provider, shortID(record.KeyID), owner, previewLine(record.GuardText))
		}
	}
	p.observeProviderFailure(record)
	p.observeProviderDegradation(record)
	if err != nil && !errors.Is(err, r.Context().Err()) {
		log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
	}
	if p.cfg.LogRequests {
		log.Printf("%s", formatRecord(record))
	}
}

// logUpstreamError reports a failed upstream answer with the reason it gave for
// it. The status alone cannot tell an image the provider refused from a body it
// will not take or a key it does not accept, and the error body is the only
// place it says which. It is bounded to one line, like a guard sample.
func logUpstreamError(method, path string, record requestRecord, status int, body []byte, size int) {
	line := fmt.Sprintf("upstream %s %s returned %d for model=%s provider=%s request=%d bytes",
		method, path, status, record.Model, record.Provider, size)
	if detail := upstreamErrorDetail(body); detail != "" {
		line += ": " + detail
	}
	log.Printf("%s", line)
}

// upstreamErrorDetail reads the message out of an error body. Providers wrap it
// differently — under error.message, message, or detail — and an unrecognized
// shape is quoted as it arrived rather than dropped.
func upstreamErrorDetail(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var payload struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal(body, &payload); err == nil {
		for _, text := range []string{payload.Error.Message, payload.Message, payload.Detail} {
			if strings.TrimSpace(text) != "" {
				return previewLine(text)
			}
		}
	}
	return previewLine(string(body))
}

func containsDotSegment(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

// forwardAttemptLimit bounds one client request to trying each configured
// provider at most once. More than one provider can be blocked by the same
// account policy, so stopping after a fixed second attempt can leak the second
// refusal even though a routable third provider remains. Provider-attributed
// 429s may also use this budget once their configured failover threshold is
// reached; every other non-policy failure is forwarded immediately.
func forwardAttemptLimit(routing *routingState, model, selected string) int {
	cfg, configured := routing.modelConfig(model)
	if !configured {
		return 1
	}
	providers := cfg.Order
	if len(providers) == 0 {
		providers = cfg.Only
	}
	unique := make(map[string]struct{}, len(providers)+1)
	for _, provider := range providers {
		if provider != "" {
			unique[provider] = struct{}{}
		}
	}
	if selected != "" {
		unique[selected] = struct{}{}
	}
	return max(1, len(unique))
}

// firstTokenClock stamps when an upstream response actually started: the first
// non-comment byte the provider sent. A stream may open with SSE comment
// keep-alives while the provider is still queued, and a comment is not a token;
// the first data line is where generation begins, which is the moment
// OpenRouter's own latency reports.
//
// The body cannot be measured at the client boundary. The guardrail response
// gate holds a prefix before forwarding, so a forward-time stamp lands at the
// gate's release — for a thinking model, after its whole reasoning phase — and
// the tokens generated during the hold then divide by a generation window that
// excludes them, inflating mTp as well as mLat.
type firstTokenClock struct {
	mu          sync.Mutex
	streaming   bool
	now         func() time.Duration
	elapsed     time.Duration
	marked      bool
	atLineStart bool
	comment     bool
}

func newFirstTokenClock(streaming bool, now func() time.Duration) *firstTokenClock {
	return &firstTokenClock{streaming: streaming, now: now, atLineStart: true}
}

// observe scans one chunk of upstream bytes for the start of the response.
//
// It deliberately does not go through sse.ForEachDataLine: it reads the stream byte
// by byte to find the first non-comment byte, whatever field carries it, because a
// comment line is not a token. That is not the data:-payload rule the shared helper
// implements, so the two must not be merged.
func (c *firstTokenClock) observe(chunk []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.marked {
		return
	}
	for _, b := range chunk {
		if !c.streaming {
			c.stamp()
			return
		}
		if c.comment {
			if b == '\n' {
				c.comment, c.atLineStart = false, true
			}
			continue
		}
		if c.atLineStart {
			if b == '\n' || b == '\r' {
				continue
			}
			if b == ':' {
				c.comment, c.atLineStart = true, false
				continue
			}
			c.stamp()
			return
		}
		if b == '\n' {
			c.atLineStart = true
		}
	}
}

func (c *firstTokenClock) stamp() {
	c.elapsed, c.marked = c.now(), true
}

func (c *firstTokenClock) first() (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.elapsed, c.marked
}

// firstTokenBody feeds every upstream read into the clock at the source, before
// any proxy-side buffering — the guardrail prefix gate included — can delay it.
type firstTokenBody struct {
	io.ReadCloser
	clock *firstTokenClock
}

func (b *firstTokenBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.clock.observe(p[:n])
	}
	return n, err
}

// requestKeyID is the identity of the API key a proxied request arrived on.
// Nothing is written for an unseen key: the `keys` row is created when its
// holder claims it in Settings, so the database never records keys nobody owns,
// and a key that is presented but unclaimed is refused without leaving a trace.
func (p *proxy) requestKeyID(r *http.Request) string {
	token := bearerToken(r)
	if token == "" {
		return ""
	}
	return p.keyIdentity(token)
}

// registryKeyID names the key a /registry.json fetch is for. kimi-code stores
// the credential a registry was imported with and sends it as a Bearer token on
// refresh; ?key= is the explicit alternative for a public registry. Neither
// names one, so the fetch is answered by the instance scope.
func (p *proxy) registryKeyID(r *http.Request) string {
	if value := strings.TrimSpace(r.URL.Query().Get("key")); value != "" {
		// The registry URL's ?key= is usually the raw client token (hashed like
		// a Bearer credential), but accept the management API's key hash too: a
		// caller that already named a key by its hash should get the same view.
		// Only a claimed key id is returned; the endpoint is unauthenticated, so
		// an unknown value must not reach scope creation.
		if p.isClaimed(value) {
			return value
		}
		if id := p.keyIdentity(value); p.isClaimed(id) {
			return id
		}
		return ""
	}
	if id := p.requestKeyID(r); p.isClaimed(id) {
		return id
	}
	return ""
}

// loadClaimedKeys fills the proxy's allow-set from the database at startup.
func (p *proxy) loadClaimedKeys() {
	if p.cfg.db == nil {
		return
	}
	keys, err := p.cfg.db.ClaimedKeys()
	if err != nil {
		log.Printf("load claimed keys: %v", err)
		return
	}
	p.claimedMu.Lock()
	for _, key := range keys {
		p.claimed[key] = true
	}
	p.claimedMu.Unlock()
}

// markClaimed admits a key the moment Settings claims it, without a restart.
func (p *proxy) markClaimed(keyID string) {
	p.claimedMu.Lock()
	p.claimed[keyID] = true
	p.claimedMu.Unlock()
}

func (p *proxy) isClaimed(keyID string) bool {
	p.claimedMu.RLock()
	defer p.claimedMu.RUnlock()
	return p.claimed[keyID]
}

// forgetClaimed evicts a revoked key from the allow-set immediately, so its
// next request is refused without waiting for a restart.
func (p *proxy) forgetClaimed(keyID string) {
	p.claimedMu.Lock()
	delete(p.claimed, keyID)
	p.claimedMu.Unlock()
}

// forwardState carries the mutable state of one proxied request across the
// prepare, attempt and finalize phases forward is split into.
type forwardState struct {
	w        http.ResponseWriter
	incoming *http.Request
	started  time.Time
	scoped   string
	st       *stats
	record   requestRecord

	body           io.Reader
	modified       []byte
	namedEndpoints int
	target         url.URL
	maxAttempts    int
	// virtual is the alias this request was resolved from, if any. It is
	// carried across re-prepared attempts so failover keeps the alias identity
	// while the upstream body continues to name the base model.
	virtual *virtualModel

	resp      *http.Response
	errorBody []byte
}

func (p *proxy) forward(w http.ResponseWriter, incoming *http.Request) (requestRecord, error) {
	started := p.now()
	fs := &forwardState{
		w:        w,
		incoming: incoming,
		started:  started,
		record:   requestRecord{Time: started, Method: incoming.Method, Path: incoming.URL.Path, KeyID: p.requestKeyID(incoming)},
	}
	// A key that arrives on the proxy but has not been claimed in Settings is
	// refused before it can spend the account's credits.
	if fs.record.KeyID != "" && p.cfg.db != nil && !p.isClaimed(fs.record.KeyID) {
		writeError(w, http.StatusForbidden, "this API key is not claimed; claim it in Settings → Keys")
		fs.record.fail(started, http.StatusForbidden)
		return fs.record, nil
	}
	if token := bearerToken(incoming); token != "" && fs.record.KeyID != "" {
		p.pollKeyCredits(token, fs.record.KeyID)
	}
	fs.st = p.keyStats(fs.record.KeyID)
	fs.scoped = p.scopedKey(fs.record.KeyID)
	fs.st.beginRequest()
	defer fs.st.endRequest()

	if stopped, err := p.prepareForwardRequest(fs); stopped {
		return fs.record, err
	}
	if stopped, err := p.guardForwardInput(fs); stopped {
		return fs.record, err
	}
	fs.target = upstreamTarget(p.upstream, incoming)
	fs.maxAttempts = forwardAttemptLimit(p.routing, fs.record.routingModel(), fs.record.Provider)
	if fs.virtual != nil {
		if endpoints := len(p.routing.endpoints(fs.virtual.Base)); endpoints > fs.maxAttempts {
			fs.maxAttempts = endpoints
		}
	}

	if stopped, err := p.runForwardAttempts(fs); stopped {
		return fs.record, err
	}
	return p.finalizeForward(fs)
}

// upstreamTarget is the upstream URL a client request maps to: orr's configured
// base path with the client's /v1 prefix stripped and its query string carried
// over. It is pure, so the path composition can be asserted without a proxy.
func upstreamTarget(base *url.URL, incoming *http.Request) url.URL {
	target := *base
	target.Path = strings.TrimRight(base.Path, "/") + strings.TrimPrefix(incoming.URL.Path, "/v1")
	target.RawQuery = incoming.URL.RawQuery
	return target
}

// clientModelListLimit bounds the body filtered for GET /v1/models. The list is
// a few hundred kilobytes; the cap keeps a mistaken upstream from buffering
// without limit.
const clientModelListLimit = 8 << 20

// filterClientModels answers GET /v1/models from the upstream body filtered to
// the request key's shortlist. It reports handled=false when the request is not
// a successful model list or the key has no shortlist, leaving the ordinary
// passthrough in place. A body that is not the expected JSON shape is forwarded
// unchanged rather than dropped, so a shortlist never makes the answer worse.
func (p *proxy) filterClientModels(fs *forwardState) (bool, error) {
	if fs.incoming.Method != http.MethodGet || fs.incoming.URL.Path != "/v1/models" {
		return false, nil
	}
	if fs.resp.StatusCode < 200 || fs.resp.StatusCode >= 300 {
		return false, nil
	}
	shortlist := fs.st.clientModelsSnapshot()
	virtuals := fs.st.virtualModelsSnapshot()
	if len(shortlist) == 0 && len(virtuals) == 0 {
		return false, nil
	}
	defer fs.resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(fs.resp.Body, clientModelListLimit+1))
	if err != nil {
		writeError(fs.w, http.StatusBadGateway, "could not read the model list")
		fs.record.fail(fs.started, http.StatusBadGateway)
		return true, nil
	}
	if len(body) > clientModelListLimit {
		// Too large to filter: forward the upstream answer unchanged rather than
		// truncating it into invalid JSON with a rewritten Content-Length.
		copyHeaders(fs.w.Header(), fs.resp.Header)
		fs.w.WriteHeader(fs.resp.StatusCode)
		if _, err := fs.w.Write(body); err != nil {
			fs.record.Duration, fs.record.Err = p.now().Sub(fs.started), true
			return true, err
		}
		if _, err := io.Copy(fs.w, fs.resp.Body); err != nil {
			fs.record.Duration, fs.record.Err = p.now().Sub(fs.started), true
			return true, err
		}
		fs.record.Duration = p.now().Sub(fs.started)
		return true, nil
	}
	filtered, ok := filterModelListBody(body, shortlist, virtuals)
	if !ok {
		filtered = body
	}
	copyHeaders(fs.w.Header(), fs.resp.Header)
	// The filtered body is written in one piece, so the upstream length no
	// longer applies.
	fs.w.Header().Set("Content-Length", strconv.Itoa(len(filtered)))
	fs.w.WriteHeader(fs.resp.StatusCode)
	if _, err := fs.w.Write(filtered); err != nil {
		fs.record.Duration, fs.record.Err = p.now().Sub(fs.started), true
		return true, err
	}
	fs.record.Duration = p.now().Sub(fs.started)
	return true, nil
}

// filterModelListBody keeps the {"data":[...]} entries whose id is in the
// shortlist, preserving the upstream order and every other top-level field. It
// reports false for a body it does not recognize.
func filterModelListBody(body []byte, shortlist []string, virtuals []virtualModel) ([]byte, bool) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false
	}
	raw, ok := payload["data"]
	if !ok {
		return nil, false
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, false
	}
	var allowed map[string]bool
	if len(shortlist) > 0 {
		allowed = make(map[string]bool, len(shortlist))
		for _, model := range shortlist {
			allowed[model] = true
		}
	}
	bases := make(map[string]bool, len(virtuals))
	for _, entry := range virtuals {
		bases[entry.Base] = true
	}
	templates := make(map[string]map[string]any, len(bases))
	present := make(map[string]bool, len(entries))
	kept := make([]json.RawMessage, 0, len(entries)+len(virtuals))
	for _, entry := range entries {
		var header struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(entry, &header) != nil {
			continue
		}
		present[header.ID] = true
		if allowed == nil || allowed[header.ID] {
			kept = append(kept, entry)
		}
		if bases[header.ID] {
			var object map[string]any
			if json.Unmarshal(entry, &object) == nil {
				templates[header.ID] = object
			}
		}
	}
	for _, entry := range virtuals {
		if present[entry.Model] {
			continue
		}
		object := map[string]any{"object": "model"}
		for key, value := range templates[entry.Base] {
			object[key] = value
		}
		object["id"] = entry.Model
		object["name"] = entry.Model
		encoded, err := json.Marshal(object)
		if err != nil {
			continue
		}
		kept = append(kept, encoded)
		present[entry.Model] = true
	}
	data, err := json.Marshal(kept)
	if err != nil {
		return nil, false
	}
	payload["data"] = data
	filtered, err := json.Marshal(payload)
	if err != nil {
		return nil, false
	}
	return filtered, true
}

// newUpstreamRequest builds the request orr sends upstream from a client's
// headers and body. The client's Accept-Encoding is dropped so the transport
// adds its own gzip header and transparently decompresses the response, which is
// what keeps the bounded tail inspection able to read usage and provider
// metadata; Content-Length is dropped so the transport recomputes it, and Host
// is set to the upstream so the client's proxy-facing host does not leak. The
// request-routing callers (forward and loopContinuation) share it so that
// massage lives in one place.
func (p *proxy) newUpstreamRequest(ctx context.Context, method, target string, header http.Header, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	copyHeaders(req.Header, header)
	req.Header.Del("Accept-Encoding")
	req.Header.Del("Content-Length")
	req.Host = p.upstream.Host
	return req, nil
}

// attributable reports whether a routing refusal or failure can be blamed on a
// single provider: orr named exactly one endpoint in the request, the provider
// is known, and — when a refusal is available — OpenRouter attributed it to one
// endpoint too. Callers without a refusal count (a rate limit or an
// unavailability body) pass requested=1, which leaves only the named-endpoint
// and provider checks in force. A request covering a whole fallback list says
// none of them worked, not which one to blame.
func attributable(model, provider string, namedEndpoints, requested int) bool {
	return namedEndpoints == 1 && requested == 1 && model != "" && provider != ""
}

// prepareForwardRequest is forward's upstream-prepare/select phase. It injects
// orr's provider block into a mutable request, resolves the model's automatic
// pin, and starts the daily discovery the model asks for. It returns
// stopped=true when the request is answered before any upstream attempt.
func (p *proxy) prepareForwardRequest(fs *forwardState) (bool, error) {
	incoming := fs.incoming
	fs.body = incoming.Body
	// modified is the request with orr's provider block injected, retained so
	// the request can be prepared again if the chosen provider turns out to be
	// one this account cannot route to. It stays nil on pass-through paths,
	// where no provider was chosen and there is nothing to re-route.
	var modified []byte
	// namedEndpoints is how many endpoints the injected provider block names.
	// A refusal can be attributed to one provider only when there is exactly
	// one candidate.
	namedEndpoints := 0
	if loop.MutablePaths[incoming.URL.Path] && incoming.Method == http.MethodPost {
		pr, err := p.prepareRequestFor(fs.scoped, incoming.Body, incoming.URL.Path, nil)
		modified = pr.body
		namedEndpoints = pr.namedEndpoints
		fs.applyPrepared(pr)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errRequestBodyTooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			writeError(fs.w, status, err.Error())
			fs.record.fail(fs.started, status)
			return true, nil
		}
		model, provider := pr.model, pr.provider
		p.routing.setCurrentModel(pr.routeModel)
		// With no manual or measured pin, the first routable provider is the
		// automatic choice. prepareRequest reports the raw configured head, which
		// may be a provider already blocked for this account, so choose through
		// routing.active before making the pin real. Keep an empty candidate
		// empty: that is an unknown model's first request, whose client-supplied
		// routing must remain untouched until discovery completes.
		candidate := provider
		if candidate != "" {
			candidate = p.routing.activeFor(fs.scoped, model, nil)
		}
		if p.routing.ensureAutoPinFor(fs.scoped, model, candidate) {
			fs.st.setAutoPin(model, candidate)
			pr, err := p.prepareRequestFor(fs.scoped, bytes.NewReader(modified), incoming.URL.Path, &carriedRoute{model: pr.model, virtual: pr.virtual})
			modified = pr.body
			namedEndpoints = pr.namedEndpoints
			fs.applyPrepared(pr)
			if err != nil {
				writeError(fs.w, http.StatusBadRequest, err.Error())
				fs.record.fail(fs.started, http.StatusBadRequest)
				return true, nil
			}
			model = pr.model
		}
		// Daily discovery and benchmarks improve later requests. They must never
		// hold this user request behind catalog or benchmark latency. A virtual
		// alias discovers its base model's endpoints and measurements.
		p.prepareDailyModel(pr.routeModel)
		fs.body = bytes.NewReader(modified)
	}
	fs.modified = modified
	fs.namedEndpoints = namedEndpoints
	return false, nil
}

// guardForwardInput is forward's input-guardrail phase. It screens the prepared
// request through the input and tool-result rails and returns stopped=true when
// the request is refused or the rails are unavailable.
func (p *proxy) guardForwardInput(fs *forwardState) (bool, error) {
	if fs.modified != nil {
		p.checkGuardrailsInput(fs.incoming.Context(), fs.modified, &fs.record)
		if !fs.record.GuardBlocked {
			p.checkGuardrailsToolResults(fs.incoming.Context(), fs.modified, &fs.record)
		}
		if fs.record.GuardUnavailable {
			writeGuardrailUnavailable(fs.w)
			fs.record.fail(fs.started, http.StatusServiceUnavailable)
			return true, nil
		}
		if fs.record.GuardBlocked {
			writeGuardrailError(fs.w, "guardrails blocked the request: "+fs.record.GuardRail)
			fs.record.fail(fs.started, http.StatusForbidden)
			return true, nil
		}
	}
	return false, nil
}

// runForwardAttempts is forward's attempt/failover loop. It holds the retry
// state — the one bounded 429 replay, the condemned-provider bookkeeping and
// the active failover flag — and returns stopped=true when the request is
// answered inside the loop rather than falling through to finalizeForward.
func (p *proxy) runForwardAttempts(fs *forwardState) (bool, error) {
	incoming := fs.incoming
	record := &fs.record
	var resp *http.Response
	providerFailoverActive := false
	// retriedRateLimit records that the one bounded 429 replay is spent. The
	// budget is one retry per client request, not one per attempt: however many
	// 429s arrive, the second one is the answer the client receives.
	retriedRateLimit := false
	// condemnedProvider names the provider the failover accounting marked
	// unavailable, and whose automatic pin it dropped, before the bounded replay
	// ran. That condemnation was a prediction about the replay, so the replay's
	// own answer decides whether it stands; the name keeps the decision tied to
	// the provider it was about, even if a later attempt lands elsewhere.
	condemnedProvider := ""
	// condemnedAt is the moment the replay began. The clear passes this rather
	// than the current clock so it undoes only the mark this request's own 429
	// caused: a concurrent request that recorded a newer mark for the same
	// provider while the replay was in flight is describing evidence this replay
	// does not contradict, and clearing it would return a failing provider to
	// selection on somebody else's success.
	condemnedAt := time.Time{}
	// errorBody holds the drained prefix of an unsuccessful response, read to
	// classify it. It is forwarded to the client first, and whatever the
	// prefix cap cut off is streamed after it, so no error body is truncated.
	var errorBody []byte
	for attempt := 1; ; attempt++ {
		req, err := p.newUpstreamRequest(incoming.Context(), incoming.Method, fs.target.String(), incoming.Header, fs.body)
		if err != nil {
			writeError(fs.w, http.StatusBadGateway, "could not create upstream request")
			record.fail(fs.started, http.StatusBadGateway)
			return true, err
		}

		resp, err = p.client.Do(req)
		if err != nil {
			// Log the upstream failure ourselves with the path only: the error
			// value embeds the full upstream URL including any query string.
			cause := err
			if unwrapped := errors.Unwrap(err); unwrapped != nil {
				cause = unwrapped
			}
			log.Printf("upstream %s %s: %v", req.Method, req.URL.Path, cause)
			writeError(fs.w, http.StatusBadGateway, "OpenRouter request failed")
			record.fail(fs.started, http.StatusBadGateway)
			return true, nil
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if condemnedProvider != "" && condemnedProvider == record.Provider {
				// The replay answered on the provider the failover accounting had
				// already condemned, so the 429 it was blamed for is not the answer
				// the client got. That mark must not outlive the request which
				// disproves it: it excludes the provider from automatic benchmarks and
				// demotes it for its entire cooldown, long after the provider proved it
				// could serve the model. The request's own success cannot do this later
				// — the success-clear compares the request start against the moment of
				// the mark and skips a request that began first — so it is done here,
				// dated to when the replay began so a mark recorded after that survives.
				p.routing.clearProviderUnavailableFor(fs.scoped, record.Model, record.Provider, condemnedAt)
				// The same accounting deleted the model's automatic pin. Restoring
				// it keeps the next request on the route that just worked — unless a
				// concurrent request recorded a newer mark for this provider, in which
				// case that verdict, not this success, decides its standing.
				if !p.routing.isTemporarilyUnavailableFor(fs.scoped, record.Model, record.Provider) &&
					p.routing.ensureAutoPinFor(fs.scoped, record.Model, record.Provider) {
					fs.st.setAutoPin(record.Model, record.Provider)
				}
				syncPersistedAutomaticPinForKey(p.routing, fs.st, fs.scoped, record.Model)
			}
			break
		}
		// An unsuccessful response is a small JSON document, so reading it
		// before answering the client costs nothing — and it is the only way
		// to tell a provider this account cannot route to from one that is
		// merely failing, while there is still a chance to route elsewhere.
		// The body is left open: unless the request is re-routed below, its
		// remainder is streamed to the client after the drained prefix.
		errorBody, _ = io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if creator, ok := parseEncryptedContentProvider(errorBody); resp.StatusCode == http.StatusBadRequest && ok {
			retry := p.encryptedContentRetryFor(fs.scoped, fs.modified, record.Model, record.Provider, creator)
			if retry == nil {
				// The conversation's history, not the selected provider, caused
				// this, so it must not count against that provider's health.
				record.Provider = ""
				break
			}
			resp.Body.Close()
			fs.modified = retry
			fs.namedEndpoints = 1
			fs.body = bytes.NewReader(fs.modified)
			record.Provider = creator
			errorBody = nil
			continue
		}
		refusal, blocked := parseBlockedReason(errorBody)
		if !blocked {
			attributed := attributable(record.Model, record.Provider, fs.namedEndpoints, 1)
			providerRateLimited := attributed && resp.StatusCode == http.StatusTooManyRequests && parseProviderRateLimit(errorBody)
			providerUnavailable := attributed && resp.StatusCode == http.StatusNotFound && parseProviderUnavailable(errorBody)
			if !providerRateLimited && !providerUnavailable {
				// An unattributed 429 is an account-wide limit: it names no
				// provider, so neither the pin nor the provider order has
				// anything to move, and it is not counted against a provider.
				// Letting the burst pass and asking the same route once more is
				// the only way such a limit can be absorbed at all.
				if resp.StatusCode == http.StatusTooManyRequests && !retriedRateLimit && fs.modified != nil {
					if p.absorbRateLimit(incoming.Context(), resp.Header) {
						retriedRateLimit = true
						resp.Body.Close()
						fs.body = bytes.NewReader(fs.modified)
						errorBody = nil
						continue
					}
				}
				break
			}
			record.RateLimited = providerRateLimited
			record.ProviderUnavailable = providerUnavailable
			record.ProviderFailureHandled = true
			var replacement string
			var failover bool
			if providerRateLimited {
				replacement, failover = p.rateLimitReplacementFor(fs.scoped, record.Model, record.Provider, providerFailoverActive)
			} else {
				replacement, failover = p.providerUnavailableReplacementFor(fs.scoped, record.Model, record.Provider)
			}
			// A 429 that moving provider cannot answer earns one bounded replay on
			// the provider already selected. That is every 429 on a manual pin —
			// the pin never moves, so ORR_429_FAILOVER_THRESHOLD does not apply to
			// it: rateLimitReplacement returns before counting, and the first 429
			// is absorbed whatever the threshold says — and an automatic pin whose
			// threshold was reached with nothing eligible left to move to. An
			// automatic pin below a raised threshold still forwards the first 429,
			// because that tolerance is what the client asked for.
			if providerRateLimited && !retriedRateLimit && replacement == "" && fs.modified != nil && (failover || p.routing.manualPinFor(fs.scoped, record.Model)) {
				if p.absorbRateLimit(incoming.Context(), resp.Header) {
					retriedRateLimit = true
					// Only an accepted failover has condemned anything: a manual
					// pin never reached the accounting at all.
					if failover {
						condemnedProvider = record.Provider
						condemnedAt = p.now()
					}
					// The record describes the answer the client receives, and a
					// replay that succeeds is a normal success: the failure
					// marks belong to a 429 that is actually delivered.
					record.RateLimited, record.ProviderUnavailable, record.ProviderFailureHandled = false, false, false
					resp.Body.Close()
					fs.body = bytes.NewReader(fs.modified)
					errorBody = nil
					continue
				}
			}
			if !failover {
				break
			}
			providerFailoverActive = true
			routeModel := record.routingModel()
			if attempt >= fs.maxAttempts || fs.modified == nil || replacement == "" {
				p.startProviderRecovery(routeModel)
				break
			}
			pr, prepareErr := p.prepareRequestFor(fs.scoped, bytes.NewReader(fs.modified), incoming.URL.Path, &carriedRoute{model: record.Model, virtual: fs.virtual})
			if prepareErr != nil || pr.provider == record.Provider {
				p.startProviderRecovery(routeModel)
				break
			}
			resp.Body.Close()
			fs.modified = pr.body
			fs.namedEndpoints = pr.namedEndpoints
			fs.body = bytes.NewReader(fs.modified)
			fs.applyPrepared(pr)
			record.RateLimited, record.ProviderUnavailable, record.ProviderFailureHandled = false, false, false
			errorBody = nil
			p.startProviderRecovery(routeModel)
			continue
		}
		record.Blocked, record.BlockedReason = true, refusal.Reason
		// Attribute the refusal only when the request named a single endpoint:
		// one covering a whole fallback list says none of them worked, not
		// which one to blame. The count prepared into the request decides;
		// OpenRouter's own count can narrow a multi-provider order down to one
		// after its filtering, so it is only a cross-check.
		if !attributable(record.Model, record.Provider, fs.namedEndpoints, refusal.RequestedEndpoints) {
			break
		}
		p.noteBlockedFor(fs.scoped, record.Model, record.Provider, refusal.Reason)
		if attempt >= fs.maxAttempts || fs.modified == nil {
			break
		}
		// A manually pinned provider is never routed around. The user asked
		// for that provider specifically, so the refusal is the answer to the
		// question they asked; substituting a different provider would hide
		// it. Only orr's own automatic choice may be reconsidered.
		if p.routing.manualPinFor(fs.scoped, record.Model) {
			break
		}
		// The refusal is final for this provider but says nothing about the
		// others, and the block just recorded has taken it out of the order.
		// Preparing the request again re-routes it, so discovering a blocked
		// provider does not cost the client a failed request. The refused
		// attempt is not recorded: the client sent one request and gets one
		// answer, so the stats record describes the answer they received.
		pr, prepareErr := p.prepareRequestFor(fs.scoped, bytes.NewReader(fs.modified), incoming.URL.Path, &carriedRoute{model: record.Model, virtual: fs.virtual})
		if prepareErr != nil || pr.provider == record.Provider {
			// Nothing else to route to; the refusal is the honest answer.
			break
		}
		resp.Body.Close()
		fs.modified = pr.body
		fs.namedEndpoints = pr.namedEndpoints
		fs.body = bytes.NewReader(fs.modified)
		fs.applyPrepared(pr)
		record.Blocked, record.BlockedReason = false, ""
		errorBody = nil
	}
	fs.resp = resp
	fs.errorBody = errorBody
	return false, nil
}

// finalizeForward is forward's finalize step: it records the upstream status,
// wraps the body for first-token measurement, runs the output guardrail, then
// streams the answer while classifying its tail.
func (p *proxy) finalizeForward(fs *forwardState) (requestRecord, error) {
	incoming := fs.incoming
	record := fs.record
	resp := fs.resp
	errorBody := fs.errorBody
	modified := fs.modified
	namedEndpoints := fs.namedEndpoints
	record.Status = resp.StatusCode
	record.Err = resp.StatusCode < 200 || resp.StatusCode >= 300
	fs.record.Status, fs.record.Err = record.Status, record.Err
	if record.Err {
		logUpstreamError(incoming.Method, incoming.URL.Path, record, resp.StatusCode, errorBody, len(modified))
	}
	if handled, err := p.filterClientModels(fs); handled {
		return fs.record, err
	}
	var firstToken *firstTokenClock
	if !record.Err {
		firstToken = newFirstTokenClock(sse.IsEventStream(resp.Header.Get("Content-Type")),
			func() time.Duration { return p.now().Sub(fs.started) })
		resp.Body = &firstTokenBody{ReadCloser: resp.Body, clock: firstToken}
	}
	stampFirstToken := func() {
		if firstToken == nil || record.TTFT != 0 {
			return
		}
		if elapsed, ok := firstToken.first(); ok {
			record.TTFT = elapsed
		}
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && loop.MutablePaths[incoming.URL.Path] {
		blocked, rail, guardErr := p.guardUpstreamResponse(incoming.Context(), resp, &record)
		stampFirstToken()
		if guardErr != nil {
			writeGuardrailUnavailable(fs.w)
			record.fail(fs.started, http.StatusServiceUnavailable)
			resp.Body.Close()
			return record, nil
		}
		if blocked {
			writeGuardrailResponseError(fs.w, rail)
			record.fail(fs.started, http.StatusBadGateway)
			resp.Body.Close()
			return record, nil
		}
	}

	copyHeaders(fs.w.Header(), resp.Header)
	fs.w.Header().Del("Content-Length")
	fs.w.WriteHeader(resp.StatusCode)

	tail := make([]byte, 0, streamTailBytes)
	defer resp.Body.Close()
	sink := newStreamSink(fs.w)
	if len(errorBody) > 0 {
		// An unsuccessful response was drained to classify it: forward what
		// was read, then fall through to stream whatever the cap cut off.
		if record.TTFT == 0 {
			record.TTFT = p.now().Sub(fs.started)
		}
		tail = appendTail(tail, errorBody, streamTailBytes)
		if _, err := sink.Write(errorBody); err != nil {
			record.Duration, record.Err = p.now().Sub(fs.started), true
			return record, err
		}
		sink.Flush()
	}
	stage := newStreamStage(incoming.URL.Path, p.cfg.Loop, resp, sink)
	// The stage keeps accumulating every byte it reads into this same tail, so
	// usage, cost, and the refusal and rate-limit parsers still read the
	// response's end exactly as they did when this loop lived here.
	stage.tail = tail
	if p.cfg.Loop.Mode == loopModeRecover && modified != nil {
		// Recover mode continues a cut answer with a request of orr's own. It goes to
		// the provider that answered this leg and is pinned to it, and it is never
		// recorded, counted, or held against a provider's health: the client asked
		// for one request and receives one answer.
		stage.continuation = p.loopContinuation(incoming.Context(), incoming.URL.Path, fs.target, incoming.Header, modified, record.Provider)
	}
	verdict, streamErr := stage.Run()
	stampFirstToken()
	tail = stage.tail
	if verdict != nil {
		record.Loop = true
		record.LoopPeriod, record.LoopRepeat = verdict.Period, verdict.Repeat
		action := "stream cut"
		switch {
		case p.cfg.Loop.Mode == loopModeObserve:
			action = "stream unchanged"
		case stage.recovery != nil && stage.recovery.Splices > 0:
			// The cut is what the client never saw the end of, and the splice is what
			// it received instead: both marks are true of this request.
			record.LoopAborted, record.LoopRecovered = true, true
			action = "stream recovered"
			if stage.recovery.Reason != "" {
				// The splice itself ended early — the continuation repeated itself, or
				// its stream broke off — and that is the one thing an operator cannot
				// infer from the marks: the row says recovered either way.
				action += ", then ended: " + stage.recovery.Reason
			}
		default:
			record.LoopAborted = true
			if stage.recovery != nil && stage.recovery.Reason != "" {
				action = "stream cut, no continuation: " + stage.recovery.Reason
			}
		}
		// The shape of the repetition, never the text: what a model generated
		// does not belong in a log.
		log.Printf("loop detected in %s for %s: %d bytes repeated %d times; %s",
			incoming.URL.Path, record.Model, verdict.Period, verdict.Repeat, action)
	}
	if streamErr != nil {
		record.Duration, record.Err = p.now().Sub(fs.started), true
		return record, streamErr
	}
	record.Duration = p.now().Sub(fs.started)
	routedModel, routedProvider := record.Model, record.Provider
	summary := summarizeInto(&record, tail)
	if summary.model != "" {
		if record.RouteModel != "" {
			record.RouteModel = summary.model
		} else {
			record.Model = summary.model
		}
	}
	if summary.provider != "" {
		record.Provider = summary.provider
	}
	if recovery := stage.recovery; recovery != nil && recovery.Splices > 0 {
		// The continuation is part of this client request's answer and part of its
		// bill, so its own usage is added to the record rather than replacing the
		// first leg's. Its prompt was sent again and charged again, which is why the
		// totals cover both legs. A leg that reported no usage is accounted with the
		// estimate of what it generated: the client was given that text either way.
		continuation := extractResponseSummary(stage.recoveryTail)
		tokens := continuation.completionTokens
		if tokens == 0 {
			tokens = recovery.EstimatedTokens
		}
		record.PromptTokens += continuation.promptTokens
		record.CompletionTokens += tokens
		record.ReasoningTokens += continuation.reasoningTokens
		record.CachedTokens += continuation.cachedTokens
		record.CacheWriteTokens += continuation.cacheWriteTokens
		if continuation.hasCost {
			record.Cost += continuation.cost
		}
	}
	// OpenRouter can accept a streaming request and then report a routing
	// refusal in an SSE frame. The status is already on the wire, so this
	// request cannot be retried, but remembering an attributable refusal keeps
	// subsequent requests off the provider. It must also remain an error so the
	// success path below does not erase an existing block.
	if refusal, blocked := parseBlockedReason(tail); blocked {
		record.Blocked, record.BlockedReason, record.Err = true, refusal.Reason, true
		if attributable(record.Model, record.Provider, namedEndpoints, refusal.RequestedEndpoints) {
			p.noteBlockedFor(fs.scoped, record.Model, record.Provider, refusal.Reason)
		}
	}
	if parseProviderRateLimit(tail) && attributable(routedModel, routedProvider, namedEndpoints, 1) {
		// A preceding stream frame can report a provider display name. Attribute
		// the 429 to the endpoint tag that this request actually selected so the
		// next request can route around it.
		record.Model, record.Provider = routedModel, routedProvider
		record.RateLimited = true
		record.Err = true
	}
	if parseProviderUnavailable(tail) && attributable(routedModel, routedProvider, namedEndpoints, 1) {
		record.Model, record.Provider = routedModel, routedProvider
		record.ProviderUnavailable = true
		record.Err = true
	}
	if summary.providerReported && record.Model != "" && record.Provider != "" && !record.Err {
		// Resolve the reported display name against the request key's routing,
		// not the instance's: a pin on "together/fast" must label the row fast
		// even when the default order would rank "together/spot" first.
		provider, _ := p.routing.resolveProviderFor(fs.scoped, record.Model, record.Provider)
		record.Provider = provider
	}
	if !record.Err && record.Model != "" && record.Provider != "" {
		// A provider that just answered cannot still be refused: if a
		// guardrail was loosened since the block was recorded, it takes effect
		// here, without waiting for the block to expire or for a benchmark to
		// re-probe the provider.
		p.noteRoutableFor(fs.scoped, record.Model, record.Provider)
	}
	if routeModel := record.routingModel(); routeModel != "" && p.trackEndpoints {
		go p.routing.refreshEndpoints(routeModel, p.client, p.cfg.Upstream, p.cfg.openRouterKey())
	}
	return record, nil
}

const (
	dailyBenchmarkGate       = 3 * time.Second
	manualBenchmarkGate      = 10 * time.Second
	providerRecoveryCooldown = 30 * time.Second
)

// benchmarkFreshness is how old a model's last measurement may be before a
// request asks for another one. Measurement follows the models clients actually
// use: a model nobody asked for is never measured, and the one that is asked for
// gets a fresh field once the data behind its pin is stale. Five minutes is
// short enough that a restart is a measurement and long enough that a crash loop
// cannot hammer providers.
const benchmarkFreshness = 5 * time.Minute

// benchmarkRetryAfterAbort is how long a model waits after a run that could not
// get a usable catalog, and so never reached the pings. It is deliberately short:
// the cause is usually a catalog or configuration failure that clears quickly, and
// the freshness window would hide the model from measurement for five minutes over
// a one-minute outage. It also bounds the retries, so a failure cannot be relaunched
// by every request.
const benchmarkRetryAfterAbort = time.Minute

// encryptedContentRetry re-pins body to creator only when orr's automatic pin, not the user, chose the refused provider.
func (p *proxy) encryptedContentRetry(body []byte, model, selected, creator string) []byte {
	return p.encryptedContentRetryFor("", body, model, selected, creator)
}

func (p *proxy) encryptedContentRetryFor(keyID string, body []byte, model, selected, creator string) []byte {
	if body == nil || creator == selected {
		return nil
	}
	if pinned, manual := p.routing.pinInfoFor(keyID, model); manual || pinned == "" || pinned != selected {
		return nil
	}
	pinned, err := pinProviderBody(body, creator)
	if err != nil {
		return nil
	}
	return pinned
}

// pinProviderBody rewrites body's provider block to provider alone with
// fallbacks disabled, so the request cannot be answered by any other endpoint.
// The block orr injected names the model's whole order or carries client-sent
// routing, and an empty provider means no endpoint was chosen: the body is
// returned untouched, since there is nothing to pin to.
func pinProviderBody(body []byte, provider string) ([]byte, error) {
	if provider == "" {
		return body, nil
	}
	var payload map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return nil, err
	}
	block, _ := payload["provider"].(map[string]any)
	if block == nil {
		block = map[string]any{}
	}
	// An explicit order is the fallback list this pin exists to replace.
	delete(block, "order")
	block["only"] = []string{provider}
	block["allow_fallbacks"] = false
	payload["provider"] = block
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// loopContinuation returns the request sender a recover-mode stage splices with.
// The continuation is a request of orr's own: it is sent on the route the client's
// request took, carrying that request's headers and a provider block pinned to the
// endpoint that answered the first leg, so the same provider answers the second one.
// The pin matters even when the client's own request carried no provider block: the
// block orr injected names the model's whole order, and a continuation that OpenRouter
// re-routed would show the entire conversation to a second endpoint to continue an
// answer the first one produced. A manual pin already behaves this way.
//
// It is deliberately not a client request. Nothing here records it, counts it, or
// holds it against a provider's health — the client asked for one request and
// receives one answer, and a continuation that a policy refused or a rate limit
// stopped is a reason to end that answer at the cut, not a fault of the provider
// the client chose.
func (p *proxy) loopContinuation(ctx context.Context, path string, target url.URL, header http.Header, body []byte, provider string) func(*loop.Verdict) (io.ReadCloser, error) {
	return func(verdict *loop.Verdict) (io.ReadCloser, error) {
		pinned, err := pinProviderBody(body, provider)
		if err != nil {
			return nil, errors.New("could not prepare the continuation request")
		}
		continuation, err := loop.ContinuationBody(path, pinned, *verdict, p.cfg.Loop.Penalty)
		if err != nil {
			return nil, err
		}
		req, err := p.newUpstreamRequest(ctx, http.MethodPost, target.String(), header, bytes.NewReader(continuation))
		if err != nil {
			return nil, errors.New("could not create the continuation request")
		}
		resp, err := p.client.Do(req)
		if err != nil {
			// Logged with the path only, like every other upstream failure: the error
			// value embeds the full URL, and what a model generated never reaches a log.
			cause := err
			if unwrapped := errors.Unwrap(err); unwrapped != nil {
				cause = unwrapped
			}
			log.Printf("loop continuation %s %s: %v", req.Method, req.URL.Path, cause)
			return nil, errors.New("continuation request failed")
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			// A refusal, a rate limit and a timeout all arrive here, and the status is
			// all the record needs to say: the body is drained only far enough to let
			// the connection be reused.
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
			resp.Body.Close()
			return nil, fmt.Errorf("continuation answered %d", resp.StatusCode)
		}
		if !sse.IsEventStream(resp.Header.Get("Content-Type")) {
			// A JSON answer cannot be spliced into a stream, and forwarding it as one
			// would put a document where the client expects frames.
			resp.Body.Close()
			return nil, errors.New("continuation is not an event stream")
		}
		return resp.Body, nil
	}
}

// observeProviderFailure maintains one bounded consecutive-429 counter per
// model and provider, and handles a selected endpoint disappearing from the
// model catalog. Only automatically routed provider responses trigger
// failover: a manual pin is an explicit instruction, and an un-attributed
// OpenRouter-wide failure must not condemn one provider. HTTP failures are
// handled inside the forwarding loop so the request can be replayed; this
// post-response path handles successful resets and errors found in a stream.
func (p *proxy) observeProviderFailure(record requestRecord) {
	routeModel := record.routingModel()
	if record.Benchmark || record.ProviderFailureHandled || record.Model == "" || record.Provider == "" || record.guardrailRefusal() {
		return
	}
	keyID := p.scopedKey(record.KeyID)
	if record.ProviderUnavailable {
		if _, failedOver := p.providerUnavailableReplacementFor(keyID, record.Model, record.Provider); failedOver {
			p.startProviderRecovery(routeModel)
		}
		return
	}
	if record.RateLimited {
		if _, thresholdReached := p.rateLimitReplacementFor(keyID, record.Model, record.Provider, false); thresholdReached {
			p.startProviderRecovery(routeModel)
		}
		return
	}
	key := rateLimitKey{model: record.Model, provider: record.Provider}
	p.rateLimitMu.Lock()
	delete(p.rateLimitRuns, key)
	p.rateLimitMu.Unlock()
	if !record.Err {
		p.routing.clearProviderUnavailableFor(keyID, record.Model, record.Provider, record.Time)
	}
}

// rateLimitReplacement counts one provider-attributed 429 and moves the
// automatic pin once the configured threshold is reached. During an internal
// failover chain, force is true so another 429 immediately advances to the next
// candidate instead of spending the client's remaining retries on it.
func (p *proxy) rateLimitReplacement(model, provider string, force bool) (string, bool) {
	return p.rateLimitReplacementFor("", model, provider, force)
}

func (p *proxy) rateLimitReplacementFor(keyID, model, provider string, force bool) (string, bool) {
	key := rateLimitKey{model: model, provider: provider}
	if p.routing.manualPinFor(keyID, model) {
		p.rateLimitMu.Lock()
		delete(p.rateLimitRuns, key)
		p.rateLimitMu.Unlock()
		return "", false
	}

	p.rateLimitMu.Lock()
	attempts := p.rateLimitRuns[key]
	if !force {
		attempts++
	}
	if !force && attempts < p.cfg.RateLimitFailoverThreshold {
		p.rateLimitRuns[key] = attempts
		p.rateLimitMu.Unlock()
		return "", false
	}
	delete(p.rateLimitRuns, key)
	p.rateLimitMu.Unlock()

	replacement, accepted := p.automaticProviderFailoverFor(keyID, model, provider, true)
	if !accepted {
		return "", false
	}
	if replacement != "" {
		if force {
			log.Printf("provider %s also returned 429 during failover for %s; trying %s", provider, model, replacement)
		} else {
			log.Printf("provider %s returned %d consecutive 429s for %s; failing over to %s", provider, p.cfg.RateLimitFailoverThreshold, model, replacement)
		}
	} else {
		log.Printf("provider %s returned 429 for %s with no eligible failover; starting provider recovery", provider, model)
	}
	return replacement, true
}

const (
	// rateLimitRetryBackoff is how long a 429 that no provider change can
	// answer is waited out before the provider already selected is asked once
	// more. The point is to absorb a burst, not to sit out a hard quota window:
	// a client with sub-second expectations — an agent loop that does not retry
	// on its own — is better served by a fast 429 than by a multi-second stall.
	rateLimitRetryBackoff = 250 * time.Millisecond
	// rateLimitRetryAfterCeiling is the longest Retry-After hint orr honours.
	// A longer hint is not waited out: the 429 is forwarded instead of holding
	// the request for the rest of a quota window.
	rateLimitRetryAfterCeiling = 3 * time.Second
)

// rateLimitRetryDelay is how long to wait before replaying a rate-limited
// request, and whether the request is worth replaying at all. Retry-After is
// honoured exactly when it names a wait between zero and
// rateLimitRetryAfterCeiling. A longer hint is a closed quota window: the
// provider has already said when it will accept the request again, so a replay
// inside that window — with the fallback backoff or with the hinted wait —
// would spend the client's one allowed retry on a request the provider is
// certain to refuse. Such a 429 is forwarded instead, which the second return
// value reports. A missing, unparseable, or past hint says nothing about the
// window, so rateLimitRetryBackoff applies and the replay goes ahead.
func (p *proxy) rateLimitRetryDelay(header http.Header) (time.Duration, bool) {
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return rateLimitRetryBackoff, true
	}
	wait := time.Duration(-1)
	if seconds, err := strconv.Atoi(value); err == nil {
		wait = time.Duration(seconds) * time.Second
	} else if when, err := http.ParseTime(value); err == nil {
		wait = when.Sub(p.now())
	}
	if wait < 0 {
		return rateLimitRetryBackoff, true
	}
	if wait > rateLimitRetryAfterCeiling {
		return 0, false
	}
	return wait, true
}

// absorbRateLimit waits out one bounded backoff and reports whether the request
// should be replayed on the route it already selected. It is the answer for a
// 429 that no provider change can fix: an account-wide limit that names no
// endpoint, a manual pin, or an automatic pin with nothing else eligible to
// move to. Waiting is orr's convenience, not the client's, so the wait yields to
// the client's context: a request that has already been abandoned is never held
// for a retry nobody will read. A 429 whose Retry-After names a window longer
// than the ceiling is not absorbed at all; it reaches the client as it arrived.
func (p *proxy) absorbRateLimit(ctx context.Context, header http.Header) bool {
	wait, replay := p.rateLimitRetryDelay(header)
	if !replay {
		return false
	}
	if wait <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// providerUnavailableReplacement immediately moves away from an endpoint that
// OpenRouter says no longer serves the selected model. Retrying the same dead
// endpoint cannot help, so this failure does not consume the configurable 429
// allowance.
func (p *proxy) providerUnavailableReplacementFor(keyID, model, provider string) (string, bool) {
	key := rateLimitKey{model: model, provider: provider}
	p.rateLimitMu.Lock()
	delete(p.rateLimitRuns, key)
	p.rateLimitMu.Unlock()
	replacement, accepted := p.automaticProviderFailoverFor(keyID, model, provider, false)
	if !accepted {
		return "", false
	}
	if replacement != "" {
		log.Printf("provider %s is unavailable for %s; failing over to %s", provider, model, replacement)
	} else {
		log.Printf("provider %s is unavailable for %s with no eligible failover; starting provider recovery", provider, model)
	}
	return replacement, true
}

// automaticProviderFailover moves the automatic route away from a provider that
// just failed and mirrors the new pin into the stats. rateLimited records how the
// failure is remembered: a 429 blocks the provider for the rate limit's short
// cooldown, while an unreachable provider is remembered for the full TTL.
func (p *proxy) automaticProviderFailoverFor(keyID, model, provider string, rateLimited bool) (string, bool) {
	replacement, accepted := p.routing.markProviderUnavailableAndFailoverFor(keyID, model, provider, rateLimited)
	if !accepted {
		return "", false
	}
	st := p.keyStats(keyID)
	if replacement != "" {
		st.setAutoPin(model, replacement)
	} else {
		st.clearAutoPin(model)
	}
	syncPersistedAutomaticPinForKey(p.routing, st, keyID, model)
	return replacement, true
}

// eligibleProviders narrows a provider list to the ones a run may measure.
// Providers known to be blocked are dropped when at least one other provider
// remains — every round against a blocked provider would spend a request to be
// told again that the account cannot route there, and they come back into the
// rotation when the block expires. An automatic run additionally skips providers
// that just exhausted their request capacity, since every round would be an
// avoidable 429; a manual benchmark stays the explicit re-probe path.
func (p *proxy) eligibleProviders(model string, providers []string, automatic bool) []string {
	blocked := p.routing.blockedProviders(model)
	if routable, unroutable := partitionBlocked(providers, blocked); len(unroutable) > 0 && len(routable) > 0 {
		providers = routable
	}
	if automatic {
		unavailable := p.routing.temporarilyUnavailableProviders(model)
		eligible := make([]string, 0, len(providers))
		for _, provider := range providers {
			if !unavailable[provider] {
				eligible = append(eligible, provider)
			}
		}
		providers = eligible
	}
	return providers
}

// benchmarkProviders runs up to maxConcurrency provider tests at once and waits
// for all of them or the deadline, whichever comes first. The deadline is the
// only thing that ends a run early: a slow provider costs its own slot, not the
// coverage of the providers that already answered, and nothing is waiting on
// this automatic background work. Requests still in flight at the deadline are
// canceled. Optional quality metadata loads concurrently and may use the rest of
// the deadline (up to ten seconds) after provider tests finish.
func (p *proxy) benchmarkProviders(model string, providers []string, deadline time.Time, automatic bool, maxConcurrency int) ([]providerTestResult, bool) {
	if len(providers) == 0 || !p.now().Before(deadline) {
		return nil, false
	}
	providers = p.eligibleProviders(model, providers, automatic)
	if len(providers) == 0 {
		return nil, false
	}
	maxConcurrency = max(1, min(maxConcurrency, len(providers)))
	remaining := deadline.Sub(p.now())
	if remaining <= 0 {
		return nil, false
	}
	// Deadlines are expressed in the proxy's clock. Convert the remaining
	// duration to a real context timeout so tests and callers with an injected
	// clock do not accidentally compare two different time domains.
	ctx, cancel := context.WithTimeout(context.Background(), remaining)
	defer cancel()
	// Quality fetches run alongside the measurements, including without a TUI.
	// They share the run's deadline but not its early worker cancellation, so a
	// measure that ends at the deadline does not throw away almost-complete
	// quality metadata.
	if p.upstream != nil && p.upstream.Scheme == "https" && p.upstream.Host == "openrouter.ai" {
		qualityCtx, qualityCancel := context.WithTimeout(context.Background(), min(remaining, 10*time.Second))
		client := *p.client
		client.Timeout = 10 * time.Second
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		// Quality metadata is dashboard detail, so the ranking that applies these
		// measurements never waits for it: a slow quality fetch would otherwise
		// delay the pin this run exists to set.
		go func() {
			defer qualityCancel()
			_, _ = p.routing.refreshProviderQuality(qualityCtx, &client, "https://openrouter.ai", p.cfg.openRouterKey(), model)
		}()
	}
	// The per-provider test is bound to its model and to the proxy's clock and
	// routing here, so runProviderTests can stay a plain worker pool over
	// per-provider jobs.
	raw := p.testProviderContext
	if p.dailyTestProvider != nil {
		raw = p.dailyTestProvider
	}
	testProvider := func(ctx context.Context, provider string) (providerTestSample, error) {
		started := p.now()
		sample, err := raw(ctx, model, provider, providerTestRounds)
		if err == nil {
			p.routing.clearProviderUnavailable(model, provider, started)
		}
		return sample, err
	}
	return runProviderTests(ctx, cancel, providers, maxConcurrency, testProvider)
}

// runProviderTests runs up to maxConcurrency provider tests at once and waits
// for all of them or the deadline, whichever comes first. The deadline is the
// only thing that ends a run early: a slow provider costs its own slot, not the
// coverage of the providers that already answered. When the deadline fires it
// cancels the context and only then waits for the workers: testProvider records
// requests and may clear an obsolete benchmark pool before returning, so ranking
// must not begin until every canceled worker has finished those mutations. The
// same holds on the success path — every provider reported inside the deadline,
// and their stats mutations must land before the caller snapshots the pool and
// ranks it.
func runProviderTests(ctx context.Context, cancel context.CancelFunc, providers []string, maxConcurrency int, testProvider func(context.Context, string) (providerTestSample, error)) ([]providerTestResult, bool) {
	jobs := make(chan string, len(providers))
	results := make(chan providerTestResult, len(providers))
	for _, provider := range providers {
		jobs <- provider
	}
	close(jobs)

	var workers sync.WaitGroup
	workers.Add(maxConcurrency)
	for range maxConcurrency {
		go func() {
			defer workers.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case provider, ok := <-jobs:
					if !ok || ctx.Err() != nil {
						return
					}
					sample, err := testProvider(ctx, provider)
					select {
					case results <- newProviderTestResult(provider, sample, err):
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}

	// Wait for every provider or the deadline. Stopping at a share of providers
	// would rank a partial field while the budget for the rest was still there.
	completed := make([]providerTestResult, 0, len(providers))
	for len(completed) < len(providers) {
		select {
		case result := <-results:
			completed = append(completed, result)
		case <-ctx.Done():
			cancel()
			// testProvider records requests and may clear an obsolete benchmark
			// pool before returning. Do not rank until every canceled worker has
			// finished those mutations, or a provider can win on the stale pool
			// that its still-running test is about to invalidate.
			workers.Wait()
			return completed, false
		}
	}
	cancel()
	// Every provider reported inside the deadline. Their stats mutations must
	// land before the caller snapshots the pool and ranks it.
	workers.Wait()
	return completed, true
}

func (p *proxy) waitForDailyBenchmarks() {
	p.dailyWG.Wait()
}

// stopDailyBenchmarks closes benchmark admission. Once it returns, no handler
// can add new work to dailyWG, so waiting on that group during shutdown is safe.
func (p *proxy) stopDailyBenchmarks() {
	p.dailyMu.Lock()
	p.dailyClosed = true
	p.dailyMu.Unlock()
}

// syncPersistedAutomaticPin makes the stats copy follow the final serialized
// routing state. A benchmark and a provider failover both update routing before
// persisting the pin; without this final synchronized read, their stats writes
// could land in the opposite order and restore the wrong provider on restart.
// A manual pin deliberately leaves the hidden automatic winner untouched.
func syncPersistedAutomaticPin(routing *routingState, stats *stats, model string) {
	syncPersistedAutomaticPinForKey(routing, stats, "", model)
}

func syncPersistedAutomaticPinForKey(routing *routingState, stats *stats, keyID, model string) {
	routing.persistMu.Lock()
	defer routing.persistMu.Unlock()
	routing.mu.RLock()
	pins := routing.pinsForRead(keyID)
	pendingPins := routing.pendingForRead(keyID)
	pin, pinned := pins[model]
	if pinned && pin.manual {
		routing.mu.RUnlock()
		return
	}
	if !pinned {
		if pending, ok := pendingPins[model]; ok {
			pin = pinnedProvider{provider: pending.Provider, pinnedAt: pending.PinnedAt}
			pinned = true
		}
	}
	if pinned {
		stats.setAutoPinAt(model, pin.provider, pin.pinnedAt)
	} else {
		stats.clearAutoPin(model)
	}
	routing.mu.RUnlock()
}

// preparedRequest is the outcome of injecting orr's provider block into a
// request body: the rewritten body, what the body named, and how many endpoints
// the injected provider block names.
type preparedRequest struct {
	body            []byte
	model           string
	routeModel      string
	virtual         *virtualModel
	provider        string
	toolCalls       int
	reasoningEffort string
	namedEndpoints  int
}

// carriedRoute preserves a request's resolved identity when a modified body is
// prepared again for a retry. The modified body already names the base model,
// so without this the alias would be lost on failover.
type carriedRoute struct {
	model   string
	virtual *virtualModel
}

type prepareDeps struct {
	lookupVirtual func(model string) (virtualModel, bool)
}

func (p *proxy) prepareRequestFor(keyID string, body io.Reader, path string, carried *carriedRoute) (preparedRequest, error) {
	deps := prepareDeps{
		lookupVirtual: func(model string) (virtualModel, bool) { return p.keyStats(keyID).virtualModel(model) },
	}
	return prepareRequestForKeyWith(keyID, body, p.routing, path, deps, carried)
}

// applyPrepared copies the routing-relevant fields a prepare produced into the
// record. The body is not a record field; the caller keeps it for a re-route.
func (r *requestRecord) applyPrepared(pr preparedRequest) {
	r.Model, r.Provider, r.ToolCalls, r.ReasoningEffort = pr.model, pr.provider, pr.toolCalls, pr.reasoningEffort
	if pr.virtual != nil {
		r.RouteModel = pr.routeModel
	} else {
		r.RouteModel = ""
	}
}

func (fs *forwardState) applyPrepared(pr preparedRequest) {
	fs.record.applyPrepared(pr)
	fs.virtual = pr.virtual
}

// fail records a response orr wrote to the client itself. The 4xx/5xx is the
// answer, so it becomes the record's status and error flag rather than an error
// returned to the caller: the response has already been delivered, and a Go
// error would only be logged a second time.
func (r *requestRecord) fail(started time.Time, status int) {
	r.Status, r.Err, r.Duration = status, true, time.Since(started)
}

func prepareRequest(body io.Reader, routing *routingState, path string) (preparedRequest, error) {
	return prepareRequestForKey("", body, routing, path)
}

func prepareRequestForKey(keyID string, body io.Reader, routing *routingState, path string) (preparedRequest, error) {
	return prepareRequestForKeyWith(keyID, body, routing, path, prepareDeps{}, nil)
}

func prepareRequestForKeyWith(keyID string, body io.Reader, routing *routingState, path string, deps prepareDeps, carried *carriedRoute) (preparedRequest, error) {
	payload, err := readRequestBodyPayload(body)
	if err != nil {
		return preparedRequest{}, err
	}
	requested, _ := payload["model"].(string)
	displayModel, routeModel, virtual := resolveVirtualRoute(requested, deps, carried)
	if virtual != nil {
		payload["model"] = routeModel
	}
	reasoningEffort := captureReasoningEffort(payload)
	applyRequestUsage(payload, path)
	toolCalls := requestToolCalls(payload)
	selected, namedEndpoints, err := injectProviderRouting(payload, keyID, displayModel, routeModel, virtual, routing)
	pr := preparedRequest{
		model: displayModel, routeModel: routeModel, virtual: virtual, provider: selected,
		toolCalls: toolCalls, reasoningEffort: reasoningEffort, namedEndpoints: namedEndpoints,
	}
	if err != nil {
		return pr, err
	}
	encoded, err := encodeRequestPayload(payload)
	if err != nil {
		return pr, fmt.Errorf("encode request body: %w", err)
	}
	pr.body = encoded
	return pr, nil
}

func readRequestBodyPayload(body io.Reader) (map[string]any, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxRequestBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	if len(data) > maxRequestBodyBytes {
		return nil, errRequestBodyTooLarge
	}
	var payload map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("request body must be valid JSON: %w", err)
	}
	if payload == nil {
		return nil, fmt.Errorf("request body must be a JSON object")
	}
	return payload, nil
}

func resolveVirtualRoute(requested string, deps prepareDeps, carried *carriedRoute) (string, string, *virtualModel) {
	if carried != nil && carried.virtual != nil {
		entry := *carried.virtual
		return carried.model, entry.Base, &entry
	}
	if deps.lookupVirtual != nil {
		if entry, ok := deps.lookupVirtual(requested); ok {
			copied := entry
			return requested, copied.Base, &copied
		}
	}
	return requested, requested, nil
}

// captureReasoningEffort reads the per-call effort from either the top-level
// reasoning_effort field or the Responses API's nested reasoning.effort.
func captureReasoningEffort(payload map[string]any) string {
	if effort, ok := payload["reasoning_effort"].(string); ok && effort != "" {
		return effort
	}
	if reasoning, ok := payload["reasoning"].(map[string]any); ok {
		if effort, ok := reasoning["effort"].(string); ok {
			return effort
		}
	}
	return ""
}

func applyRequestUsage(payload map[string]any, path string) {
	switch path {
	case "/v1/chat/completions":
		payload["usage"] = map[string]any{"include": true}
	case "/v1/responses":
		include, _ := payload["include"].([]any)
		for _, item := range include {
			if s, ok := item.(string); ok && s == "usage" {
				return
			}
		}
		payload["include"] = append(include, "usage")
	}
}

func requestToolCalls(payload map[string]any) int {
	if tools, ok := payload["tools"].([]any); ok {
		return len(tools)
	}
	return 0
}

// injectProviderRouting chooses the request's provider and writes orr's
// provider block into payload. namedEndpoints is how many endpoints that block
// names, so a refusal can be attributed only when there is exactly one.
func injectProviderRouting(payload map[string]any, keyID, displayModel, routeModel string, virtual *virtualModel, routing *routingState) (string, int, error) {
	provider, configured := routing.configFor(keyID, displayModel)
	selected := routing.pinnedProviderFor(keyID, displayModel)
	if virtual != nil && selected == "" {
		// A virtual alias with no live pin follows the base model's order
		// after blocked/unavailable providers are demoted, including when a
		// refusal reroutes the request inside the attempt loop.
		selected = routing.activeFor(keyID, displayModel, nil)
	}
	if !configured {
		target := displayModel
		if virtual != nil {
			target = routeModel
		}
		if _, err := routing.ensureModel(target); err != nil {
			return selected, 0, err
		}
		provider, configured = routing.configFor(keyID, displayModel)
	}
	if !configured || (!hasRouting(provider) && selected == "") {
		return selected, 0, nil
	}
	namedEndpoints := 0
	switch {
	case selected != "":
		provider.Order = nil
		provider.Only = []string{selected}
		allowFallbacks := false
		provider.AllowFallbacks = &allowFallbacks
		namedEndpoints = 1
	case len(provider.Order) > 0:
		selected = provider.Order[0]
		namedEndpoints = len(provider.Order)
	case len(provider.Only) > 0:
		selected = provider.Only[0]
		namedEndpoints = len(provider.Only)
	}
	encoded, err := json.Marshal(provider)
	if err != nil {
		return selected, namedEndpoints, fmt.Errorf("encode provider config: %w", err)
	}
	var value map[string]any
	if err := json.Unmarshal(encoded, &value); err != nil {
		return selected, namedEndpoints, err
	}
	payload["provider"] = value
	return selected, namedEndpoints, nil
}

func encodeRequestPayload(payload map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type responseSummary struct {
	model, provider                string
	providerReported               bool
	promptTokens, completionTokens int
	reasoningTokens                int
	cachedTokens, cacheWriteTokens int
	cost                           float64
	hasCost                        bool
}

func formatRecord(record requestRecord) string {
	tokensText := ""
	if record.PromptTokens > 0 || record.CompletionTokens > 0 {
		tokensText = fmt.Sprintf("in %d out %d ", record.PromptTokens, record.CompletionTokens)
	}
	cacheText := "cache 0"
	if record.CacheWriteTokens > 0 {
		cacheText = fmt.Sprintf("cache write %d", record.CacheWriteTokens)
	}
	if record.CachedTokens > 0 {
		if record.CacheWriteTokens > 0 {
			cacheText += fmt.Sprintf(" read %d (%.0f%%)", record.CachedTokens, record.cachePercent())
		} else {
			cacheText = fmt.Sprintf("cache %d (%.0f%%)", record.CachedTokens, record.cachePercent())
		}
	}
	return fmt.Sprintf("%s %s -> %s %d %s %s%.1ft/s $%.6f %s",
		record.Time.Local().Format("15:04:05"), record.Model,
		record.Provider, record.Status, record.Duration.Round(time.Millisecond),
		tokensText, record.tokensPerSecond(), record.Cost, cacheText)
}

func copyHeaders(dst, src http.Header) {
	connectionNamed := src.Values("Connection")
	for key, values := range src {
		if isHopByHop(key) || isConnectionNamed(key, connectionNamed) {
			continue
		}
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func isHopByHop(key string) bool {
	switch http.CanonicalHeaderKey(key) {
	case "Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade":
		return true
	default:
		return false
	}
}

func isConnectionNamed(key string, connectionHeaders []string) bool {
	for _, name := range connectionHeaders {
		if strings.EqualFold(strings.TrimSpace(name), key) {
			return true
		}
	}
	return false
}

// guardrailBlockedCode is the machine-readable code orr returns when the
// guardrail engine rejects a request. It is carried in the body rather than
// in an invented HTTP status: OpenAI-compatible clients understand 403, and
// the code still tells a policy refusal apart from an authentication failure.
const guardrailBlockedCode = "guardrail_blocked"

func writeGuardrailError(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
		"message": message,
		"type":    "orr_error",
		"code":    guardrailBlockedCode,
	}})
}

// writeGuardrailUnavailable is what a block-mode request gets when a check
// cannot run. It no longer triggers in-process, but the response stays for a
// guard that cannot answer rather than silently disappearing.
// writeGuardrailResponseError is what the client gets when the upstream answer
// itself tripped an output rail. 502 says the gateway refused the upstream
// response, not the client's request.
func writeGuardrailResponseError(w http.ResponseWriter, rail string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadGateway)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
		"message": "guardrails blocked the response: " + rail,
		"type":    "orr_error",
		"code":    "guardrail_blocked",
	}})
}

func writeGuardrailUnavailable(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
		"message": "guardrails could not evaluate the request",
		"type":    "orr_error",
		"code":    "guardrail_unavailable",
	}})
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
		"message": message,
		"type":    "orr_error",
	}})
}

// providerTestRounds is how many ping-pong requests a provider test runs before
// averaging the results.
const providerTestRounds = 3

// providerTestMaxTokens is how many tokens each ping generates. Measured
// against a real model's providers, a 16-token reply was not a usable
// measurement: the generation window was so short that jitter dominated it,
// giving a coefficient of variation above 1 and spreads past 50x between
// identical pings. Worse, the error was not merely noisy but differed in
// direction per provider — one read 1.8x its true rate while another read a
// third of its own — which distorts the ranking rather than just scattering
// it. 64 tokens cuts the variation to roughly a quarter; longer replies buy
// almost nothing and cost proportionally more time per round.
const providerTestMaxTokens = 64

// providerTestTimeout bounds each ping-pong round, so a provider that stalls
// mid-response cannot leave the dashboard spinner running forever.
const providerTestTimeout = 30 * time.Second

// minMeasurableRound floors a round's duration before it is divided into a
// token count. A reply can arrive faster than the platform clock resolves —
// notably over loopback on Windows, where the round measures exactly zero — and
// a round too fast to measure is a fast round, not a failed one. Without the
// floor it divides by zero and the fastest provider is the one thrown away.
const minMeasurableRound = 100 * time.Microsecond

// testProvider sends providerTestRounds minimal ping-pong chat completions to
// provider for model and returns the average completion tokens/s and total
// latency. Each round is a real, billed request, so it is recorded into stats
// like any other proxied request. It degrades gracefully when no OpenRouter
// API key is configured.
func (p *proxy) testProvider(model, provider string, rounds int) (providerTestSample, error) {
	return p.testProviderContext(context.Background(), model, provider, rounds)
}

func (p *proxy) testProviderContext(ctx context.Context, model, provider string, rounds int) (providerTestSample, error) {
	if !validModelID(model) {
		return providerTestSample{}, fmt.Errorf("model %q is not a valid author/model", model)
	}
	if provider == "" {
		return providerTestSample{}, fmt.Errorf("no provider selected")
	}
	if p.cfg.openRouterKey() == "" {
		return providerTestSample{}, fmt.Errorf("no OpenRouter API key configured")
	}
	if rounds < 1 {
		rounds = providerTestRounds
	}
	target := *p.upstream
	target.Path = strings.TrimRight(p.upstream.Path, "/") + "/chat/completions"
	payload, err := benchmarkPayload(model, provider)
	if err != nil {
		return providerTestSample{}, err
	}
	throughputs := make([]float64, 0, rounds)
	latencies := make([]float64, 0, rounds)
	ttfts := make([]float64, 0, rounds)
	var lastErr error
	// answered records that the provider replied to at least one round, with
	// an error status. It separates "this provider is failing" from "orr ran
	// out of time", which are treated very differently downstream.
	var answered bool
	for i := 0; i < rounds; i++ {
		roundCtx, cancel := context.WithTimeout(ctx, providerTestTimeout)
		record, err := p.pingPong(roundCtx, target.String(), payload, model, provider)
		cancel()
		record.Benchmark = true
		p.stats.record(record)
		if record.Blocked {
			// A benchmark pins exactly one provider with fallbacks off, so a
			// refusal here names that provider unambiguously. Stop early:
			// further rounds would return the same refusal.
			p.noteBlocked(model, provider, record.BlockedReason)
			return providerTestSample{}, fmt.Errorf("%w: %w", errProviderAnswered, err)
		}
		if err != nil {
			if record.Status != 0 {
				answered = true
			}
			lastErr = err
			continue
		}
		p.noteRoutable(model, provider)
		tps := record.benchmarkThroughput()
		if tps <= 0 || math.IsNaN(tps) || math.IsInf(tps, 0) {
			// A round that produced no measurable throughput cannot be
			// summarized. Keeping it would poison the median of the rounds
			// that did.
			lastErr = fmt.Errorf("provider %s round produced no measurable throughput", provider)
			continue
		}
		throughputs = append(throughputs, tps)
		latencies = append(latencies, float64(record.Duration))
		if record.TTFT > 0 {
			ttfts = append(ttfts, float64(record.TTFT))
		}
	}
	if len(throughputs) < providerTestQuorum(rounds) {
		if lastErr == nil {
			lastErr = fmt.Errorf("provider %s returned no usable benchmark round", provider)
		}
		if answered {
			// The provider replied, with an error. That is a verdict about the
			// provider as it is right now, unlike a deadline orr imposed, and
			// it has to outweigh whatever the provider managed on an earlier
			// day. See mergeMeasuredProviderResults. The pooled successes are
			// forgotten too, or a later cancelled test would bring them back.
			p.stats.clearBenchmarkSamples(model, provider)
			return providerTestSample{}, fmt.Errorf("%w: %w", errProviderAnswered, lastErr)
		}
		return providerTestSample{}, lastErr
	}
	return providerTestSample{
		tps:     medianFloat(throughputs),
		latency: time.Duration(medianFloat(latencies)),
		ttft:    time.Duration(medianFloat(ttfts)),
		samples: len(throughputs),
	}, nil
}

// probeDefaultProvider sends one minimal ping-pong request with no provider
// preferences, so OpenRouter's default routing picks the endpoint, and returns
// the endpoint tag it chose. It answers the dashboard's `O` probe: which
// provider default routing would have used. The request is real and billed, so
// it is recorded like a benchmark round — kept out of provider health
// accounting but visible in stats.
func (p *proxy) probeDefaultProvider(model string) (string, error) {
	return p.probeDefaultProviderContext(context.Background(), model)
}

func (p *proxy) probeDefaultProviderContext(ctx context.Context, model string) (string, error) {
	if !validModelID(model) {
		return "", fmt.Errorf("model %q is not a valid author/model", model)
	}
	if p.cfg.openRouterKey() == "" {
		return "", fmt.Errorf("no OpenRouter API key configured")
	}
	target := *p.upstream
	target.Path = strings.TrimRight(p.upstream.Path, "/") + "/chat/completions"
	payload, err := benchmarkPayload(model, "")
	if err != nil {
		return "", err
	}
	roundCtx, cancel := context.WithTimeout(ctx, providerTestTimeout)
	defer cancel()
	record, err := p.pingPong(roundCtx, target.String(), payload, model, "")
	record.Benchmark = true
	p.stats.record(record)
	if err != nil {
		return "", err
	}
	if record.Provider == "" {
		return "", fmt.Errorf("OpenRouter did not report which provider served the default route")
	}
	provider, _ := p.routing.resolveProvider(model, record.Provider)
	return provider, nil
}

// noteBlocked records a routing refusal against the provider that caused it,
// so the provider stops being ranked, pinned and benchmarked until the block
// expires. A failed persist is logged rather than surfaced: the block still
// applies in memory, and losing it costs one rediscovery.
func (p *proxy) noteBlocked(model, provider, reason string) {
	p.noteBlockedFor("", model, provider, reason)
}

func (p *proxy) noteBlockedFor(keyID, model, provider, reason string) {
	st := p.keyStats(keyID)
	pinned, manual := p.routing.pinInfoFor(keyID, model)
	wasAutoPinned := pinned == provider && !manual
	discovered, err := p.routing.markBlockedFor(keyID, model, provider, reason)
	if wasAutoPinned {
		// markBlocked promotes the next ranked, routable provider. Mirror that
		// transition into persisted stats so the dashboard and a restart see
		// the same pin requests immediately use.
		if replacement, replacementManual := p.routing.pinInfoFor(keyID, model); replacement != "" && !replacementManual {
			st.setAutoPin(model, replacement)
		} else {
			st.clearAutoPin(model)
		}
		syncPersistedAutomaticPinForKey(p.routing, st, keyID, model)
	}
	if discovered {
		log.Printf("provider %s is blocked for %s: %s", provider, model, reason)
	}
	if err != nil {
		// The block applies either way; only its persistence was lost.
		log.Printf("record blocked provider %s for %s: %v", provider, model, err)
	}
}

// noteRoutable forgets a recorded refusal once the provider answers again,
// which is how a loosened guardrail takes effect without a restart.
func (p *proxy) noteRoutable(model, provider string) {
	p.noteRoutableFor("", model, provider)
}

// noteRoutable forgets a recorded refusal once the provider answers again,
// which is how a loosened guardrail takes effect without a restart.
func (p *proxy) noteRoutableFor(keyID, model, provider string) {
	if !p.routing.isBlockedFor(keyID, model, provider) {
		return
	}
	if err := p.routing.clearBlockedFor(keyID, model, provider); err != nil {
		log.Printf("clear blocked provider %s for %s: %v", provider, model, err)
	}
}

// errProviderAnswered marks a benchmark failure the provider itself produced —
// an error status, or a refusal — as opposed to one orr caused by running out
// of time. The distinction matters because a provider that answers with an
// error is describing itself as it is now, while a cancelled test describes
// nothing at all.
var errProviderAnswered = errors.New("provider answered with an error")

// providerTestQuorum is how many of rounds must succeed. A three-round
// benchmark tolerates one failure, so a single timeout does not throw away two
// good measurements; shorter runs must complete every round.
func providerTestQuorum(rounds int) int {
	if rounds >= 3 {
		return rounds - 1
	}
	return rounds
}

// medianFloat is the P50 of values. Rounds are summarized by median rather
// than mean so one slow round cannot drag a provider's measurement with it.
func medianFloat(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	return percentileFloat(sorted, 0.5)
}

// pingPong performs one streaming chat completion and returns the measured
// request record, which the caller records into stats like any other request.
func (p *proxy) pingPong(ctx context.Context, target string, payload []byte, model, provider string) (requestRecord, error) {
	started := p.now()
	record := requestRecord{Time: started, Method: http.MethodPost, Path: "/v1/chat/completions", Model: model, Provider: provider}
	// An empty provider means the caller let OpenRouter's default routing choose;
	// the stream then reports which provider answered, and naming it keeps the
	// error messages below honest about what was refused.
	providerLabel := provider
	if providerLabel == "" {
		providerLabel = "the default route"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		record.Duration = p.now().Sub(started)
		return record, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.cfg.openRouterKey())
	resp, err := p.client.Do(req)
	if err != nil {
		record.Duration = p.now().Sub(started)
		return record, err
	}
	defer resp.Body.Close()
	record.Status = resp.StatusCode
	record.Err = resp.StatusCode < 200 || resp.StatusCode >= 300
	if record.Err {
		// Read the error body rather than reporting the status alone: the
		// status cannot tell a provider that is blocked for this account from
		// one that is merely down, and only the body says which.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		record.Duration = p.now().Sub(started)
		if refusal, blocked := parseBlockedReason(body); blocked {
			record.Blocked, record.BlockedReason = true, refusal.Reason
			return record, fmt.Errorf("provider %s is blocked for this account: %s", providerLabel, refusal.Reason)
		}
		return record, fmt.Errorf("provider returned HTTP %d", resp.StatusCode)
	}
	var ttft time.Duration
	tail := make([]byte, 0, 64*1024)
	buf := make([]byte, 32*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if ttft == 0 {
				ttft = p.now().Sub(started)
			}
			tail = appendTail(tail, buf[:n], 64*1024)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			record.Duration = p.now().Sub(started)
			return record, readErr
		}
	}
	record.Duration = p.now().Sub(started)
	record.TTFT = ttft
	summary := summarizeInto(&record, tail)
	if provider == "" && summary.provider != "" {
		record.Provider = summary.provider
	}
	if refusal, blocked := parseBlockedReason(tail); blocked {
		record.Blocked, record.BlockedReason, record.Err = true, refusal.Reason, true
		return record, fmt.Errorf("provider %s is blocked for this account: %s", providerLabel, refusal.Reason)
	}
	if record.CompletionTokens <= 0 {
		return record, fmt.Errorf("no completion tokens in response")
	}
	return record, nil
}
