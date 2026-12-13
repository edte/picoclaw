package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

const CalendarToolName = "calendar"

// lunarInfo encodes Chinese lunar calendar data for years 1900..2100.
// Bit layout per uint32:
//   bits 0..3   : leap month (1..12, 0 if none)
//   bits 4..15  : month days bitmask for months 1..12 (bit 15 is month 1; 1=30d, 0=29d)
//   bit 16      : leap month days (1=30d, 0=29d)
var lunarInfo = [201]uint32{
	0x04bd8, 0x04ae0, 0x0a570, 0x054d5, 0x0d260, 0x0d950, 0x16554, 0x056a0, 0x09ad0, 0x055d2, // 1900-1909
	0x04ae0, 0x0a5b6, 0x0a4d0, 0x0d250, 0x1d255, 0x0b540, 0x0d6a0, 0x0ada2, 0x095b0, 0x14977, // 1910-1919
	0x04970, 0x0a4b0, 0x0b4b5, 0x06a50, 0x06d40, 0x1ab54, 0x02b60, 0x09570, 0x052f2, 0x04970, // 1920-1929
	0x06566, 0x0d4a0, 0x0ea50, 0x06e95, 0x05ad0, 0x02b60, 0x186e3, 0x092e0, 0x1c8d7, 0x0c950, // 1930-1939
	0x0d4a0, 0x1d8a6, 0x0b550, 0x056a0, 0x1a5b4, 0x025d0, 0x092d0, 0x0d2b2, 0x0a950, 0x0b557, // 1940-1949
	0x06ca0, 0x0b550, 0x15355, 0x04da0, 0x0a5b0, 0x14573, 0x052b0, 0x0a9a8, 0x0e950, 0x06aa0, // 1950-1959
	0x0aea6, 0x0ab50, 0x04b60, 0x0aae4, 0x0a570, 0x05260, 0x0f263, 0x0d950, 0x05b57, 0x056a0, // 1960-1969
	0x096d0, 0x04dd5, 0x04ad0, 0x0a4d0, 0x0d4d4, 0x0d250, 0x0d558, 0x0b540, 0x0b6a0, 0x195a6, // 1970-1979
	0x095b0, 0x049b0, 0x0a974, 0x0a4b0, 0x0b27a, 0x06a50, 0x06d40, 0x0af46, 0x0ab60, 0x09570, // 1980-1989
	0x04af5, 0x04970, 0x064b0, 0x074a3, 0x0ea50, 0x06b58, 0x05ac0, 0x0ab60, 0x096d5, 0x092e0, // 1990-1999
	0x0c960, 0x0d954, 0x0d4a0, 0x0da50, 0x07552, 0x056a0, 0x0abb7, 0x025d0, 0x092d0, 0x0cab5, // 2000-2009
	0x0a950, 0x0b4a0, 0x0baa4, 0x0ad50, 0x055d9, 0x04ba0, 0x0a5b0, 0x15176, 0x052b0, 0x0a930, // 2010-2019
	0x07954, 0x06aa0, 0x0ad50, 0x05b52, 0x04b60, 0x0a6e6, 0x0a4e0, 0x0d260, 0x0ea65, 0x0d530, // 2020-2029
	0x05aa0, 0x076a3, 0x096d0, 0x04afb, 0x04ad0, 0x0a4d0, 0x1d0b6, 0x0d250, 0x0d520, 0x0dd45, // 2030-2039
	0x0b5a0, 0x056d0, 0x055b2, 0x049b0, 0x0a577, 0x0a4b0, 0x0aa50, 0x1b255, 0x06d20, 0x0ada0, // 2040-2049
	0x14b63, 0x09370, 0x049f8, 0x04970, 0x064b0, 0x168a6, 0x0ea50, 0x06b20, 0x1a6c4, 0x0aae0, // 2050-2059
	0x092e0, 0x0d2e3, 0x0c960, 0x0d557, 0x0d4a0, 0x0da50, 0x05d55, 0x056a0, 0x0a6d0, 0x055d4, // 2060-2069
	0x052d0, 0x0a9b8, 0x0a950, 0x0b4a0, 0x0b6a6, 0x0ad50, 0x055a0, 0x0aba4, 0x0a5b0, 0x052b0, // 2070-2079
	0x0b273, 0x06930, 0x07337, 0x06aa0, 0x0ad50, 0x14b55, 0x04b60, 0x0a570, 0x054e4, 0x0d160, // 2080-2089
	0x0e968, 0x0d520, 0x0daa0, 0x16aa6, 0x056d0, 0x04ae0, 0x0a9d4, 0x0a2d0, 0x0d150, 0x0f252, // 2090-2099
	0x0d520, // 2100
}

var (
	heavenlyStems   = []string{"甲", "乙", "丙", "丁", "戊", "己", "庚", "辛", "壬", "癸"}
	earthlyBranches = []string{"子", "丑", "寅", "卯", "辰", "巳", "午", "未", "申", "酉", "戌", "亥"}
	zodiacAnimals   = []string{"鼠", "牛", "虎", "兔", "龙", "蛇", "马", "羊", "猴", "鸡", "狗", "猪"}
	lunarMonthNames = []string{"", "正", "二", "三", "四", "五", "六", "七", "八", "九", "十", "冬", "腊"}
	lunarDayTen     = []string{"初", "十", "廿", "三"}
	lunarDayOne     = []string{"日", "一", "二", "三", "四", "五", "六", "七", "八", "九", "十"}
	weekdayCN       = []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
	shanghaiLoc     = func() *time.Location {
		loc, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			return time.FixedZone("CST", 8*3600)
		}
		return loc
	}()
	lunarBaseDate = time.Date(1900, 1, 31, 0, 0, 0, 0, shanghaiLoc)
)

// LunarDate represents a Chinese lunar calendar date.
type LunarDate struct {
	Year      int    `json:"year"`
	Month     int    `json:"month"`
	Day       int    `json:"day"`
	IsLeap    bool   `json:"is_leap"`
	Ganzhi    string `json:"ganzhi"`
	Zodiac    string `json:"zodiac"`
	MonthText string `json:"month_text"`
	DayText   string `json:"day_text"`
	Text      string `json:"text"`
}

// HolidayInfo represents an upcoming or queried holiday.
type HolidayInfo struct {
	Name      string `json:"name"`
	Date      string `json:"date"`
	Weekday   string `json:"weekday"`
	DaysUntil int    `json:"days_until"`
	Type      string `json:"type"`
}

// CalendarTool provides offline date, Chinese lunar calendar, and holiday calculations.
type CalendarTool struct {
	nowFn func() time.Time
}

// NewCalendarTool creates a CalendarTool using Asia/Shanghai local time.
func NewCalendarTool() *CalendarTool {
	return &CalendarTool{
		nowFn: func() time.Time { return time.Now().In(shanghaiLoc) },
	}
}

func (t *CalendarTool) Name() string {
	return CalendarToolName
}

func (t *CalendarTool) Description() string {
	return "Offline Chinese calendar, lunar date, and holiday countdown tool. Use this for current date/time, solar<->lunar conversion, days between dates, or checking upcoming holidays (春节/除夕/元旦/清明/端午/中秋/国庆 etc.)."
}

func (t *CalendarTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"today", "convert", "diff", "holiday"},
				"description": "Operation: 'today' (default, date/lunar/upcoming holidays), 'convert' (solar<->lunar), 'diff' (days between from_date and to_date), or 'holiday' (lookup a specific holiday).",
			},
			"date": map[string]any{
				"type":        "string",
				"description": "Solar date in YYYY-MM-DD format (optional for 'today'/'convert').",
			},
			"lunar_year": map[string]any{
				"type":        "integer",
				"description": "Lunar year (1900-2100) for lunar->solar conversion.",
			},
			"lunar_month": map[string]any{
				"type":        "integer",
				"description": "Lunar month (1-12) for lunar->solar conversion.",
			},
			"lunar_day": map[string]any{
				"type":        "integer",
				"description": "Lunar day (1-30) for lunar->solar conversion.",
			},
			"is_leap": map[string]any{
				"type":        "boolean",
				"description": "Whether the lunar month is a leap month (default false).",
			},
			"from_date": map[string]any{
				"type":        "string",
				"description": "Start date YYYY-MM-DD for 'diff' (defaults to today).",
			},
			"to_date": map[string]any{
				"type":        "string",
				"description": "Target date YYYY-MM-DD for 'diff'.",
			},
			"name": map[string]any{
				"type":        "string",
				"description": "Holiday name for 'holiday' action, e.g. '春节', '过年', '除夕', '中秋', '国庆', '端午', '清明', '元旦'.",
			},
			"year": map[string]any{
				"type":        "integer",
				"description": "Optional solar year for 'holiday' lookup (defaults to next upcoming occurrence).",
			},
		},
	}
}

func (t *CalendarTool) Execute(_ context.Context, args map[string]any) *ToolResult {
	action := strings.ToLower(strings.TrimSpace(stringArg(args, "action")))
	if action == "" {
		action = "today"
	}

	now := t.nowFn().In(shanghaiLoc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, shanghaiLoc)

	switch action {
	case "today":
		target := today
		if rawDate := strings.TrimSpace(stringArg(args, "date")); rawDate != "" {
			parsed, err := parseSolarDate(rawDate)
			if err != nil {
				return ErrorResult(err.Error())
			}
			target = parsed
		}
		lunar, err := solarToLunar(target)
		if err != nil {
			return ErrorResult(err.Error())
		}
		upcoming := upcomingHolidays(target, 366)
		var todayHolidays []string
		for _, h := range upcoming {
			if h.DaysUntil == 0 {
				todayHolidays = append(todayHolidays, h.Name)
			}
		}
		payload := map[string]any{
			"date":              target.Format("2006-01-02"),
			"time":              now.Format("15:04:05"),
			"timezone":          "Asia/Shanghai",
			"weekday":           weekdayCN[target.Weekday()],
			"lunar":             lunar,
			"today_holidays":    todayHolidays,
			"upcoming_holidays": upcoming,
		}
		return marshalCalendarJSON(payload)

	case "convert":
		if ly, ok := calendarIntArg(args, "lunar_year"); ok {
			lm, okM := calendarIntArg(args, "lunar_month")
			ld, okD := calendarIntArg(args, "lunar_day")
			if !okM || !okD {
				return ErrorResult("lunar_month and lunar_day are required when lunar_year is provided")
			}
			isLeap, _ := args["is_leap"].(bool)
			solar, err := lunarToSolar(ly, lm, ld, isLeap)
			if err != nil {
				return ErrorResult(err.Error())
			}
			lunar, _ := solarToLunar(solar)
			return marshalCalendarJSON(map[string]any{
				"date":    solar.Format("2006-01-02"),
				"weekday": weekdayCN[solar.Weekday()],
				"lunar":   lunar,
			})
		}

		target := today
		if rawDate := strings.TrimSpace(stringArg(args, "date")); rawDate != "" {
			parsed, err := parseSolarDate(rawDate)
			if err != nil {
				return ErrorResult(err.Error())
			}
			target = parsed
		}
		lunar, err := solarToLunar(target)
		if err != nil {
			return ErrorResult(err.Error())
		}
		return marshalCalendarJSON(map[string]any{
			"date":    target.Format("2006-01-02"),
			"weekday": weekdayCN[target.Weekday()],
			"lunar":   lunar,
		})

	case "diff":
		from := today
		if rawFrom := strings.TrimSpace(stringArg(args, "from_date")); rawFrom != "" {
			parsed, err := parseSolarDate(rawFrom)
			if err != nil {
				return ErrorResult(err.Error())
			}
			from = parsed
		}
		rawTo := strings.TrimSpace(stringArg(args, "to_date"))
		if rawTo == "" {
			return ErrorResult("to_date is required for action 'diff'")
		}
		to, err := parseSolarDate(rawTo)
		if err != nil {
			return ErrorResult(err.Error())
		}
		days := int(to.Sub(from).Hours() / 24)
		return marshalCalendarJSON(map[string]any{
			"from_date": from.Format("2006-01-02"),
			"to_date":   to.Format("2006-01-02"),
			"days":      days,
		})

	case "holiday":
		name := strings.TrimSpace(stringArg(args, "name"))
		if name == "" {
			return marshalCalendarJSON(map[string]any{
				"from_date":         today.Format("2006-01-02"),
				"upcoming_holidays": upcomingHolidays(today, 366),
			})
		}
		canonical := normalizeHolidayName(name)
		year, hasYear := calendarIntArg(args, "year")
		var matches []HolidayInfo
		if hasYear {
			for _, h := range holidaysForSolarYear(year, today) {
				if h.Name == canonical {
					matches = append(matches, h)
				}
			}
		} else {
			for _, h := range upcomingHolidays(today, 400) {
				if h.Name == canonical {
					matches = append(matches, h)
				}
			}
		}
		if len(matches) == 0 {
			return ErrorResult(fmt.Sprintf("unsupported holiday name %q; supported: 元旦, 除夕, 春节, 元宵节, 清明节, 劳动节, 端午节, 七夕, 中秋节, 重阳节, 国庆节, 腊八节, 小年", name))
		}
		return marshalCalendarJSON(map[string]any{
			"from_date": today.Format("2006-01-02"),
			"holiday":   matches[0],
		})

	default:
		return ErrorResult(fmt.Sprintf("unknown action %q; expected today, convert, diff, or holiday", action))
	}
}

func marshalCalendarJSON(v any) *ToolResult {
	b, err := json.Marshal(v)
	if err != nil {
		return ErrorResult(fmt.Sprintf("failed to marshal calendar result: %v", err))
	}
	return NewToolResult(string(b))
}

func parseSolarDate(s string) (time.Time, error) {
	t, err := time.ParseInLocation("2006-01-02", s, shanghaiLoc)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date %q: expected YYYY-MM-DD", s)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, shanghaiLoc), nil
}

func calendarIntArg(args map[string]any, key string) (int, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}

func lunarYearDays(year int) int {
	sum := 348
	info := lunarInfo[year-1900]
	for i := uint32(0x8000); i > 0x8; i >>= 1 {
		if info&i != 0 {
			sum++
		}
	}
	return sum + leapDays(year)
}

func leapMonth(year int) int {
	return int(lunarInfo[year-1900] & 0xf)
}

func leapDays(year int) int {
	if leapMonth(year) == 0 {
		return 0
	}
	if lunarInfo[year-1900]&0x10000 != 0 {
		return 30
	}
	return 29
}

func monthDays(year, month int) int {
	if lunarInfo[year-1900]&(0x10000>>uint(month)) != 0 {
		return 30
	}
	return 29
}

func solarToLunar(date time.Time) (LunarDate, error) {
	d := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, shanghaiLoc)
	offset := int(d.Sub(lunarBaseDate).Hours() / 24)
	if offset < 0 {
		return LunarDate{}, fmt.Errorf("date %s is before 1900-01-31", d.Format("2006-01-02"))
	}

	year := 1900
	for year <= 2100 {
		daysInYear := lunarYearDays(year)
		if offset < daysInYear {
			break
		}
		offset -= daysInYear
		year++
	}
	if year > 2100 {
		return LunarDate{}, fmt.Errorf("date %s is beyond supported range (2100)", d.Format("2006-01-02"))
	}

	leap := leapMonth(year)
	isLeap := false
	month := 1
	for month <= 12 {
		var daysInMonth int
		if leap > 0 && month == leap+1 && !isLeap {
			month--
			isLeap = true
			daysInMonth = leapDays(year)
		} else {
			daysInMonth = monthDays(year, month)
		}
		if offset < daysInMonth {
			break
		}
		offset -= daysInMonth
		if isLeap && month == leap {
			isLeap = false
		}
		month++
	}
	day := offset + 1

	gzIdx := (year - 4) % 60
	if gzIdx < 0 {
		gzIdx += 60
	}
	ganzhi := heavenlyStems[gzIdx%10] + earthlyBranches[gzIdx%12]
	zodiac := zodiacAnimals[(year-4)%12]
	monthPrefix := ""
	if isLeap {
		monthPrefix = "闰"
	}
	monthText := monthPrefix + lunarMonthNames[month] + "月"
	dayText := formatLunarDay(day)

	return LunarDate{
		Year:      year,
		Month:     month,
		Day:       day,
		IsLeap:    isLeap,
		Ganzhi:    ganzhi,
		Zodiac:    zodiac,
		MonthText: monthText,
		DayText:   dayText,
		Text:      fmt.Sprintf("%s%s年%s%s", ganzhi, zodiac, monthText, dayText),
	}, nil
}

func lunarToSolar(year, month, day int, isLeap bool) (time.Time, error) {
	if year < 1900 || year > 2100 {
		return time.Time{}, fmt.Errorf("lunar_year %d out of supported range 1900..2100", year)
	}
	if month < 1 || month > 12 {
		return time.Time{}, fmt.Errorf("lunar_month %d must be 1..12", month)
	}
	if isLeap && leapMonth(year) != month {
		return time.Time{}, fmt.Errorf("lunar year %d does not have leap month %d", year, month)
	}
	maxDay := monthDays(year, month)
	if isLeap {
		maxDay = leapDays(year)
	}
	if day < 1 || day > maxDay {
		return time.Time{}, fmt.Errorf("lunar_day %d out of range 1..%d", day, maxDay)
	}

	offset := 0
	for y := 1900; y < year; y++ {
		offset += lunarYearDays(y)
	}
	leap := leapMonth(year)
	for m := 1; m < month; m++ {
		offset += monthDays(year, m)
		if leap == m {
			offset += leapDays(year)
		}
	}
	if isLeap {
		offset += monthDays(year, month)
	}
	offset += day - 1
	return lunarBaseDate.AddDate(0, 0, offset), nil
}

func formatLunarDay(day int) string {
	switch day {
	case 10:
		return "初十"
	case 20:
		return "二十"
	case 30:
		return "三十"
	default:
		return lunarDayTen[day/10] + lunarDayOne[day%10]
	}
}

// qingmingDay returns the solar day of April for Qingming (valid for 1900..2099).
func qingmingDay(year int) int {
	if year == 2008 || year == 2012 || year == 2016 {
		return 4
	}
	y := year % 100
	var c float64
	if year >= 2000 {
		c = 4.81
	} else {
		c = 5.59
	}
	return int(float64(y)*0.2422+c) - y/4
}

func normalizeHolidayName(raw string) string {
	s := strings.TrimSpace(raw)
	switch {
	case strings.Contains(s, "春节"), strings.Contains(s, "过年"), strings.Contains(s, "大年初一"), strings.Contains(s, "新年"):
		return "春节"
	case strings.Contains(s, "除夕"), strings.Contains(s, "年三十"):
		return "除夕"
	case strings.Contains(s, "元旦"):
		return "元旦"
	case strings.Contains(s, "元宵"):
		return "元宵节"
	case strings.Contains(s, "清明"):
		return "清明节"
	case strings.Contains(s, "劳动"), strings.Contains(s, "五一"):
		return "劳动节"
	case strings.Contains(s, "端午"):
		return "端午节"
	case strings.Contains(s, "七夕"):
		return "七夕"
	case strings.Contains(s, "中秋"):
		return "中秋节"
	case strings.Contains(s, "重阳"):
		return "重阳节"
	case strings.Contains(s, "国庆"), strings.Contains(s, "十一"):
		return "国庆节"
	case strings.Contains(s, "腊八"):
		return "腊八节"
	case strings.Contains(s, "小年"):
		return "小年"
	default:
		return s
	}
}

func holidaysForSolarYear(year int, base time.Time) []HolidayInfo {
	addSolar := func(name, htype string, m time.Month, d int) HolidayInfo {
		t := time.Date(year, m, d, 0, 0, 0, 0, shanghaiLoc)
		return HolidayInfo{
			Name:      name,
			Date:      t.Format("2006-01-02"),
			Weekday:   weekdayCN[t.Weekday()],
			DaysUntil: int(t.Sub(base).Hours() / 24),
			Type:      htype,
		}
	}

	out := []HolidayInfo{
		addSolar("元旦", "solar", time.January, 1),
		addSolar("清明节", "solar_term", time.April, qingmingDay(year)),
		addSolar("劳动节", "solar", time.May, 1),
		addSolar("国庆节", "solar", time.October, 1),
	}

	lunarSpecs := []struct {
		name  string
		month int
		day   int
	}{
		{"春节", 1, 1},
		{"元宵节", 1, 15},
		{"端午节", 5, 5},
		{"七夕", 7, 7},
		{"中秋节", 8, 15},
		{"重阳节", 9, 9},
		{"腊八节", 12, 8},
		{"小年", 12, 23},
	}

	// Check lunar years around the target solar year to cover Dec/Jan boundary.
	for ly := year - 1; ly <= year+1; ly++ {
		if ly < 1900 || ly > 2100 {
			continue
		}
		for _, spec := range lunarSpecs {
			t, err := lunarToSolar(ly, spec.month, spec.day, false)
			if err != nil || t.Year() != year {
				continue
			}
			out = append(out, HolidayInfo{
				Name:      spec.name,
				Date:      t.Format("2006-01-02"),
				Weekday:   weekdayCN[t.Weekday()],
				DaysUntil: int(t.Sub(base).Hours() / 24),
				Type:      "lunar",
			})
			if spec.name == "春节" {
				eve := t.AddDate(0, 0, -1)
				out = append(out, HolidayInfo{
					Name:      "除夕",
					Date:      eve.Format("2006-01-02"),
					Weekday:   weekdayCN[eve.Weekday()],
					DaysUntil: int(eve.Sub(base).Hours() / 24),
					Type:      "lunar",
				})
			}
		}
	}
	return out
}

func upcomingHolidays(from time.Time, horizonDays int) []HolidayInfo {
	var all []HolidayInfo
	for y := from.Year(); y <= from.Year()+1; y++ {
		for _, h := range holidaysForSolarYear(y, from) {
			if h.DaysUntil >= 0 && h.DaysUntil <= horizonDays {
				all = append(all, h)
			}
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].DaysUntil != all[j].DaysUntil {
			return all[i].DaysUntil < all[j].DaysUntil
		}
		return all[i].Name < all[j].Name
	})
	return all
}
