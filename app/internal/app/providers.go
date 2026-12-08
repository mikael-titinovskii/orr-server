package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const openRouterAPI = "https://openrouter.ai/api/v1"

// OpenRouter alias ids (~author/family-latest) resolve to a model but expose no endpoint list of their own.
func isAliasModel(model string) bool {
	return strings.HasPrefix(model, "~")
}

// parseModelRef splits an OpenRouter author/model id. A reference needs both
// halves: an id without a slash, or with an empty half, is not a model
// reference at all.
func parseModelRef(model string) (author, slug string, err error) {
	parts := strings.SplitN(model, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("model %q must use author/model format", model)
	}
	return parts[0], parts[1], nil
}

// decimal unmarshals JSON numbers that may be encoded as strings (e.g.
// OpenRouter pricing fields such as "0.00000066"). JSON null is treated as
// zero, matching a missing pricing field.
type decimal float64

func (d *decimal) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*d = 0
		return nil
	}
	var n float64
	if err := json.Unmarshal(trimmed, &n); err == nil {
		*d = decimal(n)
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return fmt.Errorf("decimal must be a JSON number or string: %w", err)
	}
	parsed, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("decimal string %q parse: %w", s, err)
	}
	*d = decimal(parsed)
	return nil
}

func (d decimal) float() float64 { return float64(d) }

type endpointPricing struct {
	Prompt            decimal `json:"prompt"`
	Completion        decimal `json:"completion"`
	Image             decimal `json:"image"`
	Request           decimal `json:"request"`
	InputCacheRead    decimal `json:"input_cache_read"`
	InputCacheWrite   decimal `json:"input_cache_write"`
	InputCacheWrite1h decimal `json:"input_cache_write_1h"`
}

func (ep endpointPricing) supportsCaching() bool {
	return ep.InputCacheRead > 0 || ep.InputCacheWrite > 0 || ep.InputCacheWrite1h > 0
}

func (ep endpointPricing) cacheWrite() decimal {
	if ep.InputCacheWrite > 0 {
		return ep.InputCacheWrite
	}
	return ep.InputCacheWrite1h
}

type endpointList struct {
	Data struct {
		Endpoints []modelEndpoint `json:"endpoints"`
	} `json:"data"`
}

type modelEndpoint struct {
	ProviderName            string          `json:"provider_name"`
	Tag                     string          `json:"tag"`
	Status                  int             `json:"status"`
	SupportedParameters     []string        `json:"supported_parameters"`
	SupportsImplicitCaching bool            `json:"supports_implicit_caching"`
	Pricing                 endpointPricing `json:"pricing"`
	Throughput              *percentiles    `json:"throughput_last_30m"`
	Latency                 *percentiles    `json:"latency_last_30m"`
	Uptime                  *float64        `json:"uptime_last_30m"`
	Quantization            string          `json:"quantization"`
}

type percentiles struct {
	P50 float64 `json:"p50"`
}

func fetchEndpoints(ctx context.Context, client *http.Client, apiBase, apiKey, model string) (endpointList, error) {
	author, slug, err := parseModelRef(model)
	if err != nil {
		return endpointList{}, fmt.Errorf("model must use the OpenRouter author/model format: %w", err)
	}
	endpoint := strings.TrimRight(apiBase, "/") + "/models/" + url.PathEscape(author) + "/" + url.PathEscape(slug) + "/endpoints"
	var result endpointList
	if err := fetchJSON(ctx, client, http.MethodGet, endpoint, apiKey, &result, 8<<20); err != nil {
		return endpointList{}, err
	}
	return result, nil
}

// fetchJSON issues one bounded JSON request and decodes the response into
// target. A non-2xx status is an error; when the body carries an OpenRouter
// error.message, that message is surfaced instead of a bare status. A transport
// failure is wrapped so the caller can match on it, and the response body is
// never echoed back in an error.
func fetchJSON(ctx context.Context, client *http.Client, method, endpoint, apiKey string, target any, limit int64) error {
	request, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return err
	}
	if apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+apiKey)
	}
	request.Header.Set("User-Agent", "orr/"+Version)
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("request %s: %w", endpoint, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return fmt.Errorf("read OpenRouter response: %w", err)
	}
	if int64(len(body)) > limit {
		return fmt.Errorf("OpenRouter response exceeds %d bytes", limit)
	}
	if response.StatusCode != http.StatusOK {
		if message := openRouterErrorMessage(body); message != "" {
			return fmt.Errorf("OpenRouter returned %d: %s", response.StatusCode, message)
		}
		return fmt.Errorf("OpenRouter returned %s", response.Status)
	}
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("decode OpenRouter response: %w", err)
	}
	return nil
}

// openRouterErrorMessage reads the error.message an OpenRouter error envelope
// carries, or "" when the body is not one.
func openRouterErrorMessage(body []byte) string {
	var envelope struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Error == nil {
		return ""
	}
	return envelope.Error.Message
}

func compatibleEndpoints(endpoints []modelEndpoint) []modelEndpoint {
	compatible := make([]modelEndpoint, 0, len(endpoints))
	for _, candidate := range endpoints {
		if candidate.Status == 0 && supports(candidate, "tools") && supports(candidate, "tool_choice") {
			compatible = append(compatible, candidate)
		}
	}
	return rankEndpoints(compatible, false)
}

// rankEndpoints orders endpoints by throughput, cache-read price, and latency.
// Missing or non-positive cache prices and latencies sort after reported values.
func rankEndpoints(endpoints []modelEndpoint, cacheOnly bool) []modelEndpoint {
	if cacheOnly {
		filtered := make([]modelEndpoint, 0, len(endpoints))
		for _, endpoint := range endpoints {
			if endpoint.Pricing.supportsCaching() || endpoint.SupportsImplicitCaching {
				filtered = append(filtered, endpoint)
			}
		}
		endpoints = filtered
	}
	ranked := make([]rankedEndpoint, len(endpoints))
	for i, endpoint := range endpoints {
		ranked[i] = rankedEndpoint{endpoint: endpoint, rank: endpointRankFields(endpoint)}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		return rankLess(ranked[i].rank, ranked[j].rank)
	})
	for i := range ranked {
		endpoints[i] = ranked[i].endpoint
	}
	return endpoints
}

// rankedEndpoint pairs an endpoint with the ranking fields computed from it, so
// the sort compares the values once per endpoint rather than rebuilding them
// for every pair the comparator sees.
type rankedEndpoint struct {
	endpoint modelEndpoint
	rank     rankFields
}

// rankFields is the subset of endpoint data the shared ranking compares.
type rankFields struct {
	throughput float64
	cachePrice float64
	hasCache   bool
	latency    float64
}

// rankLess orders endpoints by throughput (desc), cache-read price (asc), then
// latency (asc). Missing or non-positive cache prices and latencies sort after
// reported values.
func rankLess(left, right rankFields) bool {
	if left.throughput != right.throughput {
		return left.throughput > right.throughput
	}
	if left.hasCache {
		if !right.hasCache {
			return true
		} else if left.cachePrice != right.cachePrice {
			return left.cachePrice < right.cachePrice
		}
	} else if right.hasCache {
		return false
	}
	leftMissing := left.latency <= 0
	rightMissing := right.latency <= 0
	if leftMissing != rightMissing {
		return !leftMissing
	}
	if !leftMissing {
		return left.latency < right.latency
	}
	return false
}

func endpointRankFields(endpoint modelEndpoint) rankFields {
	cachePrice, hasCache := cacheReadPrice(endpoint)
	return rankFields{
		throughput: p50(endpoint.Throughput),
		cachePrice: cachePrice,
		hasCache:   hasCache,
		latency:    p50(endpoint.Latency),
	}
}

func cacheReadPrice(endpoint modelEndpoint) (float64, bool) {
	price := endpoint.Pricing.InputCacheRead.float()
	return price, price > 0
}

func supports(endpoint modelEndpoint, parameter string) bool {
	for _, supported := range endpoint.SupportedParameters {
		if supported == parameter {
			return true
		}
	}
	return false
}

func p50(value *percentiles) float64 {
	if value == nil {
		return -1
	}
	return value.P50
}
