package catalog

import (
	"strings"
	"testing"
)

func TestLoadAndLookups(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cat.Centers) < 90 {
		t.Fatalf("expected >= 90 WORD centers, got %d", len(cat.Centers))
	}
	if len(cat.Categories) < 15 {
		t.Fatalf("expected >= 15 categories, got %d", len(cat.Categories))
	}

	// Centers must be sorted case-insensitively and trimmed.
	for i := 1; i < len(cat.Centers); i++ {
		prev := strings.ToLower(cat.Centers[i-1].Name)
		curr := strings.ToLower(cat.Centers[i].Name)
		if prev > curr {
			t.Fatalf("centers not sorted at index %d: %q > %q", i, prev, curr)
		}
		if cat.Centers[i].Name != strings.TrimSpace(cat.Centers[i].Name) {
			t.Fatalf("center name not trimmed: %q", cat.Centers[i].Name)
		}
	}

	// Known center lookup (id 3 = DORD Wrocław).
	if !cat.ValidCenter(3) {
		t.Fatalf("expected center 3 to be valid")
	}
	if name := cat.CenterName(3); !strings.Contains(name, "Wrocław") {
		t.Fatalf("expected Wrocław for center 3, got %q", name)
	}

	// Unknown center fallback.
	if cat.ValidCenter(999999) {
		t.Fatalf("expected center 999999 to be invalid")
	}
	if got := cat.CenterName(999999); got != "WORD #999999" {
		t.Fatalf("CenterName(999999) = %q, want WORD #999999", got)
	}

	// Categories.
	if !cat.ValidCategory("B") || !cat.ValidCategory("A") {
		t.Fatalf("expected B and A to be valid categories")
	}
	if cat.ValidCategory("ZZ") {
		t.Fatalf("expected ZZ to be invalid category")
	}

	// AllCenterIDs returns an independent slice.
	ids1 := cat.AllCenterIDs()
	ids2 := cat.AllCenterIDs()
	if len(ids1) != len(cat.Centers) {
		t.Fatalf("AllCenterIDs len=%d, want %d", len(ids1), len(cat.Centers))
	}
	ids1[0] = -1
	if ids2[0] == -1 {
		t.Fatalf("expected AllCenterIDs to return a fresh copy")
	}
}
