package engine

import (
	"fmt"
	"slices"
	"time"

	"github.com/jakubtomiczek/godriving/internal/domain"
)

var warsawLoc = loadWarsawLocation()

func loadWarsawLocation() *time.Location {
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		return time.FixedZone("CET", 3600)
	}
	return loc
}

// ParsePortalDateTime parses ISO-8601 timestamps returned by info-kierowca.pl
// (both timezone-naive like "2026-12-22T08:30:00" and full RFC3339).
func ParsePortalDateTime(raw string) (time.Time, error) {
	layouts := []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if layout == time.RFC3339 {
			if t, err := time.Parse(layout, raw); err == nil {
				return t.In(warsawLoc), nil
			}
			continue
		}
		if t, err := time.ParseInLocation(layout, raw, warsawLoc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized portal datetime %q", raw)
}

// MatchesRule returns true if an observed slot satisfies every criterion of a WatchRule.
func MatchesRule(slot domain.Slot, rule domain.WatchRule) bool {
	if !rule.Active {
		return false
	}
	if slot.Places <= 0 {
		return false
	}
	if slot.Category != rule.Category {
		return false
	}
	if !slices.Contains(rule.OrganizationIDs, slot.OrganizationID) {
		return false
	}
	if !slices.Contains(rule.ExamTypes, slot.ExamType) {
		return false
	}
	if rule.StartDate != "" && slot.DateStr < rule.StartDate {
		return false
	}
	if rule.EndDate != "" && slot.DateStr > rule.EndDate {
		return false
	}
	hour := slot.DateTime.In(warsawLoc).Hour()
	if hour < rule.EarliestHour || hour >= rule.LatestHour {
		return false
	}
	return true
}

// MinPortalStartDate mirrors info-kierowca.pl's minimum searchable startDate (today + 2 days).
func MinPortalStartDate(now time.Time) string {
	return now.In(warsawLoc).AddDate(0, 0, 2).Format("2006-01-02")
}
