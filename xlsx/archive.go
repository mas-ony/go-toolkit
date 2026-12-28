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

// listedSheet is one sheet the workbook lists: its name, and where its
// relationship says its XML is, "" when it has none.
type listedSheet struct {
	name   string
	target string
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

// archive is the ZIP package a workbook is stored as: what it would
// expand to, whether it carries macros, and what a sheet holds. It is
// read here and never by excelize, whose price a sender can set; see
// readSheet for that price.
type archive struct {
	// parts holds the package's entries by name, as partName spells
	// one. Of two entries sharing a name the later is kept.
	parts map[string]*zip.File

	// unzipped is the sum of the sizes the package's entries declare.
	unzipped uint64

	// sheets lists the workbook's sheets in the workbook's own order.
	sheets []listedSheet

	// dir is the folder of the workbook part, which a sheet's target is
	// relative to.
	dir string

	// date1904 reports that the workbook counts dates from 1904 rather
	// than 1900. One that does not say counts from 1900.
	date1904 bool

	// macros reports that the package carries a VBA project: the entry
	// one is kept in by custom, xl/vbaProject.bin, or a part under any
	// name that the workbook's relationships say is one.
	macros bool
}

// sheetCell is a cell as a sheet's XML stores it.
type sheetCell struct {
	Ref     string       `xml:"r,attr"`
	Type    string       `xml:"t,attr"`
	Formula *cellFormula `xml:"f"`
	Value   string       `xml:"v"`
	Inline  *cellText    `xml:"is"`
}

// cellFormula is a formula as a sheet's XML stores it. Of the cells that
// share one, the first holds its text and the others only its number.
type cellFormula struct {
	Text   string `xml:",chardata"`
	Shared string `xml:"si,attr"`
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

// maxPartBytes bounds the reading of the parts that say where others are:
// which entry holds a sheet, and what a sheet's hyperlinks point at. The
// most hyperlinks Excel keeps in a sheet, 65,530, take about a quarter.
const maxPartBytes = 64 << 20

// MaxUnzippedBytes caps what a workbook may expand to: the sum of the
// uncompressed sizes its ZIP directory declares, 1 GiB unless a caller
// sets another. Zero or negative disables the cap.
//
// DEFLATE reaches a thousand to one, so without a cap a few megabytes of
// upload can unpack to gigabytes of sheet, and take the memory and the
// time of a sheet that size. A workbook compresses seven to twenty times,
// which puts 1 GiB far above what one of a size worth sending expands to.
//
// The cap is held against the directory before anything is unpacked. The
// declared sizes can be trusted that far: archive/zip fails an entry that
// yields more than it declared.
//
// The text a sheet's cells show together is held to it as well. Any number
// of cells can share one long text, so a few kilobytes could otherwise show
// gigabytes, to be parsed and copied by whoever reads the cells.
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
//
// It caps the text a sheet's cells show together too, at a third of this
// many times what the workbook expands to, so ten times, and never below
// this many megabytes. Ten times passes a sheet whose every cell repeats a
// text of four hundred characters.
//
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
	// MaxUnzippedBytes, or past MaxUnzippedRatio times its own size, or
	// that its cells show more text than the two allow.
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

// expansion returns the most bytes that size may expand to, and how a
// refusal says that it is more: MaxUnzippedBytes, or ratio times size when
// that is lower and ratio is above zero.
func expansion(size uint64, ratio int64) (limit uint64, over string) {
	limit = math.MaxInt64
	if MaxUnzippedBytes > 0 {
		limit = uint64(MaxUnzippedBytes)
	}
	over = "more than " + bytesize.Label(int64(limit))
	// Compared by division, so a large ratio cannot overflow the product.
	if ratio > 0 && size < limit/uint64(ratio) {
		limit = size * uint64(ratio)
		over = fmt.Sprintf("more than %d times its own size", ratio)
	}
	return limit, over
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
// A size past what an int64 holds is refused whatever the cap: no
// workbook is that large, and only a crafted directory declares one.
func inspect(r io.ReaderAt, size int64) (*archive, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotWorkbook, err)
	}

	limit, over := expansion(uint64(size), MaxUnzippedRatio)
	a := &archive{parts: make(map[string]*zip.File, len(zr.File))}
	for _, f := range zr.File {
		// Compared before it is added, so a declared size near the top
		// of uint64 cannot wrap the sum back under the cap.
		if f.UncompressedSize64 > limit-a.unzipped {
			return nil, fmt.Errorf("%w: it expands to %s",
				ErrTooLarge, over)
		}
		a.unzipped += f.UncompressedSize64

		name := partName(f.Name)
		a.parts[name] = f
		if name == "xl/vbaproject.bin" {
			a.macros = true
		}
	}

	a.sheets = a.listSheets()
	if len(a.sheets) == 0 {
		return nil, fmt.Errorf("%w: it holds no sheet", ErrNotWorkbook)
	}
	return a, nil
}

// relationships reads what the ids used in the named part point at, from
// the .rels part beside it, and reports whether it could. No name asks for
// the package's own.
func (a *archive) relationships(name string) (relationships, bool) {
	var rels relationships
	dir, base := path.Split(name)
	ok := decodePart(a.parts[dir+"_rels/"+base+".rels"], &rels)
	return rels, ok
}

// targets returns what each id points at. Of two that share an id the
// first is kept.
func (r relationships) targets() map[string]string {
	out := make(map[string]string, len(r.Items))
	for _, rel := range r.Items {
		if _, taken := out[rel.ID]; !taken {
			out[rel.ID] = rel.Target
		}
	}
	return out
}

// listSheets reads which sheets the workbook lists and where each is
// kept, the way excelize finds them: the workbook part the package's
// root relationships point at, the sheets that part names, and the part
// the workbook's own relationships give each sheet's id. It returns
// none when the package does not say.
//
// The workbook part also says which year dates count from, and its
// relationships name the VBA project, so date1904 and macros are set here,
// and so is dir.
func (a *archive) listSheets() []listedSheet {
	root, ok := a.relationships("")
	if !ok {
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
		Props struct {
			Date1904 string `xml:"date1904,attr"`
		} `xml:"workbookPr"`
		Sheets []struct {
			Name string `xml:"name,attr"`
			ID   string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	if !decodePart(a.parts[book], &workbook) {
		return nil
	}
	a.date1904, _ = strconv.ParseBool(workbook.Props.Date1904)

	// A workbook that cannot say where its sheets are still lists
	// them, so its relationships failing to read is not the end of it.
	rels, _ := a.relationships(book)

	// A package may keep its VBA project under any name. xl/vbaProject.bin
	// is the custom and nothing holds a writer to it: what makes a part
	// the project is the workbook calling it that.
	for _, rel := range rels.Items {
		if strings.HasSuffix(rel.Type, "/vbaProject") {
			a.macros = true
		}
	}

	a.dir, _ = path.Split(book)
	targets := rels.targets()
	out := make([]listedSheet, 0, len(workbook.Sheets))
	for _, s := range workbook.Sheets {
		out = append(out, listedSheet{s.Name, targets[s.ID]})
	}
	return out
}

// part returns the entry holding the named sheet, whatever the letter
// case of the name, or nil when the package holds none.
func (a *archive) part(sheet string) *zip.File {
	for _, s := range a.sheets {
		if !strings.EqualFold(s.name, sheet) {
			continue
		}
		// A target is relative to the workbook part's folder unless it
		// starts at the package's root.
		target := s.target
		if !strings.HasPrefix(target, "/") {
			target = a.dir + target
		}
		return a.parts[partName(path.Clean(target))]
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
// text, the ranges it merges, and the links its cells carry. The rows end
// with the last one that holds anything.
//
// # Why excelize is not asked
//
// Excelize reads a workbook too, at a price a sender can set. Opening one
// compares every sheet it lists with every relationship, 3 s for a 2 KB
// file with 4,000 of each, and four times that for twice as many. It
// decodes every style as well, 600 MiB for a 280 KB file of them.
//
// Its reading of the rows gives every cell a copy of its text, and a row
// every cell up to its last, empty or not. So a few kilobytes of upload, a
// thousand cells sharing one long text or a thousand rows filled in the
// last column alone, become hundreds of megabytes. Here a text is held
// once however many cells show it, and an empty cell is not held at all,
// so what a sheet takes follows from what its XML spends.
//
// It also takes the first fault in the XML for the end of the sheet. One
// character XML does not allow, in one cell, ends its reading without a
// word, and the rows above it look like the whole sheet. Here that is a
// *TruncatedError.
//
// And it lists merged ranges and links only from its model of the whole
// sheet, a struct for every cell, which for a large sheet is gigabytes.
// Here they are read where the XML has them; see readRanges.
//
// # What a cell yields
//
// The value the XML stores, before any number format, so a date is its
// serial number rather than whatever text the sheet displays it as. A
// formula cell yields its cached result, and one without a result counts
// as filled, with an empty text.
func (a *archive) readSheet(sheet string) (*grid, error) {
	part := a.part(sheet)
	if part == nil {
		return nil, excelize.ErrSheetNotExist{SheetName: sheet}
	}
	shared, err := a.sharedTexts()
	if err != nil {
		return nil, fmt.Errorf("the shared texts: %w", err)
	}
	rc, err := part.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	d := newDecoder(rc)
	g, err := a.readRows(d, sheet, shared)
	if err != nil {
		return nil, err
	}
	// Once for the whole sheet: a file can name one row a thousand times.
	for _, cells := range g.rows {
		// In order already unless the writer strayed.
		slices.SortStableFunc(cells, func(a, b gridCell) int {
			return a.col - b.col
		})
	}
	rels, _ := a.relationships(partName(part.Name))
	g.readRanges(d, rels.targets())
	return g, nil
}

// readRows reads the rows of a sheet from its XML, up to the end of its
// sheetData. A row or a cell that does not say where it is comes after
// the one before it. The cells of a row are left as the XML orders them.
//
// It fails with ErrTooLarge when the cells show more text together than
// MaxUnzippedBytes and MaxUnzippedRatio allow.
func (a *archive) readRows(
	d *xml.Decoder, sheet string, shared []string,
) (*grid, error) {
	var (
		cells    []gridCell // of the row being read
		row, col int        // where the cell being read is
		whole    int        // the last row read to its end
	)
	g := &grid{formulaLinks: map[gridPos]string{}}
	sharedLinks := map[string]string{} // see cellFormula.link
	room, over := expansion(max(a.unzipped, 3<<20), MaxUnzippedRatio/3)
	cut := func(err error) error {
		return &TruncatedError{Sheet: sheet, Read: whole, Err: err}
	}
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			return g, nil
		}
		if err != nil {
			return nil, cut(err)
		}
		switch tag := token.(type) {
		case xml.EndElement:
			switch tag.Name.Local {
			case "sheetData":
				return g, nil
			case "row":
				whole = row
				if len(cells) == 0 {
					continue
				}
				if missing := row - len(g.rows); missing > 0 {
					g.rows = append(g.rows, make([][]gridCell, missing)...)
				}
				g.rows[row-1] = append(g.rows[row-1], cells...)
				cells = cells[:0] // or a row around this one adds them again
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
				if uint64(len(text)) > room {
					return nil, fmt.Errorf("%w: the text its cells "+
						"show comes to %s", ErrTooLarge, over)
				}
				room -= uint64(len(text))
				// Shared with the cell above when equal: a
				// report repeats most of a row that way.
				if up := cellAt(g.rows, row-1, col); up == text {
					text = up
				}
				cells = append(cells, gridCell{col, text})
				if c.Formula == nil {
					continue
				}
				if target := c.Formula.link(sharedLinks); target != "" {
					g.formulaLinks[gridPos{row, col}] = target
				}
			}
		}
	}
}

// readRanges reads the ranges a sheet merges and the ones it links, which
// its XML lists after the rows. targets says what the id of a link points
// at; a link into the workbook has no id, and names the place itself.
//
// Nothing here fails the sheet. A fault in the XML costs the ranges below
// it and no cell, and a reference that cannot be read costs its own range.
// The header check then reports the columns whose caption lives in a
// neighbouring cell, which is a far better outcome than refusing to open
// the file.
func (g *grid) readRanges(d *xml.Decoder, targets map[string]string) {
	for {
		token, err := d.Token()
		if err != nil {
			return
		}
		tag, _ := token.(xml.StartElement)
		merge := tag.Name.Local == "mergeCell"
		if !merge && tag.Name.Local != "hyperlink" {
			continue
		}
		r, ok := parseRange(attr(tag, "ref"))
		if !ok {
			continue
		}
		if merge {
			r.text = cellAt(g.rows, r.minRow, r.minCol)
			g.merges = append(g.merges, r)
			continue
		}
		r.text = attr(tag, "location")
		if id := attr(tag, "id"); id != "" {
			r.text = targets[id]
		}
		r.text = strings.TrimSpace(r.text)
		g.links = append(g.links, r)
	}
}

// link returns the target of a HYPERLINK() formula, and "" for any other.
// Of the cells that share a formula only the first holds its text, so
// shared keeps its target, under the formula's number, for the rest.
func (f *cellFormula) link(shared map[string]string) string {
	if target, ok := shared[f.Shared]; ok {
		return target
	}
	target := hyperlinkFormulaTarget(f.Text)
	if target != "" && f.Shared != "" {
		shared[f.Shared] = target
	}
	return target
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
