package datetime

import (
	"testing"
	"time"
)

// MonthName names the months in Indonesian, and nothing outside them.
func TestMonthName(t *testing.T) {
	for m, want := range map[time.Month]string{
		0: "", time.January: "Januari", time.February: "Februari",
		time.May: "Mei", time.August: "Agustus",
		time.December: "Desember", 13: "",
	} {
		if got := MonthName(m); got != want {
			t.Errorf("MonthName(%d) = %q, want %q", m, got, want)
		}
	}
}
