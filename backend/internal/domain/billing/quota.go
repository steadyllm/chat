package billing

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// QuotaPolicy contains additional hard admission limits for a subscription.
// Zero weekly/hourly limits disable those windows. MonthlyHardLimit disables
// the legacy paid-balance fallback for the monthly credit.
type QuotaPolicy struct {
	WeeklyLimitNanousd int64
	WeeklyWindowMode   string
	HourlyLimitNanousd int64
	WindowHours        int
	HourlyWindowMode   string
	MonthlyHardLimit   bool
}

func (p QuotaPolicy) Normalize() (QuotaPolicy, error) {
	if p.WeeklyLimitNanousd < 0 || p.HourlyLimitNanousd < 0 {
		return QuotaPolicy{}, errors.New("negative quota")
	}
	if p.WeeklyWindowMode == "" {
		p.WeeklyWindowMode = "calendar"
	}
	if p.HourlyWindowMode == "" {
		p.HourlyWindowMode = "rolling"
	}
	if p.WindowHours == 0 {
		p.WindowHours = 5
	}
	if (p.WeeklyWindowMode != "calendar" && p.WeeklyWindowMode != "rolling") ||
		(p.HourlyWindowMode != "rolling" && p.HourlyWindowMode != "first_use") ||
		p.WindowHours < 1 || p.WindowHours > 168 {
		return QuotaPolicy{}, errors.New("invalid quota window")
	}
	return p, nil
}

func (p QuotaPolicy) Enabled() bool {
	return p.MonthlyHardLimit || p.WeeklyLimitNanousd > 0 || p.HourlyLimitNanousd > 0
}

func (p QuotaPolicy) Encode() (string, error) {
	p, err := p.Normalize()
	if err != nil {
		return "", err
	}
	if !p.Enabled() {
		return "", nil
	}
	raw, err := json.Marshal(p)
	return string(raw), err
}

func DecodeQuotaPolicy(raw string) (QuotaPolicy, error) {
	var p QuotaPolicy
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			return p, err
		}
	}
	return p.Normalize()
}

type QuotaWindow struct {
	Kind            string
	Mode            string
	StartAt         time.Time
	EndAt           time.Time
	LimitNanousd    int64
	UsedNanousd     int64
	ReservedNanousd int64
	NextRestoreAt   *time.Time
	WindowHours     int
}

// Windows uses the server calendar timezone, matching existing monthBounds.
// A first-use hour window is anchored only when admission succeeds. For an
// inactive anchor, the returned prospective window begins at now.
func (p QuotaPolicy) Windows(now time.Time, anchor *time.Time) []QuotaWindow {
	var windows []QuotaWindow
	if p.WeeklyLimitNanousd > 0 {
		start, end := now.Add(-7*24*time.Hour), now
		if p.WeeklyWindowMode == "calendar" {
			y, m, d := now.Date()
			midnight := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
			start = midnight.AddDate(0, 0, -((int(now.Weekday()) + 6) % 7))
			end = start.AddDate(0, 0, 7)
		}
		windows = append(windows, QuotaWindow{Kind: "week", Mode: p.WeeklyWindowMode, StartAt: start, EndAt: end, LimitNanousd: p.WeeklyLimitNanousd, WindowHours: 168})
	}
	if p.HourlyLimitNanousd > 0 {
		duration := time.Duration(p.WindowHours) * time.Hour
		start, end := now.Add(-duration), now
		if p.HourlyWindowMode == "first_use" {
			start = now
			if anchor != nil && !anchor.After(now) && now.Before(anchor.Add(duration)) {
				start = *anchor
			}
			end = start.Add(duration)
		}
		windows = append(windows, QuotaWindow{Kind: "hour", Mode: p.HourlyWindowMode, StartAt: start, EndAt: end, LimitNanousd: p.HourlyLimitNanousd, WindowHours: p.WindowHours})
	}
	return windows
}
