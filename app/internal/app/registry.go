package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// registryTTL bounds how long a fetched OpenRouter catalog is reused before the
// next /registry.json request refetches it. The catalog changes rarely, so a
// short TTL keeps each kimi-code /models refresh from hammering OpenRouter while
// still picking up newly published models within minutes.
const registryTTL = 5 * time.Minute

const registryRetryDelay = 30 * time.Second

// modelRegistry serves the OpenRouter model catalog in kimi-code's
// models.dev-style custom-registry format. See the kimi-code config docs for the
// expected schema: a JSON object keyed by provider id, each entry carrying id,
// name, api, type, and a models map.
type modelRegistry struct {
	client   *http.Client
	upstream string
	apiKey   string
	ttl      time.Duration
	// baseURL is the api the document advertises: where kimi-code is told to
	// send the requests it routes through this deployment.
	baseURL string
	// providerID keys the document, and so names the provider kimi-code
	// refreshes from it. Two deployments of orr set it apart when one client
	// syncs both, instead of each doc overwriting the other's provider.
	providerID string
	// shortlist resolves the models a fetch may advertise: the requesting key's
	// client shortlist. An empty result leaves the full catalog in place. It is
	// applied per request so the cached document stays shared.
	shortlist func(*http.Request) []string
	// virtuals resolves the key's virtual aliases, which are appended to the
	// advertised catalog as copies of their base model entries.
	virtuals func(*http.Request) []virtualModel

	mu       sync.Mutex
	document registryDocument
	fetched  time.Time
	retryAt  time.Time
	lastErr  error
	now      func() time.Time
}

// registryDocument is the whole registry payload, keyed by provider id, in
// kimi-code's models.dev-style custom-registry format.
type registryDocument map[string]registryProvider

// registryProvider is one provider entry of the registry document.
type registryProvider struct {
	ID     string                   `json:"id"`
	Name   string                   `json:"name"`
	API    string                   `json:"api"`
	Type   string                   `json:"type"`
	Models map[string]registryModel `json:"models"`
}

// registryModel is one model entry. Absent data stays absent: a nil Limit or
// Modalities omits the key entirely, and an empty effort list or name omits
// its field, matching the maps the document used to be built from.
type registryModel struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	ToolCall       bool                `json:"tool_call"`
	Reasoning      bool                `json:"reasoning"`
	Limit          *registryLimit      `json:"limit,omitempty"`
	Modalities     *registryModalities `json:"modalities,omitempty"`
	SupportEfforts []string            `json:"support_efforts,omitempty"`
	DefaultEffort  string              `json:"default_effort,omitempty"`
}

type registryLimit struct {
	Context int `json:"context,omitempty"`
	Output  int `json:"output,omitempty"`
}

type registryModalities struct {
	Input  []string `json:"input"`
	Output []string `json:"output"`
}

func newModelRegistry(client *http.Client, upstream, apiKey, listen, publicURL, providerID string, ttl time.Duration) *modelRegistry {
	return &modelRegistry{
		client:     client,
		upstream:   strings.TrimRight(upstream, "/"),
		apiKey:     apiKey,
		ttl:        ttl,
		baseURL:    registryClientBaseURL(publicURL, listen),
		providerID: providerID,
		now:        time.Now,
	}
}

// registryClientBaseURL is the api the document advertises to its clients. A
// configured ORR_PUBLIC_URL wins over the listen address, because only the
// operator knows the address a client reaches: a container binds a wildcard
// address, and the loopback URL derived from it would send a remote client to
// itself. A value with no path is the service root, so /v1 is appended; an
// explicit path is used as given.
func registryClientBaseURL(publicURL, listen string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	if trimmed == "" {
		return registryBaseURL(listen)
	}
	if u, err := url.Parse(trimmed); err == nil && (u.Path == "" || u.Path == "/") {
		return trimmed + "/v1"
	}
	return trimmed
}

// registryBaseURL derives the proxy's own /v1 base URL from the listen address
// so kimi-code can route requests back through the proxy.
func registryBaseURL(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err == nil {
		if host == "" || host == "0.0.0.0" {
			host = "127.0.0.1"
		} else if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
			host = "::1"
		}
		listen = net.JoinHostPort(host, port)
	}
	return "http://" + listen + "/v1"
}

// ServeJSON writes the registry document as application/json, fetching and
// caching the upstream catalog on a cache miss or after the TTL elapses.
func (r *modelRegistry) ServeJSON(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "only GET and HEAD are supported")
		return
	}
	doc, err := r.documentFor(req.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "OpenRouter catalog unavailable")
		return
	}
	// A key's shortlist narrows what kimi-code imports and keeps on refresh.
	// The cached document is never mutated, so other keys still see the rest.
	full := doc
	if r.shortlist != nil {
		if models := r.shortlist(req); len(models) > 0 {
			doc = doc.withShortlist(models)
		}
	}
	if r.virtuals != nil {
		if virtuals := r.virtuals(req); len(virtuals) > 0 {
			doc = doc.withVirtualModels(full, r.providerID, virtuals)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if req.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(doc)
}

// documentFor returns the current registry document, refreshing it from the
// upstream catalog when the cache is empty or stale.
func (r *modelRegistry) documentFor(ctx context.Context) (registryDocument, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.document != nil && r.now().Sub(r.fetched) < r.ttl {
		return r.document, nil
	}
	if r.now().Before(r.retryAt) {
		if r.document != nil {
			return r.document, nil
		}
		return nil, r.lastErr
	}
	doc, err := r.fetch(ctx)
	if err != nil {
		// A cancelled caller must not suppress a healthy subsequent refresh.
		if ctx.Err() == nil {
			r.lastErr = err
			r.retryAt = r.now().Add(registryRetryDelay)
		}
		// Keep serving a stale document on a transient upstream failure rather
		// than failing the whole refresh.
		if r.document != nil {
			return r.document, nil
		}
		return nil, err
	}
	r.document = doc
	r.fetched = r.now()
	r.retryAt = time.Time{}
	r.lastErr = nil
	return doc, nil
}

// fetch pulls the OpenRouter catalog and transforms it into the registry
// document keyed by the configured provider id.
func (r *modelRegistry) fetch(ctx context.Context) (registryDocument, error) {
	var catalog struct {
		Data []registryCatalogEntry `json:"data"`
	}
	if err := fetchQualityJSON(ctx, r.client, r.upstream+"/models", r.apiKey, &catalog); err != nil {
		return nil, err
	}
	models := make(map[string]registryModel, len(catalog.Data))
	for _, entry := range catalog.Data {
		model, ok := toRegistryModel(entry)
		if !ok {
			continue
		}
		models[model.ID] = model
	}
	// Kimi removes models absent from the registry. Never replace a good
	// catalog with an empty or structurally invalid upstream response.
	if len(models) == 0 {
		return nil, errors.New("OpenRouter catalog contains no usable models")
	}
	provider := registryProvider{
		ID:     r.providerID,
		Name:   "OpenRouter (orr)",
		API:    r.baseURL,
		Type:   "openai",
		Models: models,
	}
	return registryDocument{r.providerID: provider}, nil
}

// withShortlist returns a copy of the document whose providers advertise only
// the listed models. The provider entry itself (id, api, type) is kept, so an
// empty match still describes a valid provider with no models rather than
// dropping the provider kimi-code is refreshing.
func (d registryDocument) withShortlist(shortlist []string) registryDocument {
	allowed := make(map[string]bool, len(shortlist))
	for _, model := range shortlist {
		allowed[model] = true
	}
	filtered := make(registryDocument, len(d))
	for id, provider := range d {
		models := make(map[string]registryModel, len(provider.Models))
		for modelID, model := range provider.Models {
			if allowed[modelID] {
				models[modelID] = model
			}
		}
		provider.Models = models
		filtered[id] = provider
	}
	return filtered
}

// withVirtualModels appends the key's virtual aliases to the advertised
// document. Each alias copies its base model's entry from the unfiltered
// catalog — so a shortlist that hides the base does not hide the alias — and
// takes the alias as its id and display name.
func (d registryDocument) withVirtualModels(base registryDocument, providerID string, virtuals []virtualModel) registryDocument {
	if len(virtuals) == 0 {
		return d
	}
	provider, ok := d[providerID]
	if !ok {
		template, found := base[providerID]
		if !found {
			return d
		}
		provider = registryProvider{
			ID:     template.ID,
			Name:   template.Name,
			API:    template.API,
			Type:   template.Type,
			Models: map[string]registryModel{},
		}
	}
	models := make(map[string]registryModel, len(provider.Models)+len(virtuals))
	for id, model := range provider.Models {
		models[id] = model
	}
	for _, entry := range virtuals {
		model, found := findRegistryModel(base, providerID, entry.Base)
		if !found {
			model = registryModel{Name: entry.Model}
		}
		model.ID = entry.Model
		model.Name = entry.Model
		models[entry.Model] = model
	}
	provider.Models = models
	out := make(registryDocument, len(d))
	for id, entry := range d {
		out[id] = entry
	}
	out[providerID] = provider
	return out
}

func findRegistryModel(doc registryDocument, preferredProvider, model string) (registryModel, bool) {
	if provider, ok := doc[preferredProvider]; ok {
		if entry, found := provider.Models[model]; found {
			return entry, true
		}
	}
	for _, provider := range doc {
		if entry, found := provider.Models[model]; found {
			return entry, true
		}
	}
	return registryModel{}, false
}

// registryCatalogEntry is the subset of an OpenRouter /api/v1/models catalog
// entry the registry and the Models page need.
type registryCatalogEntry struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	CanonicalSlug       string   `json:"canonical_slug"`
	Created             int64    `json:"created"`
	ContextLength       int      `json:"context_length"`
	SupportedParameters []string `json:"supported_parameters"`
	TopProvider         struct {
		MaxCompletionTokens int `json:"max_completion_tokens"`
	} `json:"top_provider"`
	Architecture struct {
		InputModalities  []string `json:"input_modalities"`
		OutputModalities []string `json:"output_modalities"`
	} `json:"architecture"`
	Reasoning struct {
		SupportedEfforts []string `json:"supported_efforts"`
		DefaultEffort    string   `json:"default_effort"`
	} `json:"reasoning"`
}

// catalogModel is one searchable entry of the upstream model catalog: the id a
// request names and the display name the catalog publishes for it.
type catalogModel struct {
	ID   string
	Name string
}

// fetchCatalogModels lists the upstream catalog's models for the dashboard's
// `k` picker, so a model nothing has requested yet is still findable.
func fetchCatalogModels(ctx context.Context, client *http.Client, upstream, apiKey string) ([]catalogModel, error) {
	var catalog struct {
		Data []registryCatalogEntry `json:"data"`
	}
	if err := fetchQualityJSON(ctx, client, strings.TrimRight(upstream, "/")+"/models", apiKey, &catalog); err != nil {
		return nil, err
	}
	models := make([]catalogModel, 0, len(catalog.Data))
	for _, entry := range catalog.Data {
		if strings.TrimSpace(entry.ID) == "" {
			continue
		}
		models = append(models, catalogModel{ID: entry.ID, Name: entry.Name})
	}
	return models, nil
}

// toRegistryModel maps one catalog entry to kimi-code's model schema. It returns
// false when the entry has no usable id.
func toRegistryModel(entry registryCatalogEntry) (registryModel, bool) {
	if strings.TrimSpace(entry.ID) == "" {
		return registryModel{}, false
	}
	model := registryModel{
		ID:        entry.ID,
		Name:      entry.Name,
		ToolCall:  containsString(entry.SupportedParameters, "tools"),
		Reasoning: containsString(entry.SupportedParameters, "reasoning"),
	}
	if entry.ContextLength > 0 || entry.TopProvider.MaxCompletionTokens > 0 {
		model.Limit = &registryLimit{
			Context: entry.ContextLength,
			Output:  entry.TopProvider.MaxCompletionTokens,
		}
	}
	if len(entry.Architecture.InputModalities) > 0 || len(entry.Architecture.OutputModalities) > 0 {
		model.Modalities = &registryModalities{
			Input:  entry.Architecture.InputModalities,
			Output: entry.Architecture.OutputModalities,
		}
	}
	if len(entry.Reasoning.SupportedEfforts) > 0 {
		model.SupportEfforts = entry.Reasoning.SupportedEfforts
	}
	if entry.Reasoning.DefaultEffort != "" {
		model.DefaultEffort = entry.Reasoning.DefaultEffort
	}
	return model, true
}
