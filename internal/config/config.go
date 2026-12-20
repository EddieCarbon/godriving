package config

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"strconv"
	"time"
)

type Config struct {
	Addr                   string
	PublicURL              string
	DatabaseURL            string
	RedisURL               string
	SessionSecret          string
	SecureCookies          bool
	ScanTickInterval       time.Duration
	SlotStaleAfter         time.Duration
	NodeRateLimitPerHour   int
	NodeMinInterval        time.Duration
	ClaimTTL               time.Duration
	MaxClaimsPerSlotWindow int
}

func Load() Config {
	secret := os.Getenv("SESSION_SECRET")
	if secret == "" {
		buf := make([]byte, 32)
		_, _ = rand.Read(buf)
		secret = hex.EncodeToString(buf)
	}

	return Config{
		Addr:                   envOr("ADDR", ":8080"),
		PublicURL:              envOr("PUBLIC_URL", "http://localhost:8080"),
		DatabaseURL:            envOr("DATABASE_URL", "postgres://godriving:godriving@localhost:5432/godriving?sslmode=disable"),
		RedisURL:               envOr("REDIS_URL", "redis://localhost:6379/0"),
		SessionSecret:          secret,
		SecureCookies:          envBool("SECURE_COOKIES", false),
		ScanTickInterval:       envDuration("SCAN_TICK_INTERVAL", 5*time.Second),
		SlotStaleAfter:         envDuration("SLOT_STALE_AFTER", 90*time.Second),
		NodeRateLimitPerHour:   envInt("NODE_RATE_LIMIT_PER_HOUR", 8), // Safe margin under info-kierowca's 10/h limit
		NodeMinInterval:        envDuration("NODE_MIN_INTERVAL", 6*time.Minute),
		ClaimTTL:               envDuration("CLAIM_TTL", 90*time.Second),
		MaxClaimsPerSlotWindow: envInt("MAX_CLAIMS_PER_SLOT", 5),
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}
