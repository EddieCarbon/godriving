package config

import (
	"testing"
	"time"
)

func TestLoadDefaultsAndRandomSecret(t *testing.T) {
	for _, k := range []string{
		"ADDR", "PUBLIC_URL", "DATABASE_URL", "REDIS_URL", "SESSION_SECRET",
		"SECURE_COOKIES", "SCAN_TICK_INTERVAL", "SLOT_STALE_AFTER",
		"NODE_RATE_LIMIT_PER_HOUR", "NODE_MIN_INTERVAL", "CLAIM_TTL", "MAX_CLAIMS_PER_SLOT",
	} {
		t.Setenv(k, "")
	}

	c1 := Load()
	c2 := Load()

	if c1.Addr != ":8080" || c1.PublicURL != "http://localhost:8080" {
		t.Fatalf("unexpected default addr/public_url: %+v", c1)
	}
	if c1.SecureCookies {
		t.Fatalf("expected SecureCookies=false by default")
	}
	if c1.ScanTickInterval != 5*time.Second || c1.SlotStaleAfter != 90*time.Second || c1.NodeMinInterval != 6*time.Minute || c1.ClaimTTL != 90*time.Second {
		t.Fatalf("unexpected default durations: %+v", c1)
	}
	if c1.NodeRateLimitPerHour != 8 || c1.MaxClaimsPerSlotWindow != 5 {
		t.Fatalf("unexpected default ints: %+v", c1)
	}
	if len(c1.SessionSecret) < 32 || c1.SessionSecret == c2.SessionSecret {
		t.Fatalf("expected unique generated random SessionSecret")
	}
}

func TestLoadOverridesAndInvalidFallbacks(t *testing.T) {
	t.Setenv("ADDR", ":9090")
	t.Setenv("PUBLIC_URL", "https://godriving.pl")
	t.Setenv("DATABASE_URL", "postgres://custom/db")
	t.Setenv("REDIS_URL", "redis://custom:6379/1")
	t.Setenv("SESSION_SECRET", "fixed-secret-value")
	t.Setenv("SECURE_COOKIES", "true")
	t.Setenv("SCAN_TICK_INTERVAL", "12s")
	t.Setenv("NODE_RATE_LIMIT_PER_HOUR", "6")
	t.Setenv("CLAIM_TTL", "not-a-duration")
	t.Setenv("MAX_CLAIMS_PER_SLOT", "not-an-int")

	cfg := Load()
	if cfg.Addr != ":9090" || cfg.PublicURL != "https://godriving.pl" {
		t.Fatalf("unexpected overridden addr/public_url: %+v", cfg)
	}
	if cfg.DatabaseURL != "postgres://custom/db" || cfg.RedisURL != "redis://custom:6379/1" {
		t.Fatalf("unexpected overridden db/redis urls: %+v", cfg)
	}
	if cfg.SessionSecret != "fixed-secret-value" {
		t.Fatalf("expected fixed secret, got %q", cfg.SessionSecret)
	}
	if !cfg.SecureCookies {
		t.Fatalf("expected SecureCookies=true")
	}
	if cfg.ScanTickInterval != 12*time.Second || cfg.NodeRateLimitPerHour != 6 {
		t.Fatalf("unexpected overridden scan/rate settings: %+v", cfg)
	}
	// Invalid values must cleanly fall back to defaults.
	if cfg.ClaimTTL != 90*time.Second || cfg.MaxClaimsPerSlotWindow != 5 {
		t.Fatalf("expected fallback defaults on invalid env values, got %+v", cfg)
	}

	t.Setenv("SECURE_COOKIES", "not-a-bool")
	if Load().SecureCookies {
		t.Fatalf("expected invalid bool to fall back to false")
	}
}
