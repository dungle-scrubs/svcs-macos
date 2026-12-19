// Owns: formatCadence regressions (audit finding 13). Every configured
// constraint must stay visible: an unset minute is a wildcard, never a
// fabricated :00; month and combined date fields are preserved.
// Does NOT own: config loading, launchctl.
package main

import (
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
)

func ip(v int) *int { return &v }

func TestFormatCadence(t *testing.T) {
	cases := []struct {
		name string
		s    *config.Schedule
		want string
	}{
		// Compact wording survives only where nothing configured is hidden.
		{"explicit minute zero", &config.Schedule{Hour: ip(5), Minute: ip(0)}, "daily 05:00"},
		{"midnight is not a wildcard", &config.Schedule{Hour: ip(0), Minute: ip(0)}, "daily 00:00"},
		{"minute only", &config.Schedule{Minute: ip(5)}, "hourly :05"},
		{"weekly with time", &config.Schedule{Weekday: ip(1), Hour: ip(5), Minute: ip(30)}, "weekly Mon 05:30"},
		{"weekly without time", &config.Schedule{Weekday: ip(1)}, "weekly Mon"},
		{"monthly with time", &config.Schedule{Day: ip(20), Hour: ip(5), Minute: ip(0)}, "monthly d20 05:00"},
		{"monthly without time", &config.Schedule{Day: ip(20)}, "monthly d20"},

		// Audit finding 13: hour-only fires every minute of the hour, so the
		// wildcard minute must be preserved and stay distinct from minute 0.
		{"hour only keeps wildcard minute", &config.Schedule{Hour: ip(5)}, "daily 05:*"},
		{"weekly hour only keeps wildcard minute", &config.Schedule{Weekday: ip(7), Hour: ip(5)}, "weekly Sun 05:*"},

		// Month is a constraint, not a filler: January 20 is not "monthly".
		{"month and day pin a yearly date", &config.Schedule{Month: ip(1), Day: ip(20), Hour: ip(5), Minute: ip(0)}, "yearly Jan d20 05:00"},
		{"month and day without time", &config.Schedule{Month: ip(1), Day: ip(20)}, "yearly Jan d20"},
		{"month only falls back to fields", &config.Schedule{Month: ip(1)}, "scheduled month=Jan"},

		// A date combined with a weekday shows both constraints.
		{"date with weekday keeps both", &config.Schedule{Day: ip(20), Weekday: ip(1), Hour: ip(5), Minute: ip(0)}, "scheduled day=20 weekday=Mon hour=5 minute=0"},
		{"month with weekday falls back", &config.Schedule{Month: ip(1), Weekday: ip(1)}, "scheduled month=Jan weekday=Mon"},

		// Defensive: an all-wildcard schedule has nothing to hide.
		{"empty schedule", &config.Schedule{}, "scheduled"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := formatCadence(c.s); got != c.want {
				t.Errorf("formatCadence(%+v) = %q, want %q", c.s, got, c.want)
			}
		})
	}
}
