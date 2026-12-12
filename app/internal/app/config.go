package app

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/loop"
	"github.com/mikael-titinovskii/orr-server/internal/store"
)

type config struct {
	Listen                     string
	Upstream                   string
	Models                     map[string]providerConfig
	LogRequests                bool
	OpenRouterAPIKey           string
	PinTTL                     time.Duration
	UpdateMaxProviders         int
	UpdateCacheOnly            bool
	RateLimitFailoverThreshold int
	Degradation                *bool
	DegradationThreshold       float64
	DegradationWindow          time.Duration
	DegradationMinSamples      int
	DegradationCooldown        time.Duration
	DegradationTimeout         time.Duration
	Loop                       loopConfig
	Guardrails                 guardrailsConfig
	Auth                       authConfig
	db                         *store.Store
	DatabaseURL                string
	// WebDir serves the dashboard bundle from disk. Empty leaves the API
	// alone, which is the local dev shape, where Vite serves the UI.
	WebDir string
	// PublicURL is the absolute address clients reach this deployment at. The
	// registry document advertises it as the api, because a deployment that
	// binds a wildcard address cannot derive the address a remote client sees.
	// Empty derives it from Listen.
	PublicURL string
	// RegistryProviderID keys the registry document, and so names the provider
	// kimi-code refreshes from it. Deployments set it apart so one client can
	// sync several of them without each document overwriting the other's
	// provider.
	RegistryProviderID string
	preferEnvFile      bool
}

// authConfig is how people sign in. Type picks the door the login page presents
// — "password" or "dex" — but password verification stays available whenever an
// account has a hash, so dex mode cannot lock an operator out. The Dex fields
// are a standard OIDC authorization-code client.
type authConfig struct {
	Type            string
	DexIssuer       string
	DexClientID     string
	DexClientSecret string
	DexRedirectURL  string
	SessionTTL      time.Duration
}

const (
	authTypePassword = "password"
	authTypeDex      = "dex"
	// defaultSessionTTL is how long a sign-in lasts before the next request asks
	// for the password again.
	defaultSessionTTL = 720 * time.Hour // 30 days
)

// defaultRateLimitFailoverThreshold counts the provider-attributed 429s one
// model tolerates before orr moves to another provider. One means the first 429
// fails over immediately, which is what a client that never retries — an agent
// subagent, for instance — needs: a forwarded 429 ends its turn, and an unused
// tolerance cannot help it. A user who prefers the client to see the first 429
// can raise it through ORR_429_FAILOVER_THRESHOLD.
const defaultRateLimitFailoverThreshold = 1

// defaultUpdateMaxProviders bounds how many providers a model's refreshed order
// keeps. It is generous enough to hold a model's whole compatible endpoint list
// — at a lower bound the tail is truncated on every refresh, so a model with
// more endpoints than the cap silently loses providers — while still bounding
// the routing table and a "test all" run.
const defaultUpdateMaxProviders = 100

// defaultRegistryProviderID is the registry document's provider key when
// ORR_REGISTRY_PROVIDER_ID is unset. It is the id kimi-code's local dev shape
// syncs, so the default keeps a single-deployment setup working unchanged.
const defaultRegistryProviderID = "openrouter"

// loopMode is what orr does when the tail of a streamed response starts
// repeating itself.
type loopMode string

const (
	loopModeOff     loopMode = "off"
	loopModeObserve loopMode = "observe"
	loopModeAbort   loopMode = "abort"
	loopModeRecover loopMode = "recover"
)

// loopConfig holds loop detection's mode and thresholds. MinPeriod and
// MinRepeat bound how much of the stream the detector holds: nothing larger
// than those two windows is ever compared.
type loopConfig struct {
	Mode             loopMode
	MinPeriod        int
	MinRepeat        int
	MaxContinuations int
	Penalty          float64
}

// Loop detection ships on in recover mode: the repeating tail is cut out, the
// continuation is requested again with anti-repetition sampling, and the two
// pieces are spliced into one stream. Off, observe, and abort are the quieter
// alternatives ORR_LOOP_DETECTION accepts.
const (
	defaultLoopMode             = loopModeRecover
	defaultLoopMinPeriod        = 32
	defaultLoopMinRepeat        = 512
	defaultLoopMaxContinuations = 1
	defaultLoopPenalty          = 0.4
	minLoopMinPeriod            = 8
	maxLoopPenalty              = 2
	// maxLoopMinPeriod is the detector's own period ceiling, not a tuned limit, and
	// it is half of loop.MaxPeriod rather than all of it: a repeating unit shorter
	// than the minimum is rounded up to a multiple of it, and that multiple still has
	// to fit inside what tier 1 considers. At the full 2048 a 40-byte unit rounds to
	// 2080 and is discarded, which is the silent no-detection this bound exists to
	// prevent — with 1024 the worst rounding (minimum + unit - 1) stays under 2048.
	maxLoopMinPeriod = loop.MaxPeriod / 2
	// minLoopMinRepeat is the detector's own suffix floor: whatever is configured,
	// tier 2 never accepts a shorter exactly periodic suffix, so a smaller minimum
	// repetition is raised to this instead of applied.
	minLoopMinRepeat = loop.MinSuffixBytes
	// maxLoopMinRepeat is the detector's own ring size, not a tuned limit: it keeps
	// only that much text per channel, so a minimum repetition longer than the ring
	// can never be confirmed. Above it detection does not get stricter, it silently
	// never fires.
	maxLoopMinRepeat = loop.RingBytes
)

// Degradation recovery ships on: it only ever acts on an automatic pin, and
// its cooldown bounds how often it may spend a benchmark. The threshold is the
// share of a provider's own baseline vitals that still counts as healthy.
const (
	defaultDegradationThreshold  = 0.6
	defaultDegradationWindow     = 2 * time.Minute
	defaultDegradationMinSamples = 3
	defaultDegradationCooldown   = 10 * time.Minute
	defaultDegradationTimeout    = 10 * time.Second
)

// providerConfig is the routing configuration the application works with; the
// store owns its definition and its persistence.
type providerConfig = store.Model

func hasRouting(p providerConfig) bool {
	return len(p.Order) > 0 || len(p.Only) > 0 || len(p.Ignore) > 0 || p.AllowFallbacks != nil ||
		p.RequireParameters != nil || p.DataCollection != "" || p.ZDR != nil || p.Sort != ""
}

func loadConfig(envPath string) (config, error) {
	return loadConfigWithOptions(envPath, false)
}

func loadConfigWithOptions(envPath string, preferEnvFile bool) (config, error) {
	cfg := config{
		Listen:                     "127.0.0.1:8788",
		Upstream:                   openRouterAPI,
		LogRequests:                true,
		PinTTL:                     time.Hour,
		UpdateMaxProviders:         defaultUpdateMaxProviders,
		UpdateCacheOnly:            false,
		RegistryProviderID:         defaultRegistryProviderID,
		RateLimitFailoverThreshold: defaultRateLimitFailoverThreshold,
		DegradationThreshold:       defaultDegradationThreshold,
		DegradationWindow:          defaultDegradationWindow,
		DegradationMinSamples:      defaultDegradationMinSamples,
		DegradationCooldown:        defaultDegradationCooldown,
		DegradationTimeout:         defaultDegradationTimeout,
		Loop: loopConfig{
			Mode:             defaultLoopMode,
			MinPeriod:        defaultLoopMinPeriod,
			MinRepeat:        defaultLoopMinRepeat,
			MaxContinuations: defaultLoopMaxContinuations,
			Penalty:          defaultLoopPenalty,
		},
		Guardrails:    defaultGuardrailsConfig(),
		Auth:          authConfig{Type: authTypePassword, SessionTTL: defaultSessionTTL},
		preferEnvFile: preferEnvFile,
	}

	fileEnv, err := readDotEnv(envPath)
	if err != nil {
		return config{}, err
	}
	value := func(name string) string { return envValue(fileEnv, name, preferEnvFile) }
	if listen := value("ORR_LISTEN"); listen != "" {
		cfg.Listen = listen
	}
	if upstream := value("ORR_UPSTREAM"); upstream != "" {
		cfg.Upstream = upstream
	}
	if parsed, err := parseBoolVar(value, "ORR_LOG_REQUESTS"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.LogRequests = *parsed
	}
	if parsed, err := parseDurationVar(value, "ORR_PIN_TTL"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.PinTTL = *parsed
	}
	if parsed, err := parsePositiveIntVar(value, "ORR_UPDATE_MAX_PROVIDERS"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.UpdateMaxProviders = *parsed
	}
	if parsed, err := parseBoolVar(value, "ORR_UPDATE_CACHE_ONLY"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.UpdateCacheOnly = *parsed
	}
	if parsed, err := parsePositiveIntVar(value, "ORR_429_FAILOVER_THRESHOLD"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.RateLimitFailoverThreshold = *parsed
	}
	if parsed, err := parseBoolVar(value, "ORR_DEGRADATION"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.Degradation = parsed
	}
	if parsed, err := parseFractionVar(value, "ORR_DEGRADATION_THRESHOLD"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.DegradationThreshold = *parsed
	}
	if parsed, err := parseDurationVar(value, "ORR_DEGRADATION_WINDOW"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.DegradationWindow = *parsed
	}
	if parsed, err := parsePositiveIntVar(value, "ORR_DEGRADATION_MIN_SAMPLES"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.DegradationMinSamples = *parsed
	}
	if parsed, err := parseDurationVar(value, "ORR_DEGRADATION_COOLDOWN"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.DegradationCooldown = *parsed
	}
	if parsed, err := parseDurationVar(value, "ORR_DEGRADATION_TIMEOUT"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.DegradationTimeout = *parsed
	}
	if raw := value("ORR_LOOP_DETECTION"); raw != "" {
		parsed, err := parseLoopMode(raw)
		if err != nil {
			return config{}, err
		}
		cfg.Loop.Mode = parsed
	}
	if parsed, err := parseIntVar(value, "ORR_LOOP_MIN_PERIOD"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.Loop.MinPeriod = *parsed
	}
	if parsed, err := parseIntVar(value, "ORR_LOOP_MIN_REPEAT"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.Loop.MinRepeat = *parsed
	}
	if parsed, err := parseIntVar(value, "ORR_LOOP_MAX_CONTINUATIONS"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.Loop.MaxContinuations = *parsed
	}
	if parsed, err := parseNumberVar(value, "ORR_LOOP_PENALTY"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.Loop.Penalty = *parsed
	}
	guardrails, err := parseGuardrailsConfig(value)
	if err != nil {
		return config{}, err
	}
	cfg.Guardrails = guardrails
	if authType := strings.ToLower(value("ORR_AUTH_TYPE")); authType != "" {
		cfg.Auth.Type = authType
	}
	cfg.Auth.DexIssuer = value("ORR_DEX_ISSUER")
	cfg.Auth.DexClientID = value("ORR_DEX_CLIENT_ID")
	cfg.Auth.DexClientSecret = value("ORR_DEX_CLIENT_SECRET")
	cfg.Auth.DexRedirectURL = value("ORR_DEX_REDIRECT_URL")
	if parsed, err := parseDurationVar(value, "ORR_SESSION_TTL"); err != nil {
		return config{}, err
	} else if parsed != nil {
		cfg.Auth.SessionTTL = *parsed
	}
	cfg.OpenRouterAPIKey = value("OPENROUTER_API_KEY")
	cfg.WebDir = strings.TrimSpace(value("ORR_WEB_DIR"))
	cfg.PublicURL = strings.TrimSpace(value("ORR_PUBLIC_URL"))
	if providerID := strings.TrimSpace(value("ORR_REGISTRY_PROVIDER_ID")); providerID != "" {
		cfg.RegistryProviderID = providerID
	}

	cfg.Models = make(map[string]providerConfig)
	cfg.DatabaseURL = configuredDatabaseURL(fileEnv, preferEnvFile)

	if err := cfg.validate(); err != nil {
		return config{}, fmt.Errorf("invalid config: %w", err)
	}
	return cfg, nil
}

func readDotEnv(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read environment file %s: %w", path, err)
	}
	defer file.Close()

	values := make(map[string]string)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		name, raw, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if !ok || !validEnvName(name) {
			return nil, fmt.Errorf("parse environment file %s:%d: expected NAME=VALUE", path, lineNumber)
		}
		parsed, err := parseDotEnvValue(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("parse environment file %s:%d: %w", path, lineNumber, err)
		}
		values[name] = parsed
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read environment file %s: %w", path, err)
	}
	return values, nil
}

func validEnvName(name string) bool {
	for i, char := range name {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || char == '_' || (i > 0 && char >= '0' && char <= '9') {
			continue
		}
		return false
	}
	return name != ""
}

func parseDotEnvValue(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if raw[0] == '\'' {
		if len(raw) < 2 || raw[len(raw)-1] != '\'' {
			return "", fmt.Errorf("unterminated single-quoted value")
		}
		return raw[1 : len(raw)-1], nil
	}
	if raw[0] == '"' {
		if len(raw) < 2 || raw[len(raw)-1] != '"' {
			return "", fmt.Errorf("unterminated double-quoted value")
		}
		value, err := strconv.Unquote(raw)
		if err != nil {
			return "", fmt.Errorf("invalid double-quoted value: %w", err)
		}
		return value, nil
	}
	for i, char := range raw {
		if char == '#' && i > 0 && (raw[i-1] == ' ' || raw[i-1] == '\t') {
			return strings.TrimSpace(raw[:i]), nil
		}
	}
	return raw, nil
}

func envValue(fileEnv map[string]string, name string, preferEnvFile bool) string {
	if preferEnvFile {
		if value, ok := fileEnv[name]; ok {
			return strings.TrimSpace(value)
		}
	}
	if value, ok := os.LookupEnv(name); ok {
		return strings.TrimSpace(value)
	}
	return strings.TrimSpace(fileEnv[name])
}

// Typed env-parse helpers over the value seam. Each returns a nil value when
// the variable is unset, so the caller only overrides a default when one was
// actually given, and each produces the same "parse NAME: …" error the inline
// stanzas it replaces did.
func parseBoolVar(value func(string) string, name string) (*bool, error) {
	raw := value(name)
	if raw == "" {
		return nil, nil
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	return &parsed, nil
}

func parseDurationVar(value func(string) string, name string) (*time.Duration, error) {
	raw := value(name)
	if raw == "" {
		return nil, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	return &parsed, nil
}

func parsePositiveIntVar(value func(string) string, name string) (*int, error) {
	raw := value(name)
	if raw == "" {
		return nil, nil
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 1 {
		return nil, fmt.Errorf("parse %s: must be a positive integer", name)
	}
	return &parsed, nil
}

func parseFractionVar(value func(string) string, name string) (*float64, error) {
	raw := value(name)
	if raw == "" {
		return nil, nil
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed <= 0 || parsed > 1 {
		return nil, fmt.Errorf("parse %s: must be a fraction above 0 and at most 1", name)
	}
	return &parsed, nil
}

// parseIntVar and parseNumberVar cover the loop settings, whose ranges are
// checked against each other after parsing rather than being bounded here, so
// only the shape is enforced at parse time.
func parseIntVar(value func(string) string, name string) (*int, error) {
	raw := value(name)
	if raw == "" {
		return nil, nil
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return nil, fmt.Errorf("parse %s: must be an integer", name)
	}
	return &parsed, nil
}

func parseNumberVar(value func(string) string, name string) (*float64, error) {
	raw := value(name)
	if raw == "" {
		return nil, nil
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return nil, fmt.Errorf("parse %s: must be a number", name)
	}
	return &parsed, nil
}

// parseLoopMode reads ORR_LOOP_DETECTION. An unrecognized value is an error
// that names every accepted one, so a typo fails at startup instead of
// silently falling back to a mode the operator did not choose.
func parseLoopMode(raw string) (loopMode, error) {
	switch mode := loopMode(strings.ToLower(strings.TrimSpace(raw))); mode {
	case loopModeOff, loopModeObserve, loopModeAbort, loopModeRecover:
		return mode, nil
	default:
		return "", fmt.Errorf("parse ORR_LOOP_DETECTION: must be one of %s, %s, %s, or %s", loopModeOff, loopModeObserve, loopModeAbort, loopModeRecover)
	}
}

func (c config) openRouterKey() string {
	if key := strings.TrimSpace(c.OpenRouterAPIKey); key != "" {
		return key
	}
	if c.preferEnvFile {
		return ""
	}
	return strings.TrimSpace(os.Getenv("OPENROUTER_API_KEY"))
}

// degradationDefault is the state degradation recovery starts in before any dashboard
// keystroke has been saved. ORR_DEGRADATION seeds it; an unset variable leaves
// the feature on.
func (c config) degradationDefault() bool {
	if c.Degradation != nil {
		return *c.Degradation
	}
	return true
}

func (c config) validate() error {
	if strings.TrimSpace(c.Listen) == "" {
		return fmt.Errorf("listen cannot be empty")
	}
	u, err := url.Parse(c.Upstream)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("upstream must be a valid http(s) URL")
	}
	if c.PublicURL != "" {
		u, err := url.Parse(c.PublicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("ORR_PUBLIC_URL must be a valid http(s) URL")
		}
	}
	// The id keys the document kimi-code imports and prefixes every model alias
	// it creates, so a space or a slash would make an alias that cannot be read
	// back.
	if strings.ContainsAny(c.RegistryProviderID, " \t/") {
		return fmt.Errorf("ORR_REGISTRY_PROVIDER_ID cannot contain spaces or slashes")
	}
	if c.PinTTL < 0 {
		return fmt.Errorf("ORR_PIN_TTL cannot be negative")
	}
	if c.UpdateMaxProviders < 1 {
		return fmt.Errorf("ORR_UPDATE_MAX_PROVIDERS must be at least 1")
	}
	if c.RateLimitFailoverThreshold < 1 {
		return fmt.Errorf("ORR_429_FAILOVER_THRESHOLD must be at least 1")
	}
	if c.DegradationThreshold <= 0 || c.DegradationThreshold > 1 {
		return fmt.Errorf("ORR_DEGRADATION_THRESHOLD must be above 0 and at most 1")
	}
	if c.DegradationWindow <= 0 || c.DegradationWindow >= degradationBaselineWindow {
		return fmt.Errorf("ORR_DEGRADATION_WINDOW must be positive and shorter than the %s baseline window", degradationBaselineWindow)
	}
	if c.DegradationMinSamples < 1 {
		return fmt.Errorf("ORR_DEGRADATION_MIN_SAMPLES must be at least 1")
	}
	if c.DegradationCooldown <= 0 {
		return fmt.Errorf("ORR_DEGRADATION_COOLDOWN must be positive")
	}
	if c.DegradationTimeout <= 0 {
		return fmt.Errorf("ORR_DEGRADATION_TIMEOUT must be positive")
	}
	if err := c.validateLoop(); err != nil {
		return err
	}
	if err := c.Guardrails.validate(); err != nil {
		return err
	}
	if err := c.Auth.validate(); err != nil {
		return err
	}
	return validateModels(c.Models)
}

// validate rejects an unknown auth mode and, in dex mode, a client missing any
// of the four values the authorization-code flow needs, so a half-configured
// sign-in fails at startup rather than at the first login.
func (c authConfig) validate() error {
	switch c.Type {
	case "", authTypePassword:
	case authTypeDex:
		for _, required := range []struct{ name, value string }{
			{"ORR_DEX_ISSUER", c.DexIssuer},
			{"ORR_DEX_CLIENT_ID", c.DexClientID},
			{"ORR_DEX_CLIENT_SECRET", c.DexClientSecret},
			{"ORR_DEX_REDIRECT_URL", c.DexRedirectURL},
		} {
			if strings.TrimSpace(required.value) == "" {
				return fmt.Errorf("%s is required when ORR_AUTH_TYPE=%s", required.name, authTypeDex)
			}
		}
	default:
		return fmt.Errorf("ORR_AUTH_TYPE must be %s or %s", authTypePassword, authTypeDex)
	}
	// Zero means unset (the session layer falls back to the default); only a
	// negative value, which no default can rescue, is refused.
	if c.SessionTTL < 0 {
		return fmt.Errorf("ORR_SESSION_TTL cannot be negative")
	}
	return nil
}

// validateLoop runs after parsing because the windows are only meaningful
// against each other: a repeat shorter than two periods cannot be told apart
// from ordinary phrasing, and a repeat longer than the detector's ring can never
// be confirmed at all. The detector's own absolute bounds are checked first,
// before the relative ones: a period it discards or a repeat it would raise
// silently weakens detection whatever the other setting is.
func (c config) validateLoop() error {
	switch c.Loop.Mode {
	case loopModeOff, loopModeObserve, loopModeAbort, loopModeRecover:
	default:
		return fmt.Errorf("ORR_LOOP_DETECTION must be one of %s, %s, %s, or %s", loopModeOff, loopModeObserve, loopModeAbort, loopModeRecover)
	}
	if c.Loop.MinPeriod < minLoopMinPeriod {
		return fmt.Errorf("ORR_LOOP_MIN_PERIOD must be at least %d", minLoopMinPeriod)
	}
	if c.Loop.MinPeriod > maxLoopMinPeriod {
		return fmt.Errorf("ORR_LOOP_MIN_PERIOD must be at most %d, the longest repeating unit the detector considers: tier 1 discards a longer period, so detection silently never fires instead of getting stricter", maxLoopMinPeriod)
	}
	if c.Loop.MinRepeat < minLoopMinRepeat {
		return fmt.Errorf("ORR_LOOP_MIN_REPEAT must be at least %d: the detector never looks back less than that, so a smaller value would be raised to it rather than applied", minLoopMinRepeat)
	}
	if c.Loop.MinRepeat < 2*c.Loop.MinPeriod {
		return fmt.Errorf("ORR_LOOP_MIN_REPEAT must be at least twice ORR_LOOP_MIN_PERIOD (%d)", 2*c.Loop.MinPeriod)
	}
	if c.Loop.MinRepeat > maxLoopMinRepeat {
		return fmt.Errorf("ORR_LOOP_MIN_REPEAT must be at most %d, the detector's ring size: a longer repeat never fits in the text it keeps, so tier 2 cannot confirm it and detection silently never fires", maxLoopMinRepeat)
	}
	if c.Loop.MaxContinuations < 0 {
		return fmt.Errorf("ORR_LOOP_MAX_CONTINUATIONS cannot be negative")
	}
	if c.Loop.Penalty < 0 || c.Loop.Penalty > maxLoopPenalty {
		return fmt.Errorf("ORR_LOOP_PENALTY must be between 0 and %g", float64(maxLoopPenalty))
	}
	return nil
}

// validateModels rejects stored routing values the upstream API would refuse, so
// a hand-edited row fails at startup instead of turning every request for that
// model into a 400.
func validateModels(models map[string]providerConfig) error {
	for model, provider := range models {
		if _, _, err := parseModelRef(model); err != nil {
			return err
		}
		if provider.DataCollection != "" && provider.DataCollection != "allow" && provider.DataCollection != "deny" {
			return fmt.Errorf("model %s: data_collection must be allow or deny", model)
		}
		if provider.Sort != "" && provider.Sort != "price" && provider.Sort != "throughput" && provider.Sort != "latency" {
			return fmt.Errorf("model %s: sort must be price, throughput, or latency", model)
		}
	}
	return nil
}
