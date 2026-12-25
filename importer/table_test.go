package importer

// Tests for table.go: the column mapping, its self-check, and every
// constructor.
//
// All of it but NewSource, which takes a workbook, runs against a Source
// held in the test, which is what that interface exists for — a table's
// coercion rules have nothing to do with where the grid came from, and
// building a workbook per case would make each test slower and harder to
// read without covering anything more.

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/mas-ony/go-toolkit/datetime"
	"github.com/mas-ony/go-toolkit/internal/testutil/xlsxtest"
	"github.com/mas-ony/go-toolkit/xlsx"
	"github.com/shopspring/decimal"
	"github.com/xuri/excelize/v2"
)

// grid is a Source backed by maps, keyed "row:col".
type grid struct {
	cells    map[string]string
	links    map[string]string
	date1904 bool
}

// row is the destination the constructors write into: one field per
// coercion, in the pointer shapes each of them expects.
type row struct {
	Name   *string
	Count  *int
	Amount *decimal.Decimal
	When   *datetime.Datetime
	Plain  string
	Target string
}

// The destinations the constructors write into, one per field of row, in
// the shape each constructor takes.
var (
	dstName   = func(r *row) **string { return &r.Name }
	dstCount  = func(r *row) **int { return &r.Count }
	dstAmount = func(r *row) **decimal.Decimal { return &r.Amount }
	dstWhen   = func(r *row) **datetime.Datetime { return &r.When }
	dstPlain  = func(r *row) *string { return &r.Plain }
	dstTarget = func(r *row) *string { return &r.Target }
)

// key is the map key a cell is stored under.
func key(row int, col string) string {
	return col + ":" + strconv.Itoa(row)
}

// newGrid returns an empty grid on the 1900 epoch.
func newGrid() *grid {
	return &grid{
		cells: map[string]string{},
		links: map[string]string{},
	}
}

// set stores a cell's text and returns the grid, so fixtures chain.
func (g *grid) set(row int, col, text string) *grid {
	g.cells[key(row, col)] = text
	return g
}

// link stores a cell's hyperlink target and returns the grid, so fixtures
// chain.
func (g *grid) link(row int, col, target string) *grid {
	g.links[key(row, col)] = target
	return g
}

// Cell returns the text stored for the cell, or "" for none.
func (g *grid) Cell(row int, col string) string {
	return g.cells[key(row, col)]
}

// Hyperlink returns the target stored for the cell, or "" for none.
func (g *grid) Hyperlink(row int, col string) string {
	return g.links[key(row, col)]
}

// Date1904 reports the epoch the test set on the grid.
func (g *grid) Date1904() bool { return g.date1904 }

// Every field reaches the contract, Expect entries included. That is what
// makes the blank-row skip safe: DataRows tests the columns the caller
// declared an interest in, and a column read only for a lookup is still
// one of them.
func TestColumnsIncludesFieldsWithNoSetter(t *testing.T) {
	tbl := Table[row]{
		Text("A", "name", 50, dstName, "Name"),
		Expect[row]("B", "unused", "Notes"),
	}

	cols := tbl.Columns()
	if len(cols) != 2 {
		t.Fatalf("%d columns, want 2", len(cols))
	}
	if cols[1].Col != "B" || cols[1].Purpose != "unused" {
		t.Errorf("the Expect entry is missing from the contract: %+v",
			cols[1])
	}
	if len(cols[1].Captions) != 1 || cols[1].Captions[0] != "Notes" {
		t.Errorf("captions = %v, want [Notes]", cols[1].Captions)
	}
}

// A table with valid, distinct letters and a caption on every field
// validates.
func TestValidateAcceptsAWellFormedTable(t *testing.T) {
	tbl := Table[row]{
		Text("A", "name", 50, dstName, "Name"),
		Int("B", "count", dstCount, "Qty"),
		Expect[row]("AZ", "spacer", "—"),
		Expect[row]("XFD", "last column", "End"),
	}
	if err := tbl.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

// Each arm fails in a way that looks like a problem with the WORKBOOK
// rather than with the code, which is why they are worth catching at
// start-up instead of being discovered from a report.
func TestValidateReportsEveryProblem(t *testing.T) {
	tests := []struct {
		name  string
		table Table[row]
		want  string
	}{
		{
			// Reads as an empty cell on every row.
			name: "not a column letter",
			table: Table[row]{
				Raw("A1", "bad", dstPlain, "X"),
			},
			want: "is not a column letter",
		},
		{
			// Letters, but past XFD, the last column a sheet has, so the
			// workbook's lookups read it as empty too.
			name: "past the last column",
			table: Table[row]{
				Raw("XFE", "too far", dstPlain, "X"),
			},
			want: "is not a column letter",
		},
		{
			name: "letter mapped twice",
			table: Table[row]{
				Raw("C", "first", dstPlain, "X"),
				Raw("C", "second", dstTarget, "Y"),
			},
			want: "mapped more than once",
		},
		{
			// The header check can never pass for it.
			name: "no accepted caption",
			table: Table[row]{
				Raw("D", "nameless", dstPlain),
			},
			want: "accepts no caption",
		},
		{
			// Key is not set by any constructor in this package, so
			// reaching this arm means building the field by hand —
			// which is exactly how a dataset opts into the check.
			name: "two columns writing the same value",
			table: Table[row]{
				{Column: xlsx.Column{Col: "E", Captions: []string{"X"},
					Purpose: "first"}, Key: "code"},
				{Column: xlsx.Column{Col: "F", Captions: []string{"Y"},
					Purpose: "second"}, Key: "code"},
			},
			want: "both write",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.table.Validate()
			if err == nil {
				t.Fatalf("Validate accepted %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %q, want it to mention %q",
					err, tc.want)
			}
		})
	}
}

// Every problem at once, because a table that has one typo usually has
// several and fixing them one start-up at a time is the slow way.
func TestValidateReportsAllProblemsTogether(t *testing.T) {
	tbl := Table[row]{
		Raw("A1", "bad letter", dstPlain, "X"),
		Raw("C", "first", dstPlain, "Y"),
		Raw("C", "duplicate", dstTarget, "Z"),
		Raw("D", "no caption", dstPlain),
	}

	err := tbl.Validate()
	if err == nil {
		t.Fatal("Validate accepted a table with three problems")
	}
	for _, want := range []string{
		"is not a column letter",
		"mapped more than once",
		"accepts no caption",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err is missing %q:\n%v", want, err)
		}
	}
}

// Validate upper-cases before checking, and the underlying reader is
// case-insensitive too, so a lowercase letter is accepted rather than
// being a trap that passes the check and then reads nothing.
func TestValidateAcceptsLowercaseColumnLetters(t *testing.T) {
	tbl := Table[row]{
		Raw("c", "lower", dstPlain, "X"),
	}
	if err := tbl.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}

	// And it reads the same cell an uppercase letter would.
	g := newGrid().set(2, "c", "value")
	var dst row
	if _, err := tbl.Apply(g, 2, &dst); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if dst.Plain != "value" {
		t.Errorf("Plain = %q, want value", dst.Plain)
	}
}

// The central rule: a cell that will not coerce is a WARNING and the row
// goes on. A record whose one numeric cell holds a stray note is still
// worth importing with its other columns intact.
func TestApplyReportsACoercionFailureAsAWarning(t *testing.T) {
	tbl := Table[row]{
		Text("A", "name", 50, dstName, "Name"),
		Int("B", "count", dstCount, "Qty"),
	}
	g := newGrid().set(3, "A", "Widget").set(3, "B", "see note")

	var dst row
	warns, err := tbl.Apply(g, 3, &dst)
	if err != nil {
		t.Fatalf("Apply returned an error for a non-required column: %v",
			err)
	}
	if len(warns) != 1 {
		t.Fatalf("warnings = %v, want one", warns)
	}
	if !strings.Contains(warns[0], "column B") ||
		!strings.Contains(warns[0], "count") ||
		!strings.Contains(warns[0], "left empty") {
		t.Errorf("warning %q should name the column, its purpose and "+
			"the outcome", warns[0])
	}

	// The other column still landed, which is the point.
	if dst.Name == nil || *dst.Name != "Widget" {
		t.Errorf("Name = %v, want Widget", dst.Name)
	}
	if dst.Count != nil {
		t.Errorf("Count = %v, want it left unset", dst.Count)
	}
}

// Must inverts that for a column a row genuinely cannot be imported
// without.
func TestApplyMustTurnsAFailureIntoTheRowsError(t *testing.T) {
	tbl := Table[row]{
		Must(Int("B", "count", dstCount, "Qty")),
		Raw("C", "note", dstPlain, "N"),
	}
	g := newGrid().set(4, "B", "not a number").set(4, "C", "later")

	var dst row
	warns, err := tbl.Apply(g, 4, &dst)
	if err == nil {
		t.Fatal("Apply accepted a failed required column")
	}
	if !strings.Contains(err.Error(), "column B") {
		t.Errorf("err = %q, want it to name column B", err)
	}
	if len(warns) != 0 {
		t.Errorf("warnings = %v, want none before the failure", warns)
	}
	// Apply stops at the required failure, so a later column is not
	// read. dst is left partly filled, which its doc says is fine
	// because the caller is dropping the row.
	if dst.Plain != "" {
		t.Errorf("Plain = %q, want the run to have stopped", dst.Plain)
	}
}

// A field with no setter is in the contract but read for nothing, so
// Apply must skip it rather than dereference a nil func.
func TestApplySkipsFieldsWithNoSetter(t *testing.T) {
	tbl := Table[row]{
		Expect[row]("A", "pinned only", "Name"),
		Raw("B", "read", dstPlain, "N"),
	}
	g := newGrid().set(5, "A", "ignored").set(5, "B", "kept")

	var dst row
	warns, err := tbl.Apply(g, 5, &dst)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(warns) != 0 {
		t.Errorf("warnings = %v, want none", warns)
	}
	if dst.Plain != "kept" {
		t.Errorf("Plain = %q, want kept", dst.Plain)
	}
}

// The hyperlink is resolved only for the columns that asked, because
// resolving one is two lookups through the sheet's relationships and on a
// wide sheet that is tens of thousands of lookups bought for nothing.
func TestApplyResolvesHyperlinksOnlyWhenAsked(t *testing.T) {
	var sawLink, sawNoLink string

	tbl := Table[row]{
		WithLink(Custom("A", "with", func(_ *row, c Cell) error {
			sawLink = c.Link
			return nil
		}, "A")),
		Custom("B", "without", func(_ *row, c Cell) error {
			sawNoLink = c.Link
			return nil
		}, "B"),
	}
	g := newGrid().
		link(6, "A", "documents/1.pdf").
		link(6, "B", "documents/2.pdf")

	var dst row
	if _, err := tbl.Apply(g, 6, &dst); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if sawLink != "documents/1.pdf" {
		t.Errorf("WithLink field saw %q, want documents/1.pdf", sawLink)
	}
	if sawNoLink != "" {
		t.Errorf("a field without WithLink saw the link %q", sawNoLink)
	}
}

// The epoch travels on every Cell, because a setter cannot reach back at
// the file to ask.
func TestApplyCarriesTheEpochOntoEveryCell(t *testing.T) {
	var seen []bool
	record := func(_ *row, c Cell) error {
		seen = append(seen, c.Date1904)
		return nil
	}
	tbl := Table[row]{
		Custom("A", "one", record, "A"),
		Custom("B", "two", record, "B"),
	}

	g := newGrid()
	g.date1904 = true
	var dst row
	if _, err := tbl.Apply(g, 7, &dst); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	for i, got := range seen {
		if !got {
			t.Errorf("cell %d did not carry the 1904 epoch", i)
		}
	}
}

// The row and column reach the setter too, so a Custom rule can name the
// cell in its own error.
func TestApplyCarriesTheCellAddress(t *testing.T) {
	var got Cell
	tbl := Table[row]{
		Custom("AB", "addressed", func(_ *row, c Cell) error {
			got = c
			return errors.New("nope")
		}, "X"),
	}
	g := newGrid().set(42, "AB", "text")

	var dst row
	warns, err := tbl.Apply(g, 42, &dst)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got.Row != 42 || got.Col != "AB" || got.Text != "text" {
		t.Errorf("cell = %+v, want row 42, col AB, text \"text\"", got)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "nope") {
		t.Errorf("warnings = %v, want the setter's own message", warns)
	}
}

// Each constructor's contract in one place: what an empty cell does, what
// a good value does, and what a bad one does. The empty case is the one
// worth stating — a nullable column has to stay NULL rather than become a
// zero value, which is why the destinations are pointers to pointers.
func TestConstructorCoercions(t *testing.T) {
	t.Run("Text keeps an empty cell NULL", func(t *testing.T) {
		tbl := Table[row]{Text("A", "name", 10, dstName, "N")}

		var dst row
		if _, err := tbl.Apply(newGrid().set(1, "A", ""), 1,
			&dst); err != nil {
			t.Fatal(err)
		}
		if dst.Name != nil {
			t.Errorf("Name = %q, want nil for an empty cell", *dst.Name)
		}

		dst = row{}
		if _, err := tbl.Apply(newGrid().set(1, "A", " Widget "), 1,
			&dst); err != nil {
			t.Fatal(err)
		}
		if dst.Name == nil || *dst.Name != "Widget" {
			t.Errorf("Name = %v, want the trimmed value", dst.Name)
		}
	})

	t.Run("Text refuses an over-long value", func(t *testing.T) {
		// An error rather than a truncation, so the cell gets looked
		// at instead of being silently shortened by the driver.
		tbl := Table[row]{Text("A", "name", 5, dstName, "N")}

		var dst row
		warns, err := tbl.Apply(newGrid().set(1, "A", "far too long"),
			1, &dst)
		if err != nil {
			t.Fatal(err)
		}
		if len(warns) != 1 {
			t.Fatalf("warnings = %v, want one", warns)
		}
		if dst.Name != nil {
			t.Errorf("Name = %q, want it left unset", *dst.Name)
		}
	})

	t.Run("Int", func(t *testing.T) {
		tbl := Table[row]{Int("A", "count", dstCount, "N")}

		var dst row
		if _, err := tbl.Apply(newGrid().set(1, "A", "42"), 1,
			&dst); err != nil {
			t.Fatal(err)
		}
		if dst.Count == nil || *dst.Count != 42 {
			t.Errorf("Count = %v, want 42", dst.Count)
		}

		dst = row{}
		if _, err := tbl.Apply(newGrid().set(1, "A", ""), 1,
			&dst); err != nil {
			t.Fatal(err)
		}
		if dst.Count != nil {
			t.Errorf("Count = %v, want nil for an empty cell",
				*dst.Count)
		}
	})

	t.Run("Decimal", func(t *testing.T) {
		tbl := Table[row]{Decimal("A", "amount", dstAmount, "N")}

		var dst row
		if _, err := tbl.Apply(newGrid().set(1, "A", "1.234"), 1,
			&dst); err != nil {
			t.Fatal(err)
		}
		if dst.Amount == nil {
			t.Fatal("Amount = nil, want 1.234")
		}
		if got := dst.Amount.String(); got != "1.234" {
			t.Errorf("Amount = %s, want 1.234", got)
		}
	})

	t.Run("Date reads a serial under the carried epoch", func(t *testing.T) {
		tbl := Table[row]{Date("A", "when", dstWhen, "N")}

		g := newGrid().set(1, "A", "35000")
		var dst row
		if _, err := tbl.Apply(g, 1, &dst); err != nil {
			t.Fatal(err)
		}
		if dst.When == nil {
			t.Fatal("When = nil")
		}
		if got := dst.When.Time.Format("2006-01-02"); got !=
			"1995-10-28" {
			t.Errorf("When = %s, want 1995-10-28 under the 1900 epoch",
				got)
		}

		// The same serial, four years and a day later under 1904.
		g.date1904 = true
		dst = row{}
		if _, err := tbl.Apply(g, 1, &dst); err != nil {
			t.Fatal(err)
		}
		if got := dst.When.Time.Format("2006-01-02"); got !=
			"1999-10-29" {
			t.Errorf("When = %s, want 1999-10-29 under the 1904 epoch",
				got)
		}
	})

	t.Run("Raw trims and writes a plain string", func(t *testing.T) {
		tbl := Table[row]{Raw("A", "plain", dstPlain, "N")}

		var dst row
		if _, err := tbl.Apply(newGrid().set(1, "A", "  spaced  "), 1,
			&dst); err != nil {
			t.Fatal(err)
		}
		// A plain string, not a pointer: an absent one is "" and not
		// NULL, because these never reach the destination table.
		if dst.Plain != "spaced" {
			t.Errorf("Plain = %q, want spaced", dst.Plain)
		}
	})

	t.Run("Link reads the target and ignores the text", func(t *testing.T) {
		// The two are routinely unrelated: a column captioned "Link"
		// may display a status while the document reference lives in
		// the hyperlink underneath it.
		tbl := Table[row]{Link("A", "scan", dstTarget, "Link")}

		g := newGrid().set(1, "A", "OK").link(1, "A", "scans/7.pdf")
		var dst row
		if _, err := tbl.Apply(g, 1, &dst); err != nil {
			t.Fatal(err)
		}
		if dst.Target != "scans/7.pdf" {
			t.Errorf("Target = %q, want the hyperlink target",
				dst.Target)
		}
	})
}

// Must and WithLink are modifiers, so they have to leave everything else
// on the field alone.
func TestModifiersOnlyChangeTheirOwnFlag(t *testing.T) {
	base := Text("A", "name", 50, dstName, "Name", "Title")

	must := Must(base)
	if !must.Required {
		t.Error("Must did not set Required")
	}
	if must.Col != base.Col || must.Purpose != base.Purpose ||
		len(must.Captions) != len(base.Captions) || must.WantLink {
		t.Errorf("Must changed more than Required: %+v", must)
	}

	linked := WithLink(base)
	if !linked.WantLink {
		t.Error("WithLink did not set WantLink")
	}
	if linked.Required {
		t.Error("WithLink set Required")
	}

	// The original is untouched — they take and return a value.
	if base.Required || base.WantLink {
		t.Errorf("the original field was modified: %+v", base)
	}
}

// The override only ever forces the 1904 epoch ON. A workbook that
// declares its own setting is believed, because getting this wrong shifts
// every date by four years and a day and every resulting date still looks
// entirely plausible.
//
// Driven through the same seam a table uses, so the assertion is what a
// setter would actually see.
func TestNewSourceOnlyForcesTheEpochOn(t *testing.T) {
	for _, c := range []struct{ declared, force, want bool }{
		{declared: false, force: false, want: false},
		{declared: false, force: true, want: true},
		{declared: true, force: false, want: true},
		{declared: true, force: true, want: true},
	} {
		book := xlsxtest.WorkbookBytes(t,
			func(t *testing.T, f *excelize.File) {
				err := f.SetWorkbookProps(
					&excelize.WorkbookPropsOptions{Date1904: &c.declared})
				if err != nil {
					t.Fatal(err)
				}
				xlsxtest.SetCell(t, f, "A1", "Kode")
			})
		wb, err := xlsx.OpenBytes(book,
			xlsx.Layout{HeaderRow: 1, FirstRow: 2})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = wb.Close() })

		src := NewSource(wb, c.force)
		if got := src.Date1904(); got != c.want {
			t.Errorf("workbook says 1904: %t, forced: %t: Date1904 = %t, "+
				"want %t", c.declared, c.force, got, c.want)
		}
		if got := src.Cell(1, "A"); got != "Kode" {
			t.Errorf("A1 = %q through the source, want Kode", got)
		}
	}
}

// A padded letter reads as an empty cell on every row, since the cell
// lookup trims nothing, so Validate refuses one rather than trimming the
// typo away and passing it. A lower-case letter names the same column as
// its capital and is accepted, and the two collide as a duplicate.
func TestValidateChecksTheLetterAsWritten(t *testing.T) {
	set := func(r *row, c Cell) error { r.Plain = c.Text; return nil }

	if err := (Table[row]{Custom[row](" C", "code", set,
		"Code")}).Validate(); err == nil {
		t.Error("a padded column letter validated")
	}
	if err := (Table[row]{Custom[row]("c", "code", set,
		"Code")}).Validate(); err != nil {
		t.Errorf("a lower-case letter was refused: %v", err)
	}
	err := (Table[row]{
		Custom[row]("c", "code", set, "Code"),
		Custom[row]("C", "name", set, "Name"),
	}).Validate()
	if err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Errorf("err = %v, want \"c\" and \"C\" reported as one "+
			"column mapped twice", err)
	}
}
