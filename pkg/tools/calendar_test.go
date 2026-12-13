package tools

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestCalendarSolarLunarConversions(t *testing.T) {
	cases := []struct {
		solar      string
		lunarYear  int
		lunarMonth int
		lunarDay   int
		isLeap     bool
	}{
		{"2025-01-29", 2025, 1, 1, false},  // 2025 春节
		{"2025-07-25", 2025, 6, 1, true},   // 2025 闰六月初一
		{"2026-02-17", 2026, 1, 1, false},  // 2026 春节
		{"2026-12-13", 2026, 11, 5, false}, // 2026-12-13 丙午马年冬月初五
		{"2027-02-06", 2027, 1, 1, false},  // 2027 春节
		{"2028-01-26", 2028, 1, 1, false},  // 2028 春节
	}

	for _, tc := range cases {
		dt, err := parseSolarDate(tc.solar)
		if err != nil {
			t.Fatalf("parseSolarDate(%s): %v", tc.solar, err)
		}
		got, err := solarToLunar(dt)
		if err != nil {
			t.Fatalf("solarToLunar(%s): %v", tc.solar, err)
		}
		if got.Year != tc.lunarYear || got.Month != tc.lunarMonth || got.Day != tc.lunarDay || got.IsLeap != tc.isLeap {
			t.Fatalf("solarToLunar(%s) = (%d,%d,%d,leap=%v), want (%d,%d,%d,leap=%v)",
				tc.solar, got.Year, got.Month, got.Day, got.IsLeap,
				tc.lunarYear, tc.lunarMonth, tc.lunarDay, tc.isLeap)
		}

		back, err := lunarToSolar(tc.lunarYear, tc.lunarMonth, tc.lunarDay, tc.isLeap)
		if err != nil {
			t.Fatalf("lunarToSolar(%d,%d,%d,%v): %v", tc.lunarYear, tc.lunarMonth, tc.lunarDay, tc.isLeap, err)
		}
		if back.Format("2006-01-02") != tc.solar {
			t.Fatalf("lunarToSolar roundtrip = %s, want %s", back.Format("2006-01-02"), tc.solar)
		}
	}
}

func TestCalendarToolTodayAndHoliday(t *testing.T) {
	tool := &CalendarTool{
		nowFn: func() time.Time {
			return time.Date(2026, 12, 13, 8, 12, 53, 0, shanghaiLoc)
		},
	}

	res := tool.Execute(context.Background(), map[string]any{})
	if res.IsError {
		t.Fatalf("today failed: %s", res.ForLLM)
	}
	var todayPayload struct {
		Date             string        `json:"date"`
		Weekday          string        `json:"weekday"`
		UpcomingHolidays []HolidayInfo `json:"upcoming_holidays"`
	}
	if err := json.Unmarshal([]byte(res.ForLLM), &todayPayload); err != nil {
		t.Fatalf("unmarshal today: %v", err)
	}
	if todayPayload.Date != "2026-12-13" || todayPayload.Weekday != "周日" {
		t.Fatalf("unexpected today payload: %+v", todayPayload)
	}

	// Query "过年" alias from 2026-12-13 -> 2027-02-06 (55 days)
	hRes := tool.Execute(context.Background(), map[string]any{
		"action": "holiday",
		"name":   "过年",
	})
	if hRes.IsError {
		t.Fatalf("holiday lookup failed: %s", hRes.ForLLM)
	}
	var hPayload struct {
		Holiday HolidayInfo `json:"holiday"`
	}
	if err := json.Unmarshal([]byte(hRes.ForLLM), &hPayload); err != nil {
		t.Fatalf("unmarshal holiday: %v", err)
	}
	if hPayload.Holiday.Name != "春节" || hPayload.Holiday.Date != "2027-02-06" || hPayload.Holiday.DaysUntil != 55 {
		t.Fatalf("unexpected Spring Festival lookup: %+v", hPayload.Holiday)
	}

	// Diff check
	dRes := tool.Execute(context.Background(), map[string]any{
		"action":  "diff",
		"to_date": "2027-02-05",
	})
	if dRes.IsError {
		t.Fatalf("diff failed: %s", dRes.ForLLM)
	}
	var dPayload struct {
		Days int `json:"days"`
	}
	if err := json.Unmarshal([]byte(dRes.ForLLM), &dPayload); err != nil {
		t.Fatalf("unmarshal diff: %v", err)
	}
	if dPayload.Days != 54 {
		t.Fatalf("diff to 2027-02-05 = %d, want 54", dPayload.Days)
	}
}

func TestCalendarToolErrors(t *testing.T) {
	tool := NewCalendarTool()
	if res := tool.Execute(context.Background(), map[string]any{"action": "diff"}); !res.IsError {
		t.Fatalf("expected error for diff without to_date")
	}
	if res := tool.Execute(context.Background(), map[string]any{"action": "holiday", "name": "未知节"}); !res.IsError {
		t.Fatalf("expected error for unknown holiday")
	}
	if res := tool.Execute(context.Background(), map[string]any{"action": "convert", "lunar_year": 2026, "lunar_month": 1, "lunar_day": 1, "is_leap": true}); !res.IsError {
		t.Fatalf("expected error for non-existent leap month")
	}
}
