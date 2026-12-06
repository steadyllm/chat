package billing

import (
	"testing"
	"time"
)

func TestQuotaWindowBounds(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	p, err := (QuotaPolicy{WeeklyLimitNanousd: 100, HourlyLimitNanousd: 20, WindowHours: 5}).Normalize()
	if err != nil {
		t.Fatal(err)
	}
	ws := p.Windows(now, nil)
	if len(ws) != 2 || !ws[0].StartAt.Equal(time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)) || !ws[0].EndAt.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("wrong week %#v", ws)
	}
	if !ws[1].StartAt.Equal(now.Add(-5 * time.Hour)) {
		t.Fatalf("wrong rolling hours %#v", ws[1])
	}
	p.HourlyWindowMode = "first_use"
	anchor := now.Add(-2 * time.Hour)
	ws = p.Windows(now, &anchor)
	if !ws[1].StartAt.Equal(anchor) || !ws[1].EndAt.Equal(anchor.Add(5*time.Hour)) {
		t.Fatal(ws)
	}
	ws = p.Windows(anchor.Add(5*time.Hour), &anchor)
	if !ws[1].StartAt.Equal(anchor.Add(5 * time.Hour)) {
		t.Fatal(ws)
	}
	if _, err := (QuotaPolicy{WindowHours: 169}).Normalize(); err == nil {
		t.Fatal("invalid hours accepted")
	}
	if _, err := (QuotaPolicy{WeeklyLimitNanousd: -1}).Normalize(); err == nil {
		t.Fatal("negative quota accepted")
	}
}
