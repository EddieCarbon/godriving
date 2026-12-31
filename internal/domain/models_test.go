package domain

import (
	"testing"
	"time"
)

func TestExamTypeLabelPL(t *testing.T) {
	if got := ExamTypeTheoretical.LabelPL(); got != "Teoretyczny" {
		t.Fatalf("Theoretical LabelPL = %q", got)
	}
	if got := ExamTypePractice.LabelPL(); got != "Praktyczny" {
		t.Fatalf("Practice LabelPL = %q", got)
	}
	if got := ExamType("Combined").LabelPL(); got != "Combined" {
		t.Fatalf("unknown ExamType LabelPL = %q", got)
	}
}

func TestSlotKeyIgnoresPlaces(t *testing.T) {
	dt := time.Date(2026, 12, 22, 9, 30, 0, 0, time.UTC)
	s1 := Slot{
		OrganizationID: 3,
		Category:       "B",
		ExamType:       ExamTypePractice,
		DateTime:       dt,
		Places:         3,
	}
	s2 := s1
	s2.Places = 1

	if s1.Key() != s2.Key() {
		t.Fatalf("expected Slot.Key to ignore Places: %q vs %q", s1.Key(), s2.Key())
	}
	want := "3:B:Practice:2026-12-22T09:30"
	if s1.Key() != want {
		t.Fatalf("Slot.Key() = %q, want %q", s1.Key(), want)
	}

	s3 := s1
	s3.OrganizationID = 21
	if s1.Key() == s3.Key() {
		t.Fatalf("expected different org to produce different Slot.Key")
	}
}
