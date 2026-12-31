package config

import (
	"cmp"
	"crypto/rand"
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
	secret := cmp.Or(os.Getenv("SESSION_SECRET"), rand.Text()+rand.Text())

	return Config{
		Addr:                   cmp.Or(os.Getenv("ADDR"), ":8080"),
		PublicURL:              cmp.Or(os.Getenv("PUBLIC_URL"), "http://localhost:8080"),
		DatabaseURL:            cmp.Or(os.Getenv("DATABASE_URL"), "postgres://godriving:godriving@localhost:5432/godriving?sslmode=disable"),
		RedisURL:               cmp.Or(os.Getenv("REDIS_URL"), "redis://localhost:6379/0"),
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
