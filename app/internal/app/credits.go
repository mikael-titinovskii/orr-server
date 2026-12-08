package app

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

var creditPollInterval = 5 * time.Minute
var statsSaveInterval = 30 * time.Second

func fetchCreditInfo(ctx context.Context, client *http.Client, upstream, apiKey string, s *stats) {
	base, err := url.Parse(strings.TrimRight(upstream, "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		log.Printf("credit poll: invalid upstream URL")
		return
	}
	base.Path = strings.TrimRight(base.Path, "/") + "/key"
	base.RawQuery = ""
	base.Fragment = ""
	var result struct {
		Data struct {
			UsageMonthly json.RawMessage `json:"usage_monthly"`
			Limit        json.RawMessage `json:"limit"`
			LimitReset   *string         `json:"limit_reset"`
		} `json:"data"`
	}
	if err := fetchJSON(ctx, client, http.MethodGet, base.String(), apiKey, &result, 1<<20); err != nil {
		log.Printf("credit poll: %v", err)
		return
	}
	var usage, limit *float64
	if raw := result.Data.UsageMonthly; len(raw) > 0 && string(raw) != "null" {
		if n, ok := decodeJSONFloat(raw); ok {
			usage = &n
		}
	}
	if raw := result.Data.Limit; len(raw) > 0 {
		if string(raw) == "null" {
			// A null limit means the key has no credit cap.
			zero := 0.0
			limit = &zero
		} else if n, ok := decodeJSONFloat(raw); ok {
			limit = &n
		}
	}
	// Only update state when the response actually carries data, so a 200 with
	// an empty or foreign envelope cannot zero out previously good values.
	if usage != nil || limit != nil || result.Data.LimitReset != nil {
		usageValue, limitValue, resetValue := 0.0, 0.0, ""
		if usage != nil {
			usageValue = *usage
		}
		if limit != nil {
			limitValue = *limit
		}
		if result.Data.LimitReset != nil {
			resetValue = *result.Data.LimitReset
		}
		// A payload that carries only the cap still updates the budget, but it
		// says nothing about spend: the last polled usage keeps standing.
		s.updateKeyInfo(usageValue, usage != nil, limitValue, resetValue)
	}
}

// decodeJSONFloat decodes a JSON number that may be encoded as a string (for
// example OpenRouter quoting usage_monthly as "12.5"). JSON null and other
// shapes are rejected.
func decodeJSONFloat(raw json.RawMessage) (float64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	var n float64
	if err := json.Unmarshal(trimmed, &n); err == nil {
		return n, true
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

// pollKeyCredits refreshes the OpenRouter limit and monthly spend for the key a
// request arrived on. The raw token exists only for this call: it is used as the
// Authorization header of one /key request and never stored. One refresh per key
// per creditPollInterval, off the request path.
func (p *proxy) pollKeyCredits(token, keyID string) {
	if token == "" || keyID == "" || p.cfg.db == nil {
		return
	}
	now := p.now()
	p.creditPollMu.Lock()
	if last, ok := p.creditPolled[keyID]; ok && now.Sub(last) < creditPollInterval {
		p.creditPollMu.Unlock()
		return
	}
	p.creditPolled[keyID] = now
	p.creditPollMu.Unlock()

	scope := p.keyStats(keyID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		fetchCreditInfo(ctx, p.client, p.cfg.Upstream, token, scope)
	}()
}

func pollCredits(ctx context.Context, client *http.Client, upstream, apiKey string, s *stats, gate *leaderGate) {
	if strings.TrimSpace(apiKey) == "" {
		return
	}
	poll := func() {
		// A standby polls nothing: the figures belong to the leader's scope and
		// this process must not write them.
		if !gate.serving() {
			return
		}
		fetchCreditInfo(ctx, client, upstream, apiKey, s)
	}
	poll()
	ticker := time.NewTicker(creditPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			poll()
		}
	}
}

func saveStatsPeriodically(ctx context.Context, scopes *statsSet, db *store.Store, gate *leaderGate, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(statsSaveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Only the lease holder writes: a standby's snapshot is older than the
			// leader's and would overwrite it.
			if !gate.serving() {
				continue
			}
			if err := scopes.save(db); err != nil {
				log.Printf("periodic stats save: %v", err)
			}
		}
	}
}
