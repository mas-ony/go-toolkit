package datetime

import "time"

// monthNames are the Indonesian month names, January first.
var monthNames = [...]string{
	"Januari", "Februari", "Maret", "April", "Mei", "Juni", "Juli",
	"Agustus", "September", "Oktober", "November", "Desember",
}

// MonthName returns the Indonesian name of m, "Januari" to "Desember":
// the name a date carries when an Indonesian document writes it out, as
// in "2 Januari 2026". It returns "" for a value outside January to
// December.
func MonthName(m time.Month) string {
	if m < time.January || m > time.December {
		return ""
	}
	return monthNames[m-1]
}
