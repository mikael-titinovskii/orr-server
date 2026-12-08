package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// defaultDatabaseURL is the connection string the local compose stack publishes:
// compose.override.yaml maps the postgres service to 127.0.0.1:5433, so `make api`
// reaches it without extra setup. Production sets ORR_DATABASE_URL to the
// in-network service.
const defaultDatabaseURL = "postgres://orr:orr@127.0.0.1:5433/orr?sslmode=disable"

// configuredDatabaseURL resolves the PostgreSQL connection string. ORR_DATABASE_URL
// wins (process environment or dotenv by the usual preference); otherwise the
// local default applies.
func configuredDatabaseURL(fileEnv map[string]string, preferEnvFile bool) string {
	if configured := envValue(fileEnv, "ORR_DATABASE_URL", preferEnvFile); configured != "" {
		return configured
	}
	return defaultDatabaseURL
}

// dataDir is the directory orr keeps file artifacts in — the guardrails verdict
// log and the TUI log file. It is not where the database lives (that is
// Postgres), but ORR_DATA_DIR still lets a container pin these files to a volume.
func dataDir() (string, error) {
	if configured := strings.TrimSpace(os.Getenv("ORR_DATA_DIR")); configured != "" {
		return filepath.Clean(configured), nil
	}
	if runtime.GOOS != "windows" {
		if base := os.Getenv("XDG_DATA_HOME"); base != "" {
			return filepath.Join(base, "orr"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "share", "orr"), nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "orr"), nil
}
