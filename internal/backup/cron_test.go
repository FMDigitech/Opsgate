package backup

import (
	"testing"
	"time"
)

func TestCronParseAndNext(t *testing.T) {
	c, err := ParseCron("30 2 * * *")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC)
	next, ok := c.Next(base)
	if !ok || !next.Equal(time.Date(2026, 12, 15, 2, 30, 0, 0, time.UTC)) {
		t.Fatalf("got %v (ok=%v)", next, ok)
	}
	if c.Due(base, time.Date(2026, 12, 15, 2, 29, 0, 0, time.UTC)) {
		t.Fatal("should not be due before 02:30")
	}
	if !c.Due(base, time.Date(2026, 12, 15, 2, 30, 0, 0, time.UTC)) {
		t.Fatal("should be due at 02:30")
	}

	// Step and alias
	c2, err := ParseCron("*/15 * * * 0")
	if err != nil {
		t.Fatal(err)
	}
	// 2026-12-20 is Sunday
	sun := time.Date(2026, 12, 20, 10, 15, 0, 0, time.UTC)
	if !c2.Matches(sun) {
		t.Fatal("expected Sunday 10:15 to match")
	}
	if c2.Matches(sun.AddDate(0, 0, 1)) {
		t.Fatal("Monday must not match")
	}

	if _, err := ParseCron("@daily"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "* * *", "60 * * * *", "0 25 * * *", "0 0 0 * *", "*/0 * * * *"} {
		if _, err := ParseCron(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}
