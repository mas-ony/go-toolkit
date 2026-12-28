package xlsx

// Tests for archive.go: the caps on what a workbook may expand to and its
// cells may show, what is told apart from a workbook, where a sheet's XML
// is found, and the reading of it — what a cell yields and links to, what a
// sheet takes in memory and time, and a sheet that cannot be read to its
// end.

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mas-ony/go-toolkit/internal/testutil"
	"github.com/mas-ony/go-toolkit/internal/testutil/xlsxtest"
	"github.com/xuri/excelize/v2"
)

// sheetXML is where excelize writes a new file's one sheet, sharedXML the
// texts its cells share, and relsXML the relationships that say which part
// holds each sheet.
const (
	sheetXML  = "xl/worksheets/sheet1.xml"
	sharedXML = "xl/sharedStrings.xml"
	relsXML   = "xl/_rels/workbook.xml.rels"
)

// listing is the two parts that say a workbook has a sheet, as declaring
// writes them, and listingBytes what they add to an archive's sizes.
var listing = map[string]string{
	"_rels/.rels": `<Relationships><Relationship Id="rId1" ` +
		`Type="http://example.test/officeDocument" ` +
		`Target="xl/workbook.xml"/></Relationships>`,
	"xl/workbook.xml": `<workbook><sheets><sheet name="Sheet1" ` +
		`sheetId="1" r:id="rId1"/></sheets></workbook>`,
}

var listingBytes = uint64(
	len(listing["_rels/.rels"]) + len(listing["xl/workbook.xml"]))

// fixtureBytes is the fixture as an upload would hold it: in memory.
func fixtureBytes(t *testing.T) []byte {
	t.Helper()
	return xlsxtest.WorkbookBytes(t, fillFixture)
}

// replaced returns book with the one occurrence of old in its entry
// named entry replaced by with, and each of extra added as an entry of
// its own. It fails the test unless old occurs in that entry exactly
// once, so a change to the fixture cannot quietly leave the edit undone.
func replaced(
	t *testing.T, book []byte,
	entry, old, with string, extra ...string,
) []byte {
	t.Helper()
	return xlsxtest.Rebuild(t, book, func(name, content string) string {
		if name != entry {
			return content
		}
		if n := strings.Count(content, old); n != 1 {
			t.Fatalf("%s holds %q %d times, want once:\n%s",
				entry, old, n, content)
		}
		return strings.Replace(content, old, with, 1)
	}, extra...)
}

// openExcelize opens book with excelize, whose reading is what this
// package's is held against, and closes it when the test ends.
func openExcelize(t *testing.T, book []byte) *excelize.File {
	t.Helper()
	f, err := excelize.OpenReader(bytes.NewReader(book))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// withRows returns a workbook of one filled cell, A1 holding text as a
// shared text, with rows, the XML of further ones, after it.
func withRows(t *testing.T, text, rows string) []byte {
	t.Helper()
	book := xlsxtest.WorkbookBytes(t, func(t *testing.T, f *excelize.File) {
		xlsxtest.SetCell(t, f, "A1", "teks")
	})
	book = replaced(t, book, sharedXML, "teks", text)
	return replaced(t, book, sheetXML, "</sheetData>", rows+"</sheetData>")
}

// declaring builds a workbook's archive in which each sheet declares one
// of sizes as its uncompressed size. The bytes are not there to back
// the claim: inspect holds the cap against the directory alone, and the
// directory is what makes it. The parts that list the sheet are real,
// and count towards the sum with the rest.
func declaring(t *testing.T, sizes ...uint64) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range listing {
		xlsxtest.WriteEntry(t, zw, name, content)
	}
	for i, size := range sizes {
		w, err := zw.CreateRaw(&zip.FileHeader{
			Name:   fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1),
			Method: zip.Deflate,

			CompressedSize64:   1,
			UncompressedSize64: size,
		})
		if err == nil {
			_, err = w.Write([]byte{0})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The sum of the declared sizes is held against MaxUnzippedBytes: at the
// cap a workbook passes, one byte over it is refused, in one part or
// across several, and a size near the top of uint64 cannot wrap the sum
// back under the cap. The archives claim far more than 30 times their
// size, so the ratio is off here, to test the cap alone.
func TestInspectHoldsTheDirectoryAgainstTheCap(t *testing.T) {
	testutil.Set(t, &MaxUnzippedRatio, 0)
	// room is what the cap leaves the sheets once the parts that list
	// them are counted, and half and rest are that in two.
	room := uint64(MaxUnzippedBytes) - listingBytes
	half := room / 2
	rest := room - half
	for _, c := range []struct {
		name    string
		sizes   []uint64
		refused bool
	}{
		{"at the cap", []uint64{room}, false},
		{"one byte over", []uint64{room + 1}, true},
		{"two parts at the cap", []uint64{half, rest}, false},
		{"two parts and a byte", []uint64{half, rest + 1}, true},
		{"a sum that wraps", []uint64{half, math.MaxUint64 - 9}, true},
		{"a size no int64 holds", []uint64{1 << 63}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			data := declaring(t, c.sizes...)
			_, err := inspect(bytes.NewReader(data), int64(len(data)))
			switch {
			case !c.refused:
				if err != nil {
					t.Errorf("refused: %v", err)
				}
			case !errors.Is(err, ErrTooLarge) ||
				!strings.Contains(err.Error(), "more than 1 GiB"):
				t.Errorf("answered %v, want ErrTooLarge naming the "+
					"1 GiB cap", err)
			}
		})
	}
}

// The refusal names the cap as it is set, in the largest unit that
// divides it, and in bytes when none does. A cap rounded to whole
// mebibytes would name one under a mebibyte as 0 MiB, a limit nobody
// set. The ratio is off, as above.
func TestInspectNamesTheCapExactly(t *testing.T) {
	testutil.Set(t, &MaxUnzippedRatio, 0)
	for limit, want := range map[int64]string{
		1500:     "more than 1500 bytes",
		64 << 10: "more than 64 KiB",
		3 << 20:  "more than 3 MiB",
	} {
		testutil.Set(t, &MaxUnzippedBytes, limit)
		data := declaring(t, uint64(limit))
		_, err := inspect(bytes.NewReader(data), int64(len(data)))
		if !errors.Is(err, ErrTooLarge) ||
			!strings.Contains(err.Error(), want) {
			t.Errorf("a cap of %d answered %v, want ErrTooLarge "+
				"naming %q", limit, err, want)
		}
	}
}

// Caps of zero are no cap. What stays refused is a size no int64 holds,
// which is not a matter of policy: no workbook has it.
func TestInspectWithoutACap(t *testing.T) {
	old := MaxUnzippedBytes
	testutil.Set(t, &MaxUnzippedBytes, 0)
	testutil.Set(t, &MaxUnzippedRatio, 0)

	over := declaring(t, uint64(old)+1)
	if _, err := inspect(
		bytes.NewReader(over), int64(len(over))); err != nil {
		t.Errorf("a workbook over the default cap was refused: %v", err)
	}
	huge := declaring(t, 1<<63)
	_, err := inspect(bytes.NewReader(huge), int64(len(huge)))
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("a size no int64 holds answered %v, want ErrTooLarge",
			err)
	}
}

// The sum of the declared sizes is held against MaxUnzippedRatio times
// the archive's own size, when that is below MaxUnzippedBytes: at it a
// workbook passes, and one byte over it is refused, naming the ratio. A
// declared size under 4 GiB does not change the archive's length, so
// one built declaring nothing measures every other.
func TestInspectHoldsTheDirectoryAgainstItsSize(t *testing.T) {
	size := len(declaring(t, 0))
	room := uint64(size)*uint64(MaxUnzippedRatio) - listingBytes
	for _, c := range []struct {
		name    string
		size    uint64
		refused bool
	}{
		{"at the ratio", room, false},
		{"one byte over", room + 1, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			data := declaring(t, c.size)
			if len(data) != size {
				t.Fatalf("archive is %d bytes, want %d", len(data), size)
			}
			_, err := inspect(bytes.NewReader(data), int64(len(data)))
			switch {
			case !c.refused:
				if err != nil {
					t.Errorf("refused: %v", err)
				}
			case !errors.Is(err, ErrTooLarge) ||
				!strings.Contains(err.Error(), "30 times its own size"):
				t.Errorf("answered %v, want ErrTooLarge naming the "+
					"ratio", err)
			}
		})
	}
}

// Content that is no ZIP archive is no workbook, whatever its name was:
// nothing at all, a CSV export, and a workbook cut short. So is an
// archive that holds no sheet, which is what a .docx is.
func TestOpenBytesTellsWhatIsNoWorkbook(t *testing.T) {
	book := fixtureBytes(t)
	var docx bytes.Buffer
	zw := zip.NewWriter(&docx)
	xlsxtest.WriteEntry(t, zw, "word/document.xml", "")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	for name, data := range map[string][]byte{
		"nothing":            nil,
		"a csv export":       []byte("No,Tanggal\n1,2026-08-31\n"),
		"a truncated upload": book[:len(book)/2],
		"another archive":    docx.Bytes(),
	} {
		t.Run(name, func(t *testing.T) {
			wb, err := OpenBytes(data, fixtureLayout())
			if !errors.Is(err, ErrNotWorkbook) {
				t.Fatalf("answered %v, want ErrNotWorkbook", err)
			}
			if wb != nil {
				t.Error("a File was returned beside the error")
			}
		})
	}
}

// The same refusals reach a caller of Open, under the file's path.
func TestOpenTellsWhatIsNoWorkbook(t *testing.T) {
	path := testutil.TempFile(t, "export.xlsx", []byte("a,b\n1,2\n"))
	_, err := Open(path, fixtureLayout())
	if !errors.Is(err, ErrNotWorkbook) ||
		!strings.Contains(err.Error(), path) {
		t.Errorf("answered %v, want ErrNotWorkbook naming %s", err, path)
	}

	testutil.Set(t, &MaxUnzippedBytes, 16)
	if _, err := Open(writeFixture(t), fixtureLayout()); !errors.Is(
		err, ErrTooLarge) {
		t.Errorf("a workbook over the cap answered %v, want "+
			"ErrTooLarge", err)
	}
}

// The part a sheet is in is found by the sheet's name, through the
// workbook's own relationships, and in any letter case, as excelize
// finds it.
func TestSheetPartIsFoundByName(t *testing.T) {
	book := xlsxtest.WorkbookBytes(t, func(t *testing.T, f *excelize.File) {
		if _, err := f.NewSheet("Catatan"); err != nil {
			t.Fatal(err)
		}
		for sheet, text := range map[string]string{
			xlsxtest.Sheet: "pertama", "Catatan": "kedua",
		} {
			if err := f.SetCellValue(sheet, "A1", text); err != nil {
				t.Fatal(err)
			}
		}
	})
	arc, err := inspect(bytes.NewReader(book), int64(len(book)))
	if err != nil {
		t.Fatal(err)
	}

	for sheet, want := range map[string]string{
		xlsxtest.Sheet: sheetXML,
		"Catatan":      "xl/worksheets/sheet2.xml",
		"CATATAN":      "xl/worksheets/sheet2.xml",
	} {
		part := arc.part(sheet)
		if part == nil || part.Name != want {
			t.Errorf("sheet %q was found in %v, want %s",
				sheet, part, want)
		}
	}
	if part := arc.part("Lampiran"); part != nil {
		t.Errorf("a sheet the workbook lacks was found in %s",
			part.Name)
	}
}

// A relationship may give a sheet's part from the root of the package,
// or by a path that leaves the workbook's folder and comes back, and the
// sheet is read through either.
func TestSheetPartIsFoundThroughAnyTarget(t *testing.T) {
	const written = `Target="worksheets/sheet1.xml"`
	for _, target := range []string{
		"/xl/worksheets/sheet1.xml", "../xl/worksheets/sheet1.xml",
	} {
		book := replaced(t, fixtureBytes(t), relsXML, written,
			`Target="`+target+`"`)
		wb := openBytes(t, book, fixtureLayout())
		if got := wb.RowCount(); got != 12 {
			t.Errorf("%s: %d rows were read, want 12", target, got)
		}
	}
}

// One character XML does not allow, or an end that is missing, and the
// sheet cannot be read past it. Excelize takes that for the end of the
// sheet and returns the rows above it with no error. Open refuses the
// workbook, by either door, saying how far it reads, wherever in the rows
// the fault is: in front of one, or inside the last.
func TestOpenRefusesASheetItCannotReadToItsEnd(t *testing.T) {
	for _, c := range []struct {
		name, old, with string
		read            int
	}{
		{"in front of row 10", `<row r="10"`, "\x0b" + `<row r="10"`, 9},
		{"inside the last row", `<c r="B12"`, "\x0b" + `<c r="B12"`, 11},
		{"no end to the rows", `</sheetData>`, ``, 12},
	} {
		book := replaced(t, fixtureBytes(t), sheetXML, c.old, c.with)
		path := testutil.TempFile(t, "cut.xlsx", book)
		_, fromFile := Open(path, fixtureLayout())
		_, fromMemory := OpenBytes(book, fixtureLayout())
		for door, err := range map[string]error{
			"Open": fromFile, "OpenBytes": fromMemory,
		} {
			te, ok := errors.AsType[*TruncatedError](err)
			if !ok {
				t.Errorf("%s: %s answered %v, want a *TruncatedError",
					c.name, door, err)
				continue
			}
			if te.Sheet != xlsxtest.Sheet || te.Read != c.read {
				t.Errorf("%s: %s read sheet %q to row %d, want %q to %d",
					c.name, door, te.Sheet, te.Read, xlsxtest.Sheet, c.read)
			}
			want := fmt.Sprintf(`sheet "Sheet1" could be read only to `+
				`row %d: XML syntax error`, c.read)
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %s: the message lacks %q:\n%v", c.name, door,
					want, err)
			}
		}
	}
}

// A row or a cell that says it is where no sheet reaches, or nowhere at
// all, fails the sheet by name rather than being left out of it. So does
// one that does not say, and comes after the last column.
func TestOpenReportsAPlaceNoSheetHas(t *testing.T) {
	for old, with := range map[string]string{
		`<c r="B10"`:  `<c r="10B"`,
		`<c r="B9"`:   `<c r="XFE9"`,
		`<row r="12"`: `<row r="1048577"`,
		`</sheetData>`: `<row>` + strings.Repeat(`<c/>`, 16_385) +
			`</row></sheetData>`,
	} {
		book := replaced(t, fixtureBytes(t), sheetXML, old, with)
		wb, err := OpenBytes(book, fixtureLayout())
		if err == nil || wb != nil {
			t.Errorf("%s: answered %v and %v, want an error", with, wb, err)
			continue
		}
		if !strings.Contains(err.Error(), `reading sheet "Sheet1"`) {
			t.Errorf("%s: the error does not name the sheet: %v", with, err)
		}
	}
}

// What makes no sense in a damaged workbook is passed over, and the cell
// after it is still read: a row numbered 0, which is the next one, a
// shared text past the last or before the first, and an inline text that
// is not there.
func TestOpenPassesOverWhatMakesNoSense(t *testing.T) {
	for _, row := range []string{
		`<row r="0"><c/>`,
		`<row r="2"><c t="s"><v>1</v></c>`,
		`<row r="2"><c t="s"><v>-1</v></c>`,
		`<row r="2"><c t="inlineStr"/>`,
	} {
		wb := openBytes(t, withRows(t, "x", row+`<c><v>7</v></c></row>`),
			Layout{HeaderRow: 1, FirstRow: 2})
		if a, b := wb.Cell(2, "A"), wb.Cell(2, "B"); a != "" || b != "7" {
			t.Errorf("%s: A2 = %q and B2 = %q, want nothing and 7", row, a,
				b)
		}
	}
}

// A sheet the workbook does not list is refused by name.
func TestOpenRefusesASheetTheWorkbookLacks(t *testing.T) {
	_, err := OpenBytes(fixtureBytes(t), Layout{Sheet: "Lampiran"})
	if err == nil || !strings.Contains(err.Error(), "Lampiran") {
		t.Errorf("answered %v, want an error naming the sheet", err)
	}
}

// Open reads what excelize reads, cell for cell: a number, a date and a
// boolean as stored, a text shared or inline, whole or in runs, with its
// escapes decoded, a formula by its cached result, and a cell pointing at
// a shared text that is not there as empty. Excelize's own rows are what
// the reading is held against, in UTF-8 and in an encoding the sheet's XML
// names itself.
func TestOpenReadsWhatExcelizeReads(t *testing.T) {
	book := xlsxtest.WorkbookBytes(t, func(t *testing.T, f *excelize.File) {
		date, err := f.NewStyle(&excelize.Style{NumFmt: 14})
		if err != nil {
			t.Fatal(err)
		}
		for cell, value := range map[string]any{
			"A1": "Kode", "C1": " berspasi ", "A2": 1250000, "B2": 0.1,
			"C2": true, "D2": 35000, "A4": "baris 1\r\nbaris 2",
			"B4": "Kode", "C4": "harfiah _x000D_", "E4": "漢字 😀 <&>",
		} {
			xlsxtest.SetCell(t, f, cell, value)
		}
		if err := errors.Join(
			f.SetCellStyle(xlsxtest.Sheet, "D2", "D2", date),
			f.SetCellRichText(xlsxtest.Sheet, "D4", []excelize.RichTextRun{
				{Text: "tebal ", Font: &excelize.Font{Bold: true}},
				{Text: "biasa"},
			}),
			f.SetCellFormula(xlsxtest.Sheet, "F4", "A2*2"),
		); err != nil {
			t.Fatal(err)
		}
	})
	book = replaced(t, book, sheetXML, "</sheetData>", `<row r="7">`+
		`<c r="A7" t="inlineStr"><is><t>sebaris é</t></is></c>`+
		`<c r="B7" t="inlineStr"><is><r><t>dua </t></r>`+
		`<r><t>potong_x000A_</t></r></is></c>`+
		`<c r="C7" t="str"><f>A1</f><v>hasil_x000D_</v></c>`+
		`<c r="D7" t="e"><v>#N/A</v></c>`+
		`<c r="E7" t="s"><v>999</v></c>`+
		`<c t="d"><v>2026-01-02T00:00:00</v></c></row>`+
		`<row><c><v>tanpa alamat</v></c></row></sheetData>`)

	for name, book := range map[string][]byte{
		"UTF-8": book,
		"ISO-8859-1": replaced(t, book, sheetXML,
			`encoding="UTF-8"`, `encoding="ISO-8859-1"`),
	} {
		want, err := openExcelize(t, book).GetRows(xlsxtest.Sheet,
			excelize.Options{RawCellValue: true})
		if err != nil || len(want) != 8 {
			t.Fatalf("%s: excelize answered %d rows and %v, want 8",
				name, len(want), err)
		}

		wb := openBytes(t, book, Layout{HeaderRow: 1, FirstRow: 2})
		if wb.RowCount() != len(want) {
			t.Errorf("%s: RowCount = %d, want %d", name, wb.RowCount(),
				len(want))
		}
		for i, cells := range want {
			for j, text := range cells {
				col, err := excelize.ColumnNumberToName(j + 1)
				if err != nil {
					t.Fatal(err)
				}
				if got := wb.Cell(i+1, col); got != text {
					t.Errorf("%s: %s%d = %q, excelize reads %q", name,
						col, i+1, got, text)
				}
			}
		}
	}
}

// A cell is where it says it is, whatever order the XML has the rows and
// the cells of a row in, and one outside any row is nowhere.
func TestOpenPutsACellWhereItSaysItIs(t *testing.T) {
	book := withRows(t, "Kode", `<c r="B9"><v>9</v></c>`+
		`<row r="5"><c r="C5"><v>3</v></c><c r="A5"><v>1</v></c></row>`+
		`<row r="3"><c r="B3"><v>2</v></c></row>`)

	wb := openBytes(t, book, Layout{HeaderRow: 1, FirstRow: 2})
	for _, c := range []struct {
		row       int
		col, want string
	}{
		{1, "A", "Kode"}, {3, "B", "2"}, {5, "A", "1"}, {5, "B", ""},
		{5, "C", "3"}, {9, "B", ""},
	} {
		if got := wb.Cell(c.row, c.col); got != c.want {
			t.Errorf("%s%d = %q, want %q", c.col, c.row, got, c.want)
		}
	}
	if wb.RowCount() != 5 {
		t.Errorf("RowCount = %d, want 5", wb.RowCount())
	}
}

// What a sheet takes in memory follows from what its file holds. Each of
// these is a few kilobytes that excelize's reading of the rows turned into
// hundreds of megabytes: rows filled in the last column alone, one long
// text that a thousand cells share, and a text of escapes, decoded again
// for every cell that shows it. The ratio is off, since a sender can pay
// it with bytes that do not compress.
func TestOpenTakesWhatTheFileHolds(t *testing.T) {
	testutil.Set(t, &MaxUnzippedRatio, 0)

	var last, wide, tall strings.Builder
	for row := 2; row <= 1001; row++ {
		fmt.Fprintf(&last, `<row r="%d"><c r="XFD%d"><v>1</v></c></row>`,
			row, row)
	}
	wide.WriteString(`<row r="2">`)
	wide.WriteString(strings.Repeat(`<c t="s"><v>0</v></c>`, 1000))
	wide.WriteString(`</row>`)
	tall.WriteString(strings.Repeat(
		`<row><c t="s"><v>0</v></c></row>`, 1000))

	for _, c := range []struct {
		name, text, rows string
		row              int
		col, want        string
	}{
		{"the last column alone", "x", last.String(), 1001, "XFD", "1"},
		{"one text in a wide row", strings.Repeat("a", 200_000),
			wide.String(), 2, "ALL", strings.Repeat("a", 200_000)},
		{"a text of escapes", strings.Repeat("_x000D_", 28_000),
			tall.String(), 1001, "A", strings.Repeat("\r", 28_000)},
	} {
		book := withRows(t, c.text, c.rows)

		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		wb := openBytes(t, book, Layout{HeaderRow: 1, FirstRow: 2})
		runtime.ReadMemStats(&after)

		if wb.Cell(c.row, c.col) != c.want {
			t.Errorf("%s: %s%d was not read", c.name, c.col, c.row)
		}
		const most = 100 << 20
		if got := after.TotalAlloc - before.TotalAlloc; got > most {
			t.Errorf("%s: opening %d bytes took %d MiB, want no more "+
				"than %d", c.name, len(book), got>>20, most>>20)
		}
	}
}

// Nor can a sender make a small file slow. Each of these took excelize, or
// this package before it, seconds or hundreds of megabytes: one row named
// again and again, rows inside rows, sheets and relationships that all
// carry one id, sheets that all carry one long target, and styles by the
// hundred thousand. The ratio is off, as above.
func TestOpenIsQuickWithAnyFile(t *testing.T) {
	testutil.Set(t, &MaxUnzippedRatio, 0)

	const bookXML = "xl/workbook.xml"
	book := fixtureBytes(t)
	listed := replaced(t, book, bookXML, "</sheets>",
		strings.Repeat(`<sheet r:id="x"/>`, 4000)+"</sheets>")
	for name, crafted := range map[string][]byte{
		"one row a hundred thousand times": withRows(t, "x",
			strings.Repeat(`<row r="2"><c r="B2"><v>1</v></c></row>`,
				100_000)),
		"rows inside rows": withRows(t, "x",
			strings.Repeat(`<row r="2">`, 1000)+
				strings.Repeat(`<c><v>1</v></c>`, 4000)+
				strings.Repeat(`</row>`, 1000)),
		"sheets of one long target": replaced(t,
			replaced(t, book, relsXML, `Target="worksheets/`,
				`Target="`+strings.Repeat("a/../", 12_000)+"worksheets/"),
			bookXML, "</sheets>",
			strings.Repeat(`<sheet r:id="rId1"/>`, 20_000)+"</sheets>"),
		"sheets and relationships of one id": replaced(t, listed, relsXML,
			"</Relationships>", strings.Repeat(
				`<Relationship Id="x" Target="y"/>`, 4000)+
				"</Relationships>"),
		"half a million styles": replaced(t, book, "xl/styles.xml",
			"</cellXfs>", strings.Repeat("<xf/>", 500_000)+"</cellXfs>"),
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		openBytes(t, crafted, fixtureLayout())
		took := time.Since(start)
		runtime.ReadMemStats(&after)

		// Above what each takes, and far below what each took.
		const most = 200 << 20
		got := after.TotalAlloc - before.TotalAlloc
		if got > most || took > 5*time.Second {
			t.Errorf("%s: opening %d bytes took %v and %d MiB",
				name, len(crafted), took, got>>20)
		}
	}
}

// Any number of cells can share one text, so what they show together is
// capped: at the cap a sheet is read, and past it the workbook is refused.
// A small file may show thirty megabytes, and a larger one ten times what
// it expands to.
func TestOpenCapsTheTextCellsShow(t *testing.T) {
	// showing returns a workbook of cells that each show the same 100,000
	// characters: A1, and the rows under it.
	showing := func(cells int) []byte {
		return withRows(t, strings.Repeat("a", 100_000), strings.Repeat(
			`<row><c t="s"><v>0</v></c></row>`, cells-1))
	}
	filler := make([]byte, 2<<20) // random, so that it does not compress
	_, _ = rand.NewChaCha8([32]byte{}).Read(filler)
	larger := replaced(t, showing(315), sheetXML, "<sheetData>",
		"<!--"+hex.EncodeToString(filler)+"--><sheetData>")

	for _, c := range []struct {
		name         string
		book         []byte
		bytes, ratio int64
		refusal      string // "" when the workbook is read
	}{
		{"at the cap", showing(10), 1_000_000, 0, ""},
		{"a byte past it", showing(10), 999_999, 0, "999999 bytes"},
		{"30 MiB", showing(314), 1 << 30, 30, ""},
		{"past 30 MiB", showing(315), 1 << 30, 30,
			"more than 10 times its own size"},
		{"as much in a larger file", larger, 1 << 30, 30, ""},
	} {
		testutil.Set(t, &MaxUnzippedBytes, c.bytes)
		testutil.Set(t, &MaxUnzippedRatio, c.ratio)
		_, err := OpenBytes(c.book, Layout{HeaderRow: 1})
		if c.refusal == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if !errors.Is(err, ErrTooLarge) ||
			!strings.Contains(err.Error(), "the text its cells show") ||
			!strings.Contains(err.Error(), c.refusal) {
			t.Errorf("%s: answered %v, want ErrTooLarge saying %q", c.name,
				err, c.refusal)
		}
	}
}

// The merged ranges are the ones excelize reports once it has built its
// model of the sheet, which is what Open never asks it for.
func TestReadSheetReadsTheMergesExcelizeReports(t *testing.T) {
	book := fixtureBytes(t)
	cells, err := openExcelize(t, book).GetMergeCells(xlsxtest.Sheet)
	if err != nil {
		t.Fatal(err)
	}
	want := map[cellRange]bool{}
	for _, mc := range cells {
		r, ok := parseRange(mc[0])
		if !ok {
			t.Fatalf("excelize reports the merge %q", mc[0])
		}
		r.text = mc.GetCellValue()
		want[r] = true
	}

	got := map[cellRange]bool{}
	for _, r := range openBytes(t, book, fixtureLayout()).merges {
		got[r] = true
	}
	if len(want) != 3 || !maps.Equal(got, want) {
		t.Errorf("readSheet read %v, excelize reports %v", got, want)
	}
}

// Hyperlink answers what excelize answers, for every cell of a sheet that
// carries each kind of link: to a file, on one cell and on a block, into
// the workbook, by a formula, by a formula that cells share or that a
// merged block holds, and a link of an id nothing explains, under which
// the formula counts.
func TestHyperlinkReadsWhatExcelizeReads(t *testing.T) {
	book := xlsxtest.WorkbookBytes(t, func(t *testing.T, f *excelize.File) {
		setLink(t, f, "A1", `scans\satu dua.pdf`)
		setLink(t, f, "A2", " spasi.pdf ")
		kind, block := excelize.STCellFormulaTypeShared, "C1:C3"
		if err := errors.Join(
			f.SetCellHyperLink(xlsxtest.Sheet, "A3", "Sheet1!B2",
				"Location"),
			f.SetCellFormula(xlsxtest.Sheet, "C1",
				`HYPERLINK("bersama.pdf",A1)`,
				excelize.FormulaOpts{Type: &kind, Ref: &block}),
		); err != nil {
			t.Fatal(err)
		}
		setFormula(t, f, "B1", `=HYPERLINK("rumus.pdf","1")`)
		setFormula(t, f, "B2", `HYPERLINK(A1,"dihitung")`)
		setFormula(t, f, "B3", `HYPERLINK("tertutup.pdf","3")`)
		setFormula(t, f, "B5", `HYPERLINK("gabung.pdf","5")`)
		xlsxtest.MergeCell(t, f, "B5", "C6")
		setFormula(t, f, "E1", `HYPERLINK("tetap.pdf","1")`)
	})
	book = replaced(t, book, sheetXML, "</hyperlinks>",
		`<hyperlink ref="B3:D5" r:id="rId1"/>`+
			`<hyperlink ref="E1" r:id="rId99"/>`+
			`<hyperlink ref="E2" location="Sheet1!A1" r:id="rId1"/>`+
			`<hyperlink ref="bukan sel" r:id="rId1"/></hyperlinks>`)

	reference := openExcelize(t, book)
	excelizeReads := func(cell string) string {
		_, target, err := reference.GetCellHyperLink(xlsxtest.Sheet, cell)
		if target = strings.TrimSpace(target); err == nil && target != "" {
			return target
		}
		formula, err := reference.GetCellFormula(xlsxtest.Sheet, cell)
		if err != nil {
			t.Fatal(err)
		}
		return hyperlinkFormulaTarget(formula)
	}
	wb := openBytes(t, book, fixtureLayout())
	linked := 0
	for row := 1; row <= 7; row++ {
		for _, col := range []string{"A", "B", "C", "D", "E", "F"} {
			cell := fmt.Sprintf("%s%d", col, row)
			want := excelizeReads(cell)
			if want != "" {
				linked++
			}
			if got := wb.Hyperlink(row, col); got != want {
				t.Errorf("%s links to %q, excelize reads %q", cell, got,
					want)
			}
		}
	}
	if linked != 19 {
		t.Errorf("%d cells carry a link, want 19 to compare", linked)
	}
}

// A workbook counts dates from 1904 when it says so, in either spelling
// XML has of true: "1" is Excel's, and "true" excelize's.
func TestTheEpochIsReadInEitherSpelling(t *testing.T) {
	book := fixtureBytes(t)
	for said, want := range map[string]bool{
		`date1904="1"`: true, `date1904="true"`: true,
		`date1904="0"`: false, `date1904="entah"`: false, ``: false,
	} {
		wb := openBytes(t, replaced(t, book, "xl/workbook.xml",
			"<workbookPr", "<workbookPr "+said), fixtureLayout())
		if wb.Date1904() != want {
			t.Errorf("workbookPr with %q: Date1904 = %t, want %t", said,
				wb.Date1904(), want)
		}
	}
}
