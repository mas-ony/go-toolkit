package basename

import (
	"path/filepath"
	"strings"
)

// NamesNoFile reports whether base, a result of filepath.Base, names
// something other than a file. Base answers "." for an empty path, ".."
// for one that only climbs, and a lone separator for one made of
// separators alone. "" is refused as well: Base never returns it, but a
// caller that trims what Base returned can be left holding it.
//
// The separator is the platform's, because that is the one Base returns:
// "/" here, `\` on Windows. Writing both as literals instead would be a
// duplicate case on Windows, where string(filepath.Separator) is `\`, and
// a compile error there. A backslash on any other platform is an ordinary
// character, and a name made of one is a name.
func NamesNoFile(base string) bool {
	switch base {
	case "", ".", "..", string(filepath.Separator):
		return true
	}
	return false
}

// Last returns the last element of a supplied name, with the white space
// at its edges trimmed, or "" when that element names no file.
//
// A slash and a backslash both end an element, on every platform. A name
// typed on Windows reaches a service running anywhere, and filepath.Base
// on any other platform would keep `C:\Laporan\q3.pdf` whole. Every
// backslash becomes a slash before Base runs, so what Base can leave of a
// run of separators is the platform's own, the one NamesNoFile lists.
//
// The trim comes after the cut, or it misses the space the cut uncovers
// ("dir/ scan.pdf"). What comes back holds no separator and no edge
// white space, so Last of it is itself: a caller may store the result and
// pass it through Last again on the way back.
func Last(name string) string {
	slashed := strings.ReplaceAll(name, `\`, "/")
	base := strings.TrimSpace(filepath.Base(slashed))
	if NamesNoFile(base) {
		return ""
	}
	return base
}
