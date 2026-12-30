package backup

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron is a parsed 5-field standard cron expression (minute hour dom month dow, UTC).
type Cron struct {
	min   uint64 // bits 0..59
	hour  uint32 // bits 0..23
	dom   uint32 // bits 1..31
	month uint16 // bits 1..12
	dow   uint8  // bits 0..6 (0 = Sunday)
	domWC bool   // day-of-month was '*'
	dowWC bool   // day-of-week was '*'
}

// ParseCron parses a standard 5-field cron expression or @hourly/@daily/@weekly.
func ParseCron(expr string) (Cron, error) {
	expr = strings.TrimSpace(expr)
	switch expr {
	case "@hourly":
		expr = "0 * * * *"
	case "@daily":
		expr = "0 0 * * *"
	case "@weekly":
		expr = "0 0 * * 0"
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return Cron{}, fmt.Errorf("schedule must have 5 cron fields (min hour dom month dow) or @hourly/@daily/@weekly")
	}
	minBits, err := parseCronField(fields[0], 0, 59, false)
	if err != nil {
		return Cron{}, fmt.Errorf("minute: %w", err)
	}
	hourBits, err := parseCronField(fields[1], 0, 23, false)
	if err != nil {
		return Cron{}, fmt.Errorf("hour: %w", err)
	}
	domBits, err := parseCronField(fields[2], 1, 31, false)
	if err != nil {
		return Cron{}, fmt.Errorf("day-of-month: %w", err)
	}
	monthBits, err := parseCronField(fields[3], 1, 12, false)
	if err != nil {
		return Cron{}, fmt.Errorf("month: %w", err)
	}
	dowBits, err := parseCronField(fields[4], 0, 7, true)
	if err != nil {
		return Cron{}, fmt.Errorf("day-of-week: %w", err)
	}
	// Normalize Sunday=7 to Sunday=0.
	if dowBits&(1<<7) != 0 {
		dowBits = (dowBits &^ (1 << 7)) | 1
	}
	return Cron{
		min:   minBits,
		hour:  uint32(hourBits),
		dom:   uint32(domBits),
		month: uint16(monthBits),
		dow:   uint8(dowBits),
		domWC: fields[2] == "*",
		dowWC: fields[4] == "*",
	}, nil
}

func parseCronField(s string, minVal, maxVal int, allowSeven bool) (uint64, error) {
	if s == "" {
		return 0, fmt.Errorf("empty field")
	}
	var mask uint64
	for _, part := range strings.Split(s, ",") {
		if part == "" {
			return 0, fmt.Errorf("empty item in %q", s)
		}
		step := 1
		rangePart := part
		if i := strings.IndexByte(part, '/'); i >= 0 {
			rangePart = part[:i]
			n, err := strconv.Atoi(part[i+1:])
			if err != nil || n <= 0 || n > maxVal {
				return 0, fmt.Errorf("invalid step %q", part)
			}
			step = n
		}
		var lo, hi int
		switch {
		case rangePart == "*":
			lo, hi = minVal, maxVal
			if allowSeven {
				hi = 6
			}
		case strings.Contains(rangePart, "-"):
			bounds := strings.Split(rangePart, "-")
			if len(bounds) != 2 {
				return 0, fmt.Errorf("invalid range %q", part)
			}
			var err1, err2 error
			lo, err1 = strconv.Atoi(bounds[0])
			hi, err2 = strconv.Atoi(bounds[1])
			if err1 != nil || err2 != nil || lo < minVal || hi > maxVal || lo > hi {
				return 0, fmt.Errorf("invalid range %q", part)
			}
		default:
			n, err := strconv.Atoi(rangePart)
			if err != nil || n < minVal || n > maxVal {
				return 0, fmt.Errorf("value out of range %q", part)
			}
			lo = n
			if strings.Contains(part, "/") {
				hi = maxVal
				if allowSeven {
					hi = 6
				}
			} else {
				hi = n
			}
		}
		for v := lo; v <= hi; v += step {
			mask |= 1 << uint(v)
		}
	}
	if mask == 0 {
		return 0, fmt.Errorf("matches nothing")
	}
	return mask, nil
}

// Matches reports whether t (evaluated in UTC at minute granularity) matches the cron schedule.
func (c Cron) Matches(t time.Time) bool {
	u := t.UTC()
	if c.min&(1<<uint(u.Minute())) == 0 {
		return false
	}
	if c.hour&(1<<uint(u.Hour())) == 0 {
		return false
	}
	if c.month&(1<<uint(u.Month())) == 0 {
		return false
	}
	domMatch := c.dom&(1<<uint(u.Day())) != 0
	dowMatch := c.dow&(1<<uint(u.Weekday())) != 0
	if !c.domWC && !c.dowWC {
		return domMatch || dowMatch // standard cron OR semantics when both are restricted
	}
	return domMatch && dowMatch
}

// Next returns the first UTC minute strictly after after that matches c (up to 4 years ahead).
func (c Cron) Next(after time.Time) (time.Time, bool) {
	t := after.UTC().Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(4, 0, 0)
	for !t.After(limit) {
		if c.month&(1<<uint(t.Month())) == 0 {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
			continue
		}
		domMatch := c.dom&(1<<uint(t.Day())) != 0
		dowMatch := c.dow&(1<<uint(t.Weekday())) != 0
		dayOK := (domMatch && dowMatch) || (!c.domWC && !c.dowWC && (domMatch || dowMatch))
		if !dayOK {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if c.hour&(1<<uint(t.Hour())) == 0 {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, time.UTC)
			continue
		}
		if c.min&(1<<uint(t.Minute())) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		return t, true
	}
	return time.Time{}, false
}

// Due reports whether a scheduled run should fire at now given the previous trigger time
// (or job creation time if it has never run).
func (c Cron) Due(since, now time.Time) bool {
	next, ok := c.Next(since)
	return ok && !next.After(now.UTC())
}
