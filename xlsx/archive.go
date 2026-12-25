package xlsx

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/mas-ony/go-toolkit/internal/bytesize"
	"github.com/xuri/excelize/v2"
	"golang.org/x/net/html/charset"
)

// listedSheet is one sheet the workbook lists: its name, and the entry
// its XML is in, which is nil when the package holds no such entry.
type listedSheet struct {
	name string
	part *zip.File
}

// relationships is the content of a .rels part: what each id used in
// the part beside it points at.
type relationships struct {
	Items []struct {
		ID     string `xml:"Id,attr"`
		Type   string `xml:"Type,attr"`
		Target string `xml:"Target,attr"`
	} `xml:"Relationship"`
}

// archive is the ZIP package a workbook is stored as, read beside
// excelize for what excelize does not report, or reports at too high a
// price: what the package would expand to, whether it carries macros,
// and what a sheet holds and merges; see readSheet for that price.
type archive struct {
	// parts holds the package's entries by name, as partName spells
	// one. Of two entries sharing a name the later is kept, which is
	// the one excelize reads.
	parts map[string]*zip.File

	// sheets lists the workbook's sheets in the workbook's own order.
	sheets []listedSheet

	// macros reports that the package carries a VBA project: the entry
	// one is kept in by custom, xl/vbaProject.bin, or a part under any
	// name that the workbook's relationships say is one.
	macros bool
}

// sheetCell is a cell as a sheet's XML stores it.
type sheetCell struct {
	Ref     string    `xml:"r,attr"`
	Type    string    `xml:"t,attr"`
	Formula *struct{} `xml:"f"`
	Value   string    `xml:"v"`
	Inline  *cellText `xml:"is"`
}

// cellText is a text as a workbook stores it: whole, or in runs that
// each have a format of their own.
type cellText struct {
	Whole string `xml:"t"`
	Runs  []struct {
		Text string `xml:"t"`
	} `xml:"r"`
}

// TruncatedError is the refusal of a sheet whose XML stops being
// readable before its end. The rows above the fault were read and the
// rows below it were not, so the grid would have been a part of the
// sheet passed off as all of it.
//
// It is a type, as LayoutError is, so a caller can say how far the
// reading got in words of its own.
type TruncatedError struct {
	// Sheet is the sheet that was being read.
	Sheet string

	// Read is the last row that was read to its end.
	Read int

	// Err is the fault in the XML after that row.
	Err error
}

// maxPartBytes bounds the reading of the small parts that say which
// entry holds a sheet.
const maxPartBytes = 16 << 20

// errNoSheet is ErrNotWorkbook for an archive whose workbook lists no
// sheet. inspect returns it when the archive's own listing is empty and
// load when excelize's is, so both readings refuse in one wording.
var errNoSheet = fmt.Errorf("%w: it holds no sheet", ErrNotWorkbook)

// MaxUnzippedBytes caps what a workbook may expand to: the sum of the
// uncompressed sizes its ZIP directory declares, 1 GiB unless a caller
// sets another. Zero or negative disables the cap and leaves
// excelize's own, 16 GB.
//
// Excelize unpacks every part of a workbook, into memory or, for a
// large sheet, into a temporary file. DEFLATE reaches a thousand to
// one, so without a cap a few megabytes of upload can ask for all of
// that. A workbook compresses seven to twenty times, which puts 1 GiB
// far above what one of a size worth sending expands to.
//
// The cap is held against the directory before excelize is handed the
// workbook, and nothing is unpacked for it. The declared sizes can be
// trusted that far: archive/zip, which excelize reads through, fails
// an entry that yields more than it declared.
//
// It is a variable for the reason fileutil's limits are: the right
// number differs per caller. Assign it at startup, since it is read
// without synchronisation.
var MaxUnzippedBytes int64 = 1 << 30

// MaxUnzippedRatio caps what a workbook may expand to by its own size:
// the declared sizes may sum to at most this many times the bytes of
// the archive, 30 unless a caller sets another, whichever of this and
// MaxUnzippedBytes is lower. Zero or negative disables it.
//
// MaxUnzippedBytes alone lets a 2 MB upload unzip to 300 MiB of sheet,
// which takes about half a minute to read. Workbooks that Excel and
// excelize write compress seven to twenty times, so 30 passes them and
// makes a sender pay in bytes for the work it asks for.
// It is read as MaxUnzippedBytes is, so assign it at startup too.
var MaxUnzippedRatio int64 = 30

// Errors returned by Open and OpenBytes.
var (
	// ErrNotWorkbook means the content is not a workbook this package
	// reads. It is not a ZIP archive, which is what a legacy .xls, an
	// encrypted workbook and an HTML or CSV export all are not, or it
	// is an archive whose workbook lists no sheet, which is what any
	// other kind of document is.
	ErrNotWorkbook = errors.New("not an .xlsx workbook")

	// ErrTooLarge means the workbook would expand past
	// MaxUnzippedBytes, or past MaxUnzippedRatio times its own size.
	ErrTooLarge = errors.New("workbook too large")
)

// partName returns the name of a ZIP entry as entries are matched:
// with forward slashes, no leading one, and in lower case.
func partName(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	return strings.ToLower(strings.TrimPrefix(name, "/"))
}

// decodePart decodes the XML of a ZIP entry into v and reports whether
// it could.
func decodePart(part *zip.File, v any) bool {
	if part == nil {
		return false
	}
	rc, err := part.Open()
	if err != nil {
		return false
	}
	defer func() { _ = rc.Close() }()

	limited := io.LimitReader(rc, maxPartBytes)
	return newDecoder(limited).Decode(v) == nil
}

// newDecoder returns a decoder of the XML r holds, in whatever encoding
// the XML declares.
func newDecoder(r io.Reader) *xml.Decoder {
	d := xml.NewDecoder(r)
	d.CharsetReader = charset.NewReaderLabel
	return d
}

// attr returns the value of the named attribute of a start tag, or ""
// when the tag has none.
func attr(tag xml.StartElement, name string) string {
	for _, a := range tag.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// inspect reads the ZIP directory of a workbook and the three small
// parts that say which sheets it holds and where, and nothing past them.
//
// It fails with ErrNotWorkbook for content that is no ZIP archive or
// whose workbook lists no sheet, and with ErrTooLarge for an archive
// that would expand past MaxUnzippedBytes, or past MaxUnzippedRatio
// times size when that is lower. The cap is settled first, on the
// directory alone, so an archive over it is refused before any of it is
// unpacked. A refusal by MaxUnzippedBytes names the cap through
// bytesize.Label, the rule fileutil names its upload cap by, so a cap no
// unit divides is given in bytes rather than rounded; one by the ratio
// names the ratio, which the sender can act on.
//
// A size past what an int64 holds is refused whatever the cap. Excelize
// adds the sizes up as int64, where such a size is negative: it passes
// excelize's own limit, and then sizes an allocation that panics.
func inspect(r io.ReaderAt, size int64) (*archive, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotWorkbook, err)
	}

	limit := uint64(math.MaxInt64)
	if MaxUnzippedBytes > 0 {
		limit = uint64(MaxUnzippedBytes)
	}
	over := "more than " + bytesize.Label(int64(limit))
	// Compared by division, so a large ratio cannot overflow the product.
	if r := MaxUnzippedRatio; r > 0 && uint64(size) < limit/uint64(r) {
		limit = uint64(size) * uint64(r)
		over = fmt.Sprintf("more than %d times its own size", r)
	}
	a := &archive{parts: make(map[string]*zip.File, len(zr.File))}
	var unzipped uint64
	for _, f := range zr.File {
		// Compared before it is added, so a declared size near the top
		// of uint64 cannot wrap the sum back under the cap.
		if f.UncompressedSize64 > limit-unzipped {
			return nil, fmt.Errorf("%w: it expands to %s",
				ErrTooLarge, over)
		}
		unzipped += f.UncompressedSize64

		name := partName(f.Name)
		a.parts[name] = f
		if name == "xl/vbaproject.bin" {
			a.macros = true
		}
	}

	a.sheets = a.listSheets()
	if len(a.sheets) == 0 {
		return nil, errNoSheet
	}
	return a, nil
}

// listSheets reads which sheets the workbook lists and where each is
// kept, the way excelize finds them: the workbook part the package's
// root relationships point at, the sheets that part names, and the part
// the workbook's own relationships give each sheet's id. It returns
// none when the package does not say.
//
// The same relationships name the workbook's VBA project, and macros is
// set when they do.
func (a *archive) listSheets() []listedSheet {
	var root relationships
	if !decodePart(a.parts["_rels/.rels"], &root) {
		return nil
	}
	book := ""
	for _, rel := range root.Items {
		if strings.HasSuffix(rel.Type, "/officeDocument") {
			book = partName(rel.Target)
			break
		}
	}

	var workbook struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
			ID   string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	if !decodePart(a.parts[book], &workbook) {
		return nil
	}
	// A workbook that cannot say where its sheets are still lists
	// them, so its relationships failing to read is not the end of it.
	var rels relationships
	dir, base := path.Split(book)
	decodePart(a.parts[dir+"_rels/"+base+".rels"], &rels)

	// A package may keep its VBA project under any name. xl/vbaProject.bin
	// is the custom and nothing holds a writer to it: what makes a part
	// the project is the workbook calling it that.
	for _, rel := range rels.Items {
		if strings.HasSuffix(rel.Type, "/vbaProject") {
			a.macros = true
		}
	}

	out := make([]listedSheet, 0, len(workbook.Sheets))
	for _, s := range workbook.Sheets {
		sheet := listedSheet{name: s.Name}
		for _, rel := range rels.Items {
			if rel.ID != s.ID {
				continue
			}
			// A target is relative to the workbook part's folder
			// unless it starts at the package's root.
			target := rel.Target
			if !strings.HasPrefix(target, "/") {
				target = dir + target
			}
			sheet.part = a.parts[partName(path.Clean(target))]
			break
		}
		out = append(out, sheet)
	}
	return out
}

// part returns the entry holding the named sheet, whatever the letter
// case of the name, or nil when the package holds none.
func (a *archive) part(sheet string) *zip.File {
	for _, s := range a.sheets {
		if strings.EqualFold(s.name, sheet) {
			return s.part
		}
	}
	return nil
}

// sharedTexts reads the texts the workbook's cells share, each once. A
// cell names its text by the number it has in this list.
func (a *archive) sharedTexts() ([]string, error) {
	part := a.parts["xl/sharedstrings.xml"]
	if part == nil {
		return nil, nil
	}
	rc, err := part.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	var texts []string
	d := newDecoder(rc)
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			return texts, nil
		}
		if err != nil {
			return nil, err
		}
		tag, ok := token.(xml.StartElement)
		if !ok || tag.Name.Local != "si" {
			continue
		}
		var text cellText
		if err := d.DecodeElement(&text, &tag); err != nil {
			return nil, err
		}
		texts = append(texts, text.String())
	}
}

// readSheet reads the named sheet: the filled cells of every row as
// text, and the ranges the sheet merges, each as the sheet writes it:
// "B5:D5". The rows end with the last one that holds anything.
//
// # Why excelize is not asked
//
// Excelize reads rows too, at a price a sender can set. It gives every
// cell a copy of its text, and a row every cell up to its last, empty or
// not. So a few kilobytes of upload, a thousand cells sharing one long
// text or a thousand rows filled in the last column alone, become
// hundreds of megabytes. Here a text is held once however many cells
// show it, and an empty cell is not held at all, so what a sheet takes
// follows from what its XML spends.
//
// It also takes the first fault in the XML for the end of the sheet. One
// character XML does not allow, in one cell, ends its reading without a
// word, and the rows above it look like the whole sheet. Here that is a
// *TruncatedError.
//
// And it lists merged ranges only from its model of the whole sheet, a
// struct for every cell, which for a large sheet is gigabytes. Here they
// are read where the XML has them; see readMerges.
//
// # What a cell yields
//
// The value the XML stores, before any number format, so a date is its
// serial number rather than whatever text the sheet displays it as. A
// formula cell yields its cached result, and one without a result counts
// as filled, with an empty text.
func (a *archive) readSheet(sheet string) ([][]gridCell, []string, error) {
	part := a.part(sheet)
	if part == nil {
		return nil, nil, excelize.ErrSheetNotExist{SheetName: sheet}
	}
	shared, err := a.sharedTexts()
	if err != nil {
		return nil, nil, fmt.Errorf("the shared texts: %w", err)
	}
	rc, err := part.Open()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rc.Close() }()

	d := newDecoder(rc)
	rows, err := readRows(d, sheet, shared)
	if err != nil {
		return nil, nil, err
	}
	return rows, readMerges(d), nil
}

// readRows reads the rows of a sheet from its XML, up to the end of its
// sheetData. A row or a cell that does not say where it is comes after
// the one before it.
func readRows(
	d *xml.Decoder, sheet string, shared []string,
) ([][]gridCell, error) {
	var (
		rows     [][]gridCell
		cells    []gridCell // of the row being read
		row, col int        // where the cell being read is
		whole    int        // the last row read to its end
	)
	cut := func(err error) error {
		return &TruncatedError{Sheet: sheet, Read: whole, Err: err}
	}
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil {
			return nil, cut(err)
		}
		switch tag := token.(type) {
		case xml.EndElement:
			switch tag.Name.Local {
			case "sheetData":
				return rows, nil
			case "row":
				whole = row
				if len(cells) == 0 {
					continue
				}
				if missing := row - len(rows); missing > 0 {
					rows = append(rows, make([][]gridCell, missing)...)
				}
				rows[row-1] = append(rows[row-1], cells...)
				// In order already unless the writer strayed.
				slices.SortStableFunc(rows[row-1], func(a, b gridCell) int {
					return a.col - b.col
				})
			}

		case xml.StartElement:
			switch tag.Name.Local {
			case "row":
				row, col, cells = row+1, 0, cells[:0]
				n, err := strconv.Atoi(attr(tag, "r"))
				if err == nil && n > 0 {
					row = n
				}
				if row > excelize.TotalRows {
					return nil, excelize.ErrMaxRows
				}
			case "c":
				var c sheetCell
				if err := d.DecodeElement(&c, &tag); err != nil {
					return nil, cut(err)
				}
				col++
				if c.Ref != "" {
					col, _, err = excelize.CellNameToCoordinates(c.Ref)
					if err != nil {
						return nil, err
					}
				}
				if col < 1 || col > excelize.MaxColumns {
					return nil, excelize.ErrColumnNumber
				}
				text := c.text(shared)
				if text == "" && c.Formula == nil {
					continue
				}
				// Shared with the cell above when equal: a
				// report repeats most of a row that way.
				if up := cellAt(rows, row-1, col); up == text {
					text = up
				}
				cells = append(cells, gridCell{col, text})
			}
		}
	}
}

// readMerges reads the ranges a sheet merges, which its XML lists after
// the rows. A fault in the XML there costs the ranges below it and no
// cell, so it is not reported.
func readMerges(d *xml.Decoder) []string {
	var merges []string
	for {
		token, err := d.Token()
		if err != nil {
			return merges
		}
		tag, ok := token.(xml.StartElement)
		if ok && tag.Name.Local == "mergeCell" {
			merges = append(merges, attr(tag, "ref"))
		}
	}
}

// text returns what the cell holds, taking a shared text from shared. A
// number that shared has no text for reads as an empty cell.
func (c *sheetCell) text(shared []string) string {
	switch {
	case c.Type == "s":
		i, err := strconv.Atoi(strings.TrimSpace(c.Value))
		if err != nil || i < 0 || i >= len(shared) {
			return ""
		}
		return shared[i]
	case c.Type == "inlineStr" && c.Inline != nil:
		return c.Inline.String()
	}
	return c.Value
}

// String returns the text with its runs joined and its escapes decoded;
// see Unescape.
func (t *cellText) String() string {
	var b strings.Builder
	b.WriteString(t.Whole)
	for _, run := range t.Runs {
		b.WriteString(run.Text)
	}
	return Unescape(b.String())
}

// Error says how far the reading got.
func (e *TruncatedError) Error() string {
	return fmt.Sprintf("sheet %q could be read only to row %d: %v",
		e.Sheet, e.Read, e.Err)
}

// Unwrap returns the fault in the XML.
func (e *TruncatedError) Unwrap() error { return e.Err }
