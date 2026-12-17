package service

import (
	"strings"
	"testing"
	"time"
)

// A policy linked from a commission bill can legitimately have no next due date and no payment
// mode: the bill prints neither. Marking a premium paid on such a policy has to say so, because the
// alternative — counting forward from a zero date — would silently schedule the client's next
// premium in the year 2 and then report it as decades overdue.
func TestNextPremiumDueDateRefusesABlankSchedule(t *testing.T) {
	cases := []struct {
		name    string
		current time.Time
		mode    string
		wants   string
	}{
		{"no due date at all", time.Time{}, "Yearly", "no next due date"},
		{"no due date and no mode", time.Time{}, "", "no next due date"},
		{"due date but no mode", day(2026, 6, 28), "", "payment mode"},
		{"due date but an unreadable mode", day(2026, 6, 28), "Fortnightly", "payment mode"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := nextPremiumDueDate(tc.current, tc.mode, time.Time{})
			if err == nil {
				t.Fatalf("expected a refusal, got %s", got.Format("02 Jan 2006"))
			}
			if !strings.Contains(err.Error(), tc.wants) {
				t.Errorf("message %q does not mention %q — the agent has to be told what to fix", err, tc.wants)
			}
			if !got.IsZero() {
				t.Errorf("a refused advance must return no date, got %s", got)
			}
		})
	}
}

// The ordinary path, and the month-length edge the clamp exists for.
func TestNextPremiumDueDateAdvancesByMode(t *testing.T) {
	cases := []struct {
		name    string
		current time.Time
		mode    string
		anchor  time.Time
		want    time.Time
	}{
		{"yearly", day(2026, 6, 28), "Yearly", day(2009, 6, 28), day(2027, 6, 28)},
		{"half-yearly", day(2026, 6, 28), "Half-Yearly", day(2009, 6, 28), day(2026, 12, 28)},
		{"quarterly", day(2026, 8, 27), "Quarterly", day(2024, 11, 27), day(2026, 11, 27)},
		{"monthly", day(2026, 1, 31), "Monthly", day(2026, 1, 31), day(2026, 2, 28)},
		// The schedule keeps the commencement day even after a short month pulled it back.
		{"recovers the anchor day", day(2026, 2, 28), "Monthly", day(2026, 1, 31), day(2026, 3, 31)},
		// With no commencement on file the current date's own day is followed instead.
		{"no anchor", day(2026, 3, 15), "Quarterly", time.Time{}, day(2026, 6, 15)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := nextPremiumDueDate(tc.current, tc.mode, tc.anchor)
			if err != nil {
				t.Fatalf("advance: %v", err)
			}
			if !got.Equal(tc.want) {
				t.Errorf("= %s, want %s", got.Format("02 Jan 2006"), tc.want.Format("02 Jan 2006"))
			}
		})
	}
}
