package basename

// Tests for basename.go: every answer filepath.Base gives for a path that
// names no file is refused, and an ordinary name is not, however many
// dots it carries. Last cuts at either separator, trims after the cut,
// and leaves nothing it would cut again.

import (
	"path/filepath"
	"strings"
	"testing"
)

// What Base makes of an empty path, a climb, and a run of separators, and
// the "" a trim can leave, all name no file.
func TestNamesNoFileRefusesWhatBaseLeavesOfNoFile(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"", "..", "a/..", "///",
		string(filepath.Separator)} {
		if base := filepath.Base(path); !NamesNoFile(base) {
			t.Errorf("Base(%q) = %q, which NamesNoFile accepts",
				path, base)
		}
	}
	if !NamesNoFile("") {
		t.Error(`NamesNoFile("") = false, want true`)
	}
}

// A name is a name, dotfiles and dotted stems included.
func TestNamesNoFileAcceptsAName(t *testing.T) {
	t.Parallel()
	for _, base := range []string{"scan.pdf", ".hidden", "...", "a..b",
		"35.002"} {
		if NamesNoFile(base) {
			t.Errorf("NamesNoFile(%q) = true, want false", base)
		}
	}
}

// Last keeps the last element, cut at a slash or a backslash, trimmed after
// the cut, and answers "" for what names no file.
func TestLast(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, want string }{
		{"scan.pdf", "scan.pdf"},
		{"reports/2026/q3.pdf", "q3.pdf"},
		{`C:\Laporan\q3.pdf`, "q3.pdf"},
		{`..\..\boot.ini`, "boot.ini"},
		{`mixed/dir\q3.pdf`, "q3.pdf"},
		{"dir/", "dir"},
		{"  scan 001.pdf  ", "scan 001.pdf"},
		{"dir/ scan.pdf", "scan.pdf"},
		{"", ""},
		{"   ", ""},
		{".", ""},
		{"..", ""},
		{`a\..`, ""},
		{"/", ""},
		{`\\`, ""},
		{"dir/  ", ""},
	} {
		if got := Last(c.in); got != c.want {
			t.Errorf("Last(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// What Last returns is its own answer: no separator to cut at and no edge
// white space to trim, so a stored result survives a second pass intact.
func TestLastIsIdempotent(t *testing.T) {
	t.Parallel()
	for _, in := range []string{"scan.pdf", `C:\x\ scan.pdf `, "a/ /b",
		"  /  ", `\ \`, "dir/", "Ω.pdf", "..."} {
		got := Last(in)
		if strings.ContainsAny(got, `/\`) || got != strings.TrimSpace(got) {
			t.Errorf("Last(%q) = %q, which a second pass would change",
				in, got)
		}
		if again := Last(got); again != got {
			t.Errorf("Last(%q) = %q, Last(%q) = %q", in, got, got, again)
		}
	}
}
