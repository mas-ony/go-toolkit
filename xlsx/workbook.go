package xlsx

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/xuri/excelize/v2"
)

// cellRange is a block of cells and the text that goes with it: what a
// merged block shows, or what a hyperlink points at. It is resolved to
// coordinates once at open, so looking a cell up is a comparison rather
// than a string parse per call.
type cellRange struct {
	minCol, minRow int
	maxCol, maxRow int
	text           string
}

// gridCell is one filled cell of a row: the number of its column, and its
// text.
type gridCell struct {
	col  int
	text string
}

// gridPos is the place of a cell in the grid, both numbers 1-based.
type gridPos struct {
	row, col int
}

// grid is what a sheet holds. It is read once, at Open, and not written
// after that.
type grid struct {
	// rows are the filled cells of each row, in column order. An empty
	// cell is not among them, which is what keeps a sheet filled in its
	// last column alone from costing the sixteen thousand columns in front.
	rows [][]gridCell

	// merges are the merged blocks, each with the text of its top-left
	// cell, the one cell of a merged block a sheet stores anything in.
	merges []cellRange

	// links are the cells that carry a hyperlink, each with its target.
	links []cellRange

	// formulaLinks holds the target of every HYPERLINK() formula, by the
	// cell the formula is in.
	formulaLinks map[gridPos]string
}

// Layout describes where the data is in a particular workbook.
type Layout struct {
	// Sheet is the sheet to read. Empty means the first one in the
	// file, resolved at Open and readable through SheetName.
	Sheet string

	// HeaderRow holds the column captions. On a two-level header this
	// is the lower, more specific row.
	HeaderRow int

	// GroupRow holds captions merged across several columns. Zero means
	// the row directly above HeaderRow, which is where it sits on every
	// two-level sheet. A negative value means the sheet has no group
	// row, so Caption reports what is on HeaderRow and nothing else.
	GroupRow int

	// FirstRow is the first row of data, below any spacer.
	FirstRow int

	// LastRow is the final row to read. Zero means to the end of the
	// sheet.
	LastRow int
}

// LayoutError is the result of a failed header check: every column whose
// caption was not what the caller expected, in the order the caller
// listed them.
//
// It is a type rather than a formatted string so a caller can add the
// advice only it can give — where its column constants live, which flag
// skips the check — by wrapping it.
type LayoutError struct {
	// Sheet is the sheet that was checked.
	Sheet string

	// HeaderRow is the row the captions were read from.
	HeaderRow int

	// GroupRow is the row the group captions were read from, or 0 when
	// the sheet has none.
	GroupRow int

	// Problems holds one line per mismatched column, in the order the
	// caller listed the columns.
	Problems []string
}

// Column is one column of the expected layout: where it is, what it
// should be called, and what the caller reads it for.
//
// Captions lists the ACCEPTED spellings rather than one canonical string,
// because the variation in a hand-maintained header is real and harmless
// — a unit written "(m2)" in one revision and "(m²)" in the next, a word
// two departments spell two ways. Rejecting those makes the check
// something operators learn to bypass, which defeats it entirely.
//
// Spellings that differ only in spacing are not listed twice. Matches
// folds both sides, so "A/B" already covers "A/ B".
type Column struct {
	// Col is the column letter: "C", or "AB".
	Col string

	// Captions are the spellings this column accepts.
	Captions []string

	// Purpose is a short phrase naming what the column is read for.
	// String names the column by it, in a LayoutError and in what an
	// importer reports of a cell.
	Purpose string
}

// File is a spreadsheet read into memory, and its resolved layout.
type File struct {
	grid

	// layout is the Layout Open was given, with Sheet filled in when it
	// was left to default.
	layout Layout

	// dir is the directory holding the workbook; a relative hyperlink
	// resolves against it, not against the working directory. It is
	// empty for a workbook opened from memory, which has none.
	dir string

	// date1904 is the workbook's own epoch setting.
	date1904 bool

	// macros reports that the workbook carries a VBA project.
	macros bool
}

// normaliseCaption lowercases a caption and collapses runs of whitespace
// so comparison ignores the trailing spaces and stray non-breaking
// characters that accumulate in hand-maintained headers.
func normaliseCaption(s string) string {
	return strings.ToLower(
		strings.Join(strings.Fields(Trim(s)), " "))
}

// foldCaption is normaliseCaption with the remaining spaces removed, for
// comparing captions rather than displaying them.
//
// Interior spacing around punctuation is not a difference anybody means:
// one sheet writes "A/B" in one column and "C/ D" in another, and pads a
// third with trailing spaces. Folding lets one accepted spelling cover
// the lot instead of listing every place a maintainer might have pressed
// the space bar.
func foldCaption(s string) string {
	return strings.ReplaceAll(normaliseCaption(s), " ", "")
}

// quoteAny renders the accepted captions for an error message.
func quoteAny(captions []string) string {
	quoted := make([]string, 0, len(captions))
	for _, c := range captions {
		quoted = append(quoted, fmt.Sprintf("%q", c))
	}
	return strings.Join(quoted, " or ")
}

// hyperlinkFormulaTarget extracts the link target from a HYPERLINK()
// formula, returning "" for anything else.
//
// Only a literal first argument is understood —
// HYPERLINK("documents/1.pdf","1"). A computed one,
// HYPERLINK(CONCATENATE(...),...), would need a formula engine to
// evaluate and is left to the caller rather than half-interpreted.
func hyperlinkFormulaTarget(formula string) string {
	f := strings.TrimSpace(formula)
	if f == "" {
		return ""
	}
	f = strings.TrimPrefix(f, "=")
	if !strings.HasPrefix(strings.ToUpper(f), "HYPERLINK(") {
		return ""
	}
	open := strings.Index(f, "(")
	rest := strings.TrimSpace(f[open+1:])
	if !strings.HasPrefix(rest, `"`) {
		return "" // a computed argument — not a literal path
	}
	rest = rest[1:]
	end := strings.Index(rest, `"`)
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

// cellAt returns the text at a 1-based row and column of the grid, or ""
// for a cell that is not in it.
func cellAt(rows [][]gridCell, row, col int) string {
	if row < 1 || row > len(rows) {
		return ""
	}
	cells := rows[row-1]
	i, ok := slices.BinarySearchFunc(cells, col,
		func(c gridCell, col int) int { return c.col - col })
	if !ok {
		return ""
	}
	return cells[i].text
}

// parseRange resolves a reference as a sheet writes it, to a block
// ("C5:E5") or to one cell ("C5"), and reports whether it could be read.
func parseRange(ref string) (cellRange, bool) {
	from, to, ok := strings.Cut(ref, ":")
	if !ok {
		to = from
	}
	col1, row1, err1 := excelize.CellNameToCoordinates(from)
	col2, row2, err2 := excelize.CellNameToCoordinates(to)
	// A range written from its bottom-right corner is the same block.
	return cellRange{
		minCol: min(col1, col2), minRow: min(row1, row2),
		maxCol: max(col1, col2), maxRow: max(row1, row2),
	}, err1 == nil && err2 == nil
}

// covering returns the first of ranges the cell at a 1-based row and
// column is in, and a zero cellRange when it is in none.
func covering(ranges []cellRange, row, col int) cellRange {
	for _, r := range ranges {
		if r.contains(row, col) {
			return r
		}
	}
	return cellRange{}
}

// load reads the sheet the layout names from the archive.
func load(arc *archive, layout Layout, dir string) (*File, error) {
	if layout.Sheet == "" {
		layout.Sheet = arc.sheets[0].name // inspect refuses a list of none
	}

	g, err := arc.readSheet(layout.Sheet)
	if err != nil {
		if _, ok := errors.AsType[*TruncatedError](err); ok {
			return nil, err // it names the sheet itself
		}
		return nil, fmt.Errorf("reading sheet %q: %w", layout.Sheet, err)
	}

	return &File{
		grid:     *g,
		layout:   layout,
		dir:      dir,
		date1904: arc.date1904,
		macros:   arc.macros,
	}, nil
}

// openPath is Open without the path its errors lead with, which Open puts
// in front of every one of them, so no return here can leave it out.
func openPath(path string, layout Layout) (*File, error) {
	src, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = src.Close() }()

	info, err := src.Stat()
	if err != nil {
		return nil, err
	}
	arc, err := inspect(src, info.Size())
	if err != nil {
		return nil, err
	}

	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		dir = filepath.Dir(path)
	}
	return load(arc, layout, dir)
}

// ColumnIndex returns the 1-based number of a column letter, "A" being 1,
// in either letter case, and false for text that names no column a sheet
// can have: anything but letters, or a column past XFD.
//
// It is the one reading of a letter in this package. Cell and Caption
// look a column up through it, so a letter it refuses reads as an empty
// cell on every row, and importer's Table.Validate holds a column table
// to it for exactly that reason.
//
// The index is checked as well as the error. excelize's parser does not
// bound the length of the letters it sums, so a long enough run overflows
// int and can come back negative with no error, which names no column.
func ColumnIndex(col string) (int, bool) {
	idx, err := excelize.ColumnNameToNumber(col)
	return idx, err == nil && idx >= 1
}

// ColumnsFromA lays a contract out from captions alone: the first is
// column A's, the second column B's, and so on, each the one spelling
// its column accepts.
//
// It is for a sheet a program writes, whose columns stand side by side
// from A in an order that does not vary and whose captions nobody
// respells. A sheet kept by hand wants its Columns written out, with
// every spelling seen in the wild.
//
// Purpose is left empty, the caption being the only name such a column
// has, and a LayoutError then names the column by its letter alone.
// Captions past XFD, the last column a sheet has, are left out.
func ColumnsFromA(captions ...string) []Column {
	out := make([]Column, 0, len(captions))
	for i, caption := range captions {
		col, err := excelize.ColumnNumberToName(i + 1)
		if err != nil {
			break
		}
		out = append(out, Column{Col: col, Captions: []string{caption}})
	}
	return out
}

// Open opens the file, resolves the sheet, and reads every row.
//
// The whole sheet is read into memory at once rather than handed over a
// row at a time. What is kept of it is the text of its filled cells and
// nothing else, so the cost is what the sheet holds, and it buys a much
// simpler shape: a random-access grid the header check and the row loop
// can both index into, with one place where a read can fail.
//
// A sheet whose XML cannot be read to the end of its rows fails with a
// *TruncatedError rather than coming back as its first rows.
//
// A formula cell yields its CACHED result rather than the formula text,
// which matters for every generated column. A workbook saved by a script
// rather than by Excel carries no cached values at all, and those cells
// read as empty — worth knowing before treating a blank as a missing
// value in the source data.
//
// It fails with ErrNotWorkbook for a file that is no workbook, and with
// ErrTooLarge for one that would expand past MaxUnzippedBytes, or past
// MaxUnzippedRatio times its own size. Both are decided before the sheet
// is read: the caps on the ZIP directory alone, and the sheets on the
// three small parts that say which there are and where. The one thing left
// to the reading is a sheet whose cells share so long a text that together
// they show more than the caps allow, which is ErrTooLarge too.
//
// Nothing stays open, so there is nothing to close: what the File answers
// comes from what was read here.
//
// Every error leads with path, those two included. What is safe to show
// whoever sent the workbook is the error errors.Is or errors.As finds
// inside, and not the message around it.
func Open(path string, layout Layout) (*File, error) {
	w, err := openPath(path, layout)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}
	return w, nil
}

// OpenBytes is Open for a workbook held in memory, which is where an
// upload is: nothing has to be written to disk for it to be read.
//
// data is not kept, and is not changed.
//
// The File has no directory. Dir is empty, and Link leaves a relative
// target relative.
//
// No error names a path on the host, since nothing on it is read or
// written, so each is safe to show whoever sent the workbook.
func OpenBytes(data []byte, layout Layout) (*File, error) {
	arc, err := inspect(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	return load(arc, layout, "")
}

// contains reports whether a 1-based row and column index fall inside the
// range.
func (r cellRange) contains(row, col int) bool {
	return row >= r.minRow && row <= r.maxRow &&
		col >= r.minCol && col <= r.maxCol
}

// Error renders every mismatch, one per line.
func (e *LayoutError) Error() string {
	where := fmt.Sprintf("captions read from row %d", e.HeaderRow)
	if e.GroupRow > 0 {
		where = fmt.Sprintf("sub-captions read from row %d, group"+
			" captions from row %d", e.HeaderRow, e.GroupRow)
	}
	return fmt.Sprintf("sheet %q does not match the expected layout"+
		" (%s):\n  %s",
		e.Sheet, where, strings.Join(e.Problems, "\n  "))
}

// String names the column as a report names it: "column C (amount)", or
// "column C" for a column with no stated purpose, its expected caption
// being all there is to say of it.
func (c Column) String() string {
	if c.Purpose == "" {
		return "column " + c.Col
	}
	return fmt.Sprintf("column %s (%s)", c.Col, c.Purpose)
}

// captionAt reads one header cell, falling back to the merged block it
// belongs to.
func (w *File) captionAt(row int, col string) string {
	idx, ok := ColumnIndex(col)
	if !ok {
		return ""
	}
	if v := Trim(cellAt(w.rows, row, idx)); v != "" {
		return v
	}
	return Trim(covering(w.merges, row, idx).text)
}

// Dir returns the absolute directory holding the workbook. A relative
// hyperlink target is stored relative to the workbook file, so resolving
// one requires knowing where that file is — not where the program was run
// from.
//
// It is empty for a workbook opened with OpenBytes, which is in no
// directory.
func (w *File) Dir() string { return w.dir }

// HasMacros reports whether the workbook carries a VBA project, which
// is what an .xlsm holds and an .xlsx does not, whatever the file is
// named. It is told by the entry a project is kept in, xl/vbaProject.bin,
// and by a relationship of the workbook naming one under any other name.
//
// Nothing in this package runs a macro, or reads one. It is here for a
// caller that takes workbooks from strangers and has a policy on which
// kind it accepts.
func (w *File) HasMacros() bool { return w.macros }

// Date1904 reports the workbook's own epoch setting: whether it counts
// dates from 1904 rather than 1900.
//
// Asking the file is better than asking the operator. A workbook authored
// in classic Mac Excel shifts every date by four years and a day when
// read with the wrong epoch, and the resulting dates are all plausible —
// nothing about "1996-02-16" says it should have been 2000-02-17. A
// caller that needs to override this, for a file whose property was lost
// in a round-trip through another tool, passes its own value to whatever
// consumes Date1904.
func (w *File) Date1904() bool { return w.date1904 }

// Matches reports whether a caption read from the sheet is one this
// column accepts.
func (c Column) Matches(caption string) bool {
	got := foldCaption(caption)
	for _, want := range c.Captions {
		if got == foldCaption(want) {
			return true
		}
	}
	return false
}

// SheetName returns the sheet actually being read, which matters when the
// caller let it default to the first one.
func (w *File) SheetName() string { return w.layout.Sheet }

// Cell returns the text at a 1-based row and a column letter, or "" when
// the cell is empty or outside the sheet.
//
// The two are one case here. An empty cell is not kept, whether it is
// between two filled ones, past the last of its row or below the last row,
// so none of them can be told from another.
func (w *File) Cell(row int, col string) string {
	idx, ok := ColumnIndex(col)
	if !ok {
		return ""
	}
	return cellAt(w.rows, row, idx)
}

// Hyperlink returns the hyperlink target attached to a cell, or "" when
// there is none.
//
// Two storage forms are checked, because a workbook can use either and
// they are invisibly different to whoever built it:
//
//  1. A real hyperlink, whose target is in the sheet's relationship
//     file, and on a Windows-authored file is typically a relative path
//     with backslash separators and spaces in it. It covers the cells it
//     was put on, which can be a block of them.
//  2. A HYPERLINK() formula, whose first argument is the target. This
//     form appears when the link is generated from other columns rather
//     than created by browsing to a file, which is the style a
//     spreadsheet built out of VLOOKUPs and =IF() comparisons tends to
//     be written in throughout. A merged block has its formula in the
//     top-left cell, and every cell of the block answers with it.
//
// A cell with no hyperlink is the ordinary case, not a failure, and so is
// a hyperlink whose target the workbook does not hold: both answer "".
func (w *File) Hyperlink(row int, col string) string {
	idx, ok := ColumnIndex(col)
	if !ok {
		return ""
	}
	// shortcut: each call walks every link of the sheet, 3 s in all for
	// 65,530 linked rows, the most Excel keeps, and hours for a file made
	// to be slow; index them by cell before an import has to be faster or
	// reads the links of a file a stranger sent.
	if target := covering(w.links, row, idx).text; target != "" {
		return target
	}
	if m := covering(w.merges, row, idx); m.minRow > 0 {
		row, idx = m.minRow, m.minCol
	}
	return w.formulaLinks[gridPos{row, idx}]
}

// Link is Hyperlink resolved against the workbook's own directory: the
// target attached to a cell, turned into a local path to try.
//
// It exists so a caller never has to know which directory a relative
// target resolves against. It is the workbook's, not the process working
// directory, and getting it wrong is what makes a link look broken on a
// machine where the file is sitting right there.
//
// The errors are ResolveLink's: ErrNoLink when the cell carries no
// hyperlink, ErrNotAFile when the target is a web page, a mailbox, or
// another cell in the workbook.
//
// A workbook opened with OpenBytes has no directory, so a relative
// target stays relative: Path is the target as the workbook stores it,
// for the caller to join onto the directory it knows the documents to
// be under.
func (w *File) Link(row int, col string) (LinkTarget, error) {
	return ResolveLink(w.Hyperlink(row, col), w.dir)
}

// RowIsBlank reports whether every one of cols is empty in the row.
func (w *File) RowIsBlank(row int, cols []Column) bool {
	for _, spec := range cols {
		if Trim(w.Cell(row, spec.Col)) != "" {
			return false
		}
	}
	return true
}

// RowCount returns the number of rows present in the sheet.
func (w *File) RowCount() int { return len(w.rows) }

// HeaderRow returns the row the captions are read from.
func (w *File) HeaderRow() int { return w.layout.HeaderRow }

// GroupRow returns the row the merged group captions are read from, or 0
// when the sheet has none.
func (w *File) GroupRow() int {
	if w.layout.GroupRow < 0 {
		return 0
	}
	if w.layout.GroupRow > 0 {
		return w.layout.GroupRow
	}
	if w.layout.HeaderRow > 1 {
		return w.layout.HeaderRow - 1
	}
	return 0
}

// LastDataRow resolves the final row to read, honouring an explicit
// Layout.LastRow and otherwise running to the end of the sheet.
func (w *File) LastDataRow() int {
	last := len(w.rows)
	if w.layout.LastRow > 0 && w.layout.LastRow < last {
		return w.layout.LastRow
	}
	return last
}

// DataRows returns the numbers of the rows worth reading: every row in
// the data range carrying something in at least one of cols.
//
// A row where all of them are empty is passed over silently. Blank rows
// inside a range are ordinary in a hand-maintained sheet — spacers, or
// the remains of a deleted entry — and reporting each one would bury the
// real problems. Testing only the mapped columns is what makes the skip
// safe: a row holding nothing but a column the caller does not read
// carries no data by the caller's own definition of the word.
func (w *File) DataRows(cols []Column) []int {
	first := w.layout.FirstRow
	if first < 1 {
		first = 1
	}

	var out []int
	for row := first; row <= w.LastDataRow(); row++ {
		if w.RowIsBlank(row, cols) {
			continue
		}
		out = append(out, row)
	}
	return out
}

// Caption returns a column's effective label: the sub-caption when it has
// one, and the group caption otherwise.
//
// Both are resolved through the merge list, so a column whose caption is
// stored in the top-left of a merged block reports that caption rather
// than an empty string.
func (w *File) Caption(col string) string {
	if v := w.captionAt(w.layout.HeaderRow, col); v != "" {
		return v
	}
	return w.captionAt(w.GroupRow(), col)
}

// VerifyHeaders checks that every column carries the caption it is
// expected to, and reports all mismatches at once.
//
// This is the only defence against the failure mode that matters when
// columns are addressed by letter. A column that has MOVED still parses:
// its new occupant is usually of the same type and a plausible length,
// and it imports cleanly as a value that is simply wrong. Nothing
// downstream can notice — not the destination, not a schema, not a spot
// check of the row count. Comparing the captions is what turns a silent
// corruption into a message naming the column.
//
// Every mismatch is listed rather than the first, because a workbook that
// has been restructured usually moved several columns, and fixing them
// one run at a time is the difference between one conversation with the
// maintainers and six.
func (w *File) VerifyHeaders(cols []Column) error {
	var problems []string
	for _, spec := range cols {
		caption := w.Caption(spec.Col)
		if spec.Matches(caption) {
			continue
		}
		found := fmt.Sprintf("%.100q", caption) // cut as notANumber's is
		if caption == "" {
			found = "an empty cell"
		}
		problems = append(problems, fmt.Sprintf(
			"%s: expected %s, found %s",
			spec, quoteAny(spec.Captions), found))
	}
	if len(problems) == 0 {
		return nil
	}

	return &LayoutError{
		Sheet:     w.layout.Sheet,
		HeaderRow: w.layout.HeaderRow,
		GroupRow:  w.GroupRow(),
		Problems:  problems,
	}
}

// Close does nothing, and returns nil.
//
// Deprecated: Open leaves nothing open, so there is nothing to close. The
// method is here for the callers that already have the call.
func (w *File) Close() error { return nil }
