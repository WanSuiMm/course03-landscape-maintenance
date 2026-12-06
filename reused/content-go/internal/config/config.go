// Package config loads the isolated Go service's process configuration.
package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const defaultProjectionConsumer = "searchforge-content-v1"

// Config contains values that are safe to pass to service constructors. The
// database URL and projection token are secrets and must never be logged.
type Config struct {
	DatabaseURL        string
	Schema             string
	Address            string
	AllowWildcardBind  bool
	DBConnectTimeout   time.Duration
	RequestTimeout     time.Duration
	MaxConcurrent      int
	ProjectionToken    string
	ProjectionConsumer string
	AuthBurst          int
	AuthRatePerSecond  float64
	ShutdownTimeout    time.Duration
	RedisURL           string
	RedisTimeout       time.Duration
	RedisContentTTL    time.Duration
	RedisMaxEntries    int
}

// Load reads the service configuration from the SF_GO_* environment. Error
// messages identify the setting but never include an environment value.
func Load() (Config, error) {
	var cfg Config
	cfg.DatabaseURL = strings.TrimSpace(os.Getenv("SF_GO_DATABASE_URL"))
	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("SF_GO_DATABASE_URL is required")
	}

	cfg.Schema = envString("SF_GO_SCHEMA", "sf_go_v1")
	if !validSchema(cfg.Schema) {
		return Config{}, fmt.Errorf("SF_GO_SCHEMA must be a lowercase PostgreSQL identifier of at most 63 characters")
	}
	cfg.Address = envString("SF_GO_ADDRESS", "127.0.0.1:8092")
	allowWildcard, err := envBool("SF_GO_ALLOW_WILDCARD_BIND", false)
	if err != nil {
		return Config{}, err
	}
	cfg.AllowWildcardBind = allowWildcard
	if err := validateAddress(cfg.Address, cfg.AllowWildcardBind); err != nil {
		return Config{}, err
	}

	connectSeconds, err := envInt("SF_GO_DB_CONNECT_TIMEOUT_SECONDS", 5)
	if err != nil || connectSeconds < 1 || connectSeconds > 120 {
		return Config{}, fmt.Errorf("SF_GO_DB_CONNECT_TIMEOUT_SECONDS must be from 1 to 120")
	}
	cfg.DBConnectTimeout = time.Duration(connectSeconds) * time.Second
	requestSeconds, err := envInt("SF_GO_REQUEST_TIMEOUT_SECONDS", 10)
	if err != nil || requestSeconds < 1 || requestSeconds > 300 {
		return Config{}, fmt.Errorf("SF_GO_REQUEST_TIMEOUT_SECONDS must be from 1 to 300")
	}
	cfg.RequestTimeout = time.Duration(requestSeconds) * time.Second
	concurrent, err := envInt("SF_GO_MAX_CONCURRENT", 32)
	if err != nil || concurrent < 1 || concurrent > 256 {
		return Config{}, fmt.Errorf("SF_GO_MAX_CONCURRENT must be from 1 to 256")
	}
	cfg.MaxConcurrent = concurrent

	cfg.ProjectionToken = os.Getenv("SF_GO_PROJECTION_TOKEN")
	if cfg.ProjectionToken != "" && (len(cfg.ProjectionToken) < 32 || strings.ContainsAny(cfg.ProjectionToken, "\r\n")) {
		return Config{}, fmt.Errorf("SF_GO_PROJECTION_TOKEN must contain at least 32 characters and no line breaks")
	}
	cfg.ProjectionConsumer = envString("SF_GO_PROJECTION_CONSUMER", defaultProjectionConsumer)
	if strings.TrimSpace(cfg.ProjectionConsumer) != cfg.ProjectionConsumer || len(cfg.ProjectionConsumer) < 1 || len(cfg.ProjectionConsumer) > 200 {
		return Config{}, fmt.Errorf("SF_GO_PROJECTION_CONSUMER must contain 1 to 200 non-whitespace characters")
	}
	cfg.AuthBurst, err = envInt("SF_GO_AUTH_BURST", 120)
	if err != nil || cfg.AuthBurst < 1 || cfg.AuthBurst > 10000 {
		return Config{}, fmt.Errorf("SF_GO_AUTH_BURST must be from 1 to 10000")
	}
	cfg.AuthRatePerSecond, err = envFloat("SF_GO_AUTH_RATE_PER_SECOND", 60)
	if err != nil || cfg.AuthRatePerSecond <= 0 || cfg.AuthRatePerSecond > 10000 {
		return Config{}, fmt.Errorf("SF_GO_AUTH_RATE_PER_SECOND must be greater than 0 and at most 10000")
	}
	shutdownSeconds, err := envInt("SF_GO_SHUTDOWN_TIMEOUT_SECONDS", 10)
	if err != nil || shutdownSeconds < 1 || shutdownSeconds > 120 {
		return Config{}, fmt.Errorf("SF_GO_SHUTDOWN_TIMEOUT_SECONDS must be from 1 to 120")
	}
	cfg.ShutdownTimeout = time.Duration(shutdownSeconds) * time.Second

	// Redis is an optional best-effort cache. Its connection string may contain
	// credentials, so callers must never include it in an error or log message.
	cfg.RedisURL = strings.TrimSpace(os.Getenv("SF_GO_REDIS_URL"))
	cfg.RedisTimeout = 100 * time.Millisecond
	cfg.RedisContentTTL = 30 * time.Second
	cfg.RedisMaxEntries = 1000
	if cfg.RedisURL != "" {
		redisTimeoutMS, err := envInt("SF_GO_REDIS_TIMEOUT_MS", 100)
		if err != nil || redisTimeoutMS < 10 || redisTimeoutMS > 5000 {
			return Config{}, fmt.Errorf("SF_GO_REDIS_TIMEOUT_MS must be from 10 to 5000")
		}
		cfg.RedisTimeout = time.Duration(redisTimeoutMS) * time.Millisecond
		redisTTLSeconds, err := envInt("SF_GO_REDIS_CONTENT_TTL_SECONDS", 30)
		if err != nil || redisTTLSeconds < 1 || redisTTLSeconds > 300 {
			return Config{}, fmt.Errorf("SF_GO_REDIS_CONTENT_TTL_SECONDS must be from 1 to 300")
		}
		cfg.RedisContentTTL = time.Duration(redisTTLSeconds) * time.Second
		cfg.RedisMaxEntries, err = envInt("SF_GO_REDIS_MAX_ENTRIES", 1000)
		if err != nil || cfg.RedisMaxEntries < 1 || cfg.RedisMaxEntries > 10000 {
			return Config{}, fmt.Errorf("SF_GO_REDIS_MAX_ENTRIES must be from 1 to 10000")
		}
	}
	return cfg, nil
}

func envString(name, fallback string) string {
	value, ok := os.LookupEnv(name)
	if !ok || value == "" {
		return fallback
	}
	return value
}

func envInt(name string, fallback int) (int, error) {
	value, ok := os.LookupEnv(name)
	if !ok || value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, err
	}
	return parsed, nil
}

func envFloat(name string, fallback float64) (float64, error) {
	value, ok := os.LookupEnv(name)
	if !ok || value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, err
	}
	return parsed, nil
}

func envBool(name string, fallback bool) (bool, error) {
	value, ok := os.LookupEnv(name)
	if !ok || value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", name)
	}
	return parsed, nil
}

func validateAddress(address string, allowWildcard bool) error {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("SF_GO_ADDRESS must be a host:port address")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("SF_GO_ADDRESS must include a port from 1 to 65535")
	}
	wildcard := host == "" || host == "*"
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		wildcard = true
	}
	if wildcard && !allowWildcard {
		return fmt.Errorf("SF_GO_ADDRESS cannot bind to a wildcard address unless SF_GO_ALLOW_WILDCARD_BIND=true")
	}
	if strings.TrimSpace(host) != host {
		return fmt.Errorf("SF_GO_ADDRESS host must not contain surrounding whitespace")
	}
	return nil
}

func validSchema(schema string) bool {
	if len(schema) < 1 || len(schema) > 63 || schema[0] < 'a' || schema[0] > 'z' {
		return false
	}
	for _, character := range schema[1:] {
		if !(character >= 'a' && character <= 'z') && !(character >= '0' && character <= '9') && character != '_' {
			return false
		}
	}
	return true
}
