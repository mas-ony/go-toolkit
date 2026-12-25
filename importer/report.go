package importer

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
)

// PrintSummary writes the human-facing result of a run.
//
// It is separate from the structured log on purpose: the log is for a
// later investigation, this is read once by the person who just ran the
// command and then thrown away. Everything that needs to survive goes in
// the CSV.
func PrintSummary(
	w io.Writer,
	file string,
	ds Dataset,
	run *Run,
	outcomes []Outcome,
) {
	info := ds.Info()
	t := run.Count

	mode := "import"
	if info.Caveat != "" {
		mode += " — " + info.Caveat
	}
	if run.Opt.DryRun {
		mode = "dry run — nothing was written"
	}

	line := strings.Repeat("─", 72)
	fmt.Fprintf(w, "\n%s\n", line)
	fmt.Fprintf(w, "  %s\n", filepath.Base(file))
	fmt.Fprintf(w, "  %s · sheet %q · %s\n",
		info.Name, run.Opt.Layout.Sheet, mode)
	fmt.Fprintf(w, "%s\n", line)

	// The fixed counters. Created, updated and skipped are suppressed at
	// zero because most datasets produce only one of the three, and a
	// column of zeroes for outcomes this workbook cannot have is noise
	// in the block an operator actually reads.
	rows := []Counter{{Name: "rows parsed", Value: t.Parsed, Always: true}}
	if !run.Opt.DryRun {
		rows = append(rows,
			Counter{Name: string(StatusCreated), Value: t.Created},
			Counter{Name: string(StatusUpdated), Value: t.Updated},
			Counter{Name: string(StatusSkipped), Value: t.Skipped},
		)
	}
	rows = append(rows,
		Counter{Name: string(StatusFailed), Value: t.Failed, Always: true})
	rows = append(rows, t.Extras()...)

	width := 0
	for _, c := range rows {
		if len(c.Name) > width {
			width = len(c.Name)
		}
	}
	for _, c := range rows {
		if c.Value == 0 && !c.Always {
			continue
		}
		fmt.Fprintf(w, "  %-*s  %d\n", width, c.Name, c.Value)
	}

	var problems []Outcome
	for _, o := range outcomes {
		if len(o.Notes) > 0 || o.Failed() {
			problems = append(problems, o)
		}
	}
	if len(problems) == 0 {
		fmt.Fprintf(w, "%s\n  No problems.\n", line)
		return
	}

	fmt.Fprintf(w, "%s\n  Rows needing attention:\n\n", line)
	for _, o := range problems {
		fmt.Fprintf(w, "  row %-5d %-20s %-10s %s\n",
			o.ExcelRow, o.Label, o.Status, o.ID)
		for _, n := range o.Notes {
			fmt.Fprintf(w, "            · %s\n", n)
		}
	}
	fmt.Fprintln(w)
}

// WriteReport writes one CSV line per workbook row to w.
//
// The row number comes first so a reviewer can go straight to the cell in
// the spreadsheet, and the notes are joined into one field because their
// number varies per row and a ragged CSV is harder to open than a long
// field.
//
// Every value is written as it came. A spreadsheet opening the file reads a
// cell that begins with "=", "+", "-" or "@" as a formula, and the labels
// and notes come from the workbook's own cells, so a report from a
// workbook of uncertain origin deserves the same care as the workbook.
//
// # Open the file before the import, and keep it
//
// For a dataset that cannot match a row on a re-run — one whose Caveat
// says so — the id column here is the ONLY record of what the run
// created, and the only way to correct one of those rows afterwards is to
// address it by that id. A run without -report leaves nothing behind but
// the log.
//
// So w is a writer and not a path. A command opens its file before
// Execute, where a path that cannot be written costs nothing, and with
// os.O_EXCL, so that a second run does not replace the report of the first.
func WriteReport(w io.Writer, ds Dataset, outcomes []Outcome) error {
	shape := ds.Report()
	out := csv.NewWriter(w)

	// A column the dataset leaves unnamed gets a fallback name, so the CSV
	// carries a named header rather than a blank cell an importer
	// downstream cannot address.
	header := make([]string, 0, len(shape.Fields)+5)
	header = append(header, "excel_row",
		cmp.Or(shape.Label, "label"),
		"status",
		cmp.Or(shape.ID, "id"))
	header = append(header, shape.Fields...)
	header = append(header, "notes")
	if err := out.Write(header); err != nil {
		return err
	}

	record := make([]string, len(header))
	for _, o := range outcomes {
		record[0] = strconv.Itoa(o.ExcelRow)
		record[1] = o.Label
		record[2] = string(o.Status)
		record[3] = o.ID
		for i, name := range shape.Fields {
			record[4+i] = o.Fields[name]
		}
		record[len(record)-1] = strings.Join(o.Notes, "; ")

		if err := out.Write(record); err != nil {
			return err
		}
	}

	out.Flush()
	return out.Error()
}
