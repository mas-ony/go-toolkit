package xlsx

// Tests for archive.go: the cap on what a workbook may expand to, what
// is told apart from a workbook, where a sheet's XML is found, and the
// reading of it — what a cell yields, what a sheet takes in memory, and
// a sheet that cannot be read to its end.

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"testing"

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
//
// The last two cases are the reason the check cannot be left to
// excelize. It adds the sizes up as int64, where a size of 2^63 or more
// is negative: the sum goes DOWN, its limit passes, and the allocation
// sized by that number panics.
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

// Caps of zero are no cap of this package's own. What stays refused is
// the size excelize cannot add up, which is not a matter of policy.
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
// or by a path that leaves the workbook's folder and comes back, and
// excelize follows either. The part has to be found the same way here, or
// such a sheet could not be read.
func TestSheetPartIsFoundThroughAnyTarget(t *testing.T) {
	const written = `Target="worksheets/sheet1.xml"`
	for _, target := range []string{
		"/xl/worksheets/sheet1.xml", "../xl/worksheets/sheet1.xml",
	} {
		book := replaced(t, fixtureBytes(t), relsXML, written,
			`Target="`+target+`"`)

		// The premise: excelize reads the sheet through this target.
		wb, err := OpenBytes(book, fixtureLayout())
		if err != nil {
			t.Fatalf("%s: OpenBytes: %v", target, err)
		}
		rows := wb.RowCount()
		_ = wb.Close()

		arc, err := inspect(bytes.NewReader(book), int64(len(book)))
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		found := "no part"
		if part := arc.part(xlsxtest.Sheet); part != nil {
			found = part.Name
		}
		if rows != 12 || found != sheetXML {
			t.Errorf("%s: %d rows were read and the sheet found in %s, "+
				"want 12 rows and %s", target, rows, found, sheetXML)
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
// all, fails the sheet by name rather than being left out of it.
func TestOpenReportsAPlaceNoSheetHas(t *testing.T) {
	for old, with := range map[string]string{
		`<c r="B10"`:  `<c r="10B"`,
		`<c r="B9"`:   `<c r="XFE9"`,
		`<row r="12"`: `<row r="1048577"`,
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
		f, err := excelize.OpenReader(bytes.NewReader(book))
		if err != nil {
			t.Fatal(err)
		}
		want, err := f.GetRows(xlsxtest.Sheet,
			excelize.Options{RawCellValue: true})
		_ = f.Close()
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

// The merged ranges are the ones excelize reports once it has built its
// model of the sheet, which is what Open never asks it for.
func TestReadSheetReadsTheMergesExcelizeReports(t *testing.T) {
	book := fixtureBytes(t)

	f, err := excelize.OpenReader(bytes.NewReader(book))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	cells, err := f.GetMergeCells(xlsxtest.Sheet)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, mc := range cells {
		want = append(want, mc[0])
	}

	arc, err := inspect(bytes.NewReader(book), int64(len(book)))
	if err != nil {
		t.Fatal(err)
	}
	_, got, err := arc.readSheet(xlsxtest.Sheet)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	slices.Sort(got)
	if len(want) != 3 || !slices.Equal(got, want) {
		t.Errorf("readSheet read %q, excelize reports %q", got, want)
	}
}
