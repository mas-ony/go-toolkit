package importer

// Tests for importer.go: the counters, the outcome helpers, the report
// sort, the registry, and Execute.
//
// The registry is package state that Register only ever adds to, so every
// test touching it saves and restores both halves. Without that the
// duplicate-name panic would fire on a re-run under -count=2, and Only
// would answer about whatever some earlier test happened to register.
//
// Execute is the one thing here that opens a file, and what it does is
// ORDER the other parts — header check, then Prepare, then Import per row,
// with the limit and the cancellation check in between, and Prepare's parse
// failures merged into the imported rows at the end.
//
// None of that ordering is observable without a workbook, and every one of
// the orderings matters. The header check running after Prepare would mean
// parsing a sheet that was about to be rejected; running it after Import
// would mean writing rows from a sheet whose columns had moved.
//
// So a recorder stands in for the dataset: it satisfies the interface and
// writes down what it was asked to do and when. The assertions are about
// that transcript rather than about any data.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mas-ony/go-toolkit/internal/testutil"
	"github.com/mas-ony/go-toolkit/internal/testutil/xlsxtest"
	"github.com/mas-ony/go-toolkit/xlsx"
	"github.com/xuri/excelize/v2"
)

// fakeDataset is the smallest thing satisfying Dataset, shared by the tests
// for importer.go and report.go. Info and Report answer with what the test
// set, which is all the registry and the two renderers read; the rest exist
// to satisfy the interface, and panic rather than returning zero values so
// a test that reaches one by accident says so instead of quietly passing.
type fakeDataset struct {
	info  Info
	shape ReportShape
}

// recorder is a Dataset that records the calls Execute makes.
type recorder struct {
	// what Execute is told
	columns []xlsx.Column
	layout  xlsx.Layout

	// what Prepare hands back
	prepareOutcomes []Outcome
	prepareErr      error
	rows            int

	// what happened
	calls        []string
	importedRows []int
	headerAdvice error

	// let Import see the run
	onImport func(i int, run *Run) Outcome
}

// withCleanRegistry empties the registry for one test and puts the
// original back afterwards.
func withCleanRegistry(t *testing.T) {
	t.Helper()
	testutil.Set(t, &registry, map[string]func() Dataset{})
	testutil.Set(t, &order, nil)
}

// named is a fakeDataset that answers Info with name and nothing else, the
// shape the registry tests register and the summary tests render.
func named(name string) fakeDataset {
	return fakeDataset{info: Info{Name: name}}
}

// matchingColumns is a contract the fixture satisfies.
func matchingColumns() []xlsx.Column {
	return []xlsx.Column{
		{Col: "A", Captions: []string{"Code"}, Purpose: "code"},
		{Col: "B", Captions: []string{"Name"}, Purpose: "name"},
	}
}

// newRun builds the Run Execute is given: quietRun with fresh counters,
// and a layout whose header is row 1 unless opt names one.
func newRun(opt Options) *Run {
	if opt.Layout.HeaderRow == 0 {
		opt.Layout = xlsx.Layout{HeaderRow: 1, FirstRow: 2}
	}
	return quietRun(opt, &Counters{})
}

// writeSheet builds a workbook whose header row carries captions and whose
// data rows carry values, and returns its path.
func writeSheet(t *testing.T, captions []string, rows int) string {
	t.Helper()
	return xlsxtest.WriteWorkbook(t, "book.xlsx",
		func(t *testing.T, f *excelize.File) {
			for i, caption := range captions {
				setCellAt(t, f, i, 1, caption)
			}
			for row := 2; row <= rows+1; row++ {
				for i := range captions {
					setCellAt(t, f, i, row, fmt.Sprintf("v%d-%d", row, i))
				}
			}
		})
}

// Info returns the info the test set.
func (d fakeDataset) Info() Info { return d.info }

// Report returns the shape the test set.
func (d fakeDataset) Report() ReportShape { return d.shape }

// Len is not reached by these tests; see fakeDataset.
func (fakeDataset) Len() int { panic("not used here") }

// Flags is not reached by these tests; see fakeDataset.
func (fakeDataset) Flags(*flag.FlagSet) { panic("not used here") }

// Validate is not reached by these tests; see fakeDataset.
func (fakeDataset) Validate() error { panic("not used here") }

// Layout is not reached by these tests; see fakeDataset.
func (fakeDataset) Layout() xlsx.Layout { panic("not used here") }

// Columns is not reached by these tests; see fakeDataset.
func (fakeDataset) Columns() []xlsx.Column { panic("not used here") }

// HeaderAdvice is not reached by these tests; see fakeDataset.
func (fakeDataset) HeaderAdvice(error) error { panic("not used here") }

// Connect is not reached by these tests; see fakeDataset.
func (fakeDataset) Connect(context.Context, Transport, *Run) error {
	panic("not used here")
}

// Prepare is not reached by these tests; see fakeDataset.
func (fakeDataset) Prepare(
	context.Context, *xlsx.File, *Run,
) ([]Outcome, error) {
	panic("not used here")
}

// Import is not reached by these tests; see fakeDataset.
func (fakeDataset) Import(context.Context, int, *Run) Outcome {
	panic("not used here")
}

// Info names the recorder.
func (r *recorder) Info() Info {
	return Info{Name: "recorder", Describe: "a test dataset"}
}

// Len returns the row count the test set.
func (r *recorder) Len() int { return r.rows }

// Flags registers nothing.
func (r *recorder) Flags(*flag.FlagSet) {}

// Validate accepts.
func (r *recorder) Validate() error { return nil }

// Layout returns the layout the test set.
func (r *recorder) Layout() xlsx.Layout { return r.layout }

// Columns records the call and returns the contract the test set.
func (r *recorder) Columns() []xlsx.Column {
	r.calls = append(r.calls, "Columns")
	return r.columns
}

// HeaderAdvice records the call and returns the advice the test set, or
// wraps err.
func (r *recorder) HeaderAdvice(err error) error {
	r.calls = append(r.calls, "HeaderAdvice")
	if r.headerAdvice != nil {
		return r.headerAdvice
	}
	return fmt.Errorf("dataset advice: %w", err)
}

// Connect records the call. Execute never makes it, which the transcripts
// above show: connecting is the command's job.
func (r *recorder) Connect(context.Context, Transport, *Run) error {
	r.calls = append(r.calls, "Connect")
	return nil
}

// Prepare records the call, panics unless the sheet was resolved first,
// and returns what the test set.
func (r *recorder) Prepare(
	_ context.Context, wb *xlsx.File, run *Run,
) ([]Outcome, error) {
	r.calls = append(r.calls, "Prepare")
	// Execute resolves the sheet name before Prepare, which is what lets
	// a dataset report it.
	if run.Opt.Layout.Sheet == "" {
		panic("Prepare ran before the sheet was resolved")
	}
	return r.prepareOutcomes, r.prepareErr
}

// Import records the call and the row, then answers as the test directs.
func (r *recorder) Import(_ context.Context, i int, run *Run) Outcome {
	r.calls = append(r.calls, "Import")
	r.importedRows = append(r.importedRows, i)
	if r.onImport != nil {
		return r.onImport(i, run)
	}
	run.Count.Created++
	return Outcome{ExcelRow: 10 + i, Status: StatusCreated}
}

// Report returns fixed column names.
func (r *recorder) Report() ReportShape {
	return ReportShape{Label: "label", ID: "id"}
}

// The zero value has to work: Run holds a *Counters a caller builds with
// &Counters{}, and the maps behind the named tallies are created lazily.
func TestCountersZeroValueIsUsable(t *testing.T) {
	var c Counters

	if got := c.Value("never touched"); got != 0 {
		t.Errorf("Value on an untouched counter = %d, want 0", got)
	}
	if got := c.Extras(); len(got) != 0 {
		t.Errorf("Extras = %v, want none", got)
	}

	c.Inc("rows")
	if got := c.Value("rows"); got != 1 {
		t.Errorf("after Inc, Value = %d, want 1", got)
	}
}

// Extras reports in FIRST-USE order, not map order, because the summary
// prints them in that order and a block of counters that reshuffles
// between runs is hard to compare against the last one.
func TestExtrasKeepFirstUseOrder(t *testing.T) {
	var c Counters
	c.Inc("zebra")
	c.Add("apple", 3)
	c.Inc("mango")
	c.Inc("zebra") // a repeat must not move it

	var names []string
	for _, e := range c.Extras() {
		names = append(names, e.Name)
	}
	want := []string{"zebra", "apple", "mango"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("Extras order = %v, want %v", names, want)
	}
	if got := c.Value("zebra"); got != 2 {
		t.Errorf("zebra = %d, want 2", got)
	}
	if got := c.Value("apple"); got != 3 {
		t.Errorf("apple = %d, want 3", got)
	}
}

// Declare is what makes a zero worth printing. The distinction is the
// whole point of the Always flag: "files uploaded 0" says the scans were
// not found, where a missing line says nothing at all.
func TestDeclareMarksCountersAsAlwaysPrinted(t *testing.T) {
	var c Counters
	c.Declare("uploaded", "matched")
	c.Inc("incidental")

	got := map[string]Counter{}
	for _, e := range c.Extras() {
		got[e.Name] = e
	}

	if !got["uploaded"].Always {
		t.Error("a declared counter should print at zero")
	}
	if got["uploaded"].Value != 0 {
		t.Errorf("uploaded = %d, want 0", got["uploaded"].Value)
	}
	if got["incidental"].Always {
		t.Error("a counter that arrived through Inc should not print " +
			"at zero")
	}
}

// Declare also pins ORDER, which is why it is called before the run
// rather than wherever the first Inc happens to land.
func TestDeclarePinsOrderAheadOfFirstUse(t *testing.T) {
	var c Counters
	c.Declare("second", "third")
	c.Inc("fourth")
	c.Inc("second") // already declared; must not move to the end

	var names []string
	for _, e := range c.Extras() {
		names = append(names, e.Name)
	}
	want := []string{"second", "third", "fourth"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("order = %v, want %v", names, want)
	}
}

// Note formats and appends, and Set creates Fields on first use, the last
// write for a field winning.
func TestOutcomeNoteAndSet(t *testing.T) {
	var o Outcome

	o.Note("column %s: %s", "C", "not a number")
	o.Note("plain")
	if want := []string{"column C: not a number", "plain"}; !reflect.
		DeepEqual(o.Notes, want) {
		t.Errorf("Notes = %v, want %v", o.Notes, want)
	}

	// Set creates the map lazily, so the zero Outcome is usable.
	o.Set("unit", "7")
	o.Set("unit", "8") // last write wins
	o.Set("area", "12")
	if got := o.Fields["unit"]; got != "8" {
		t.Errorf("unit = %q, want 8", got)
	}
	if got := o.Fields["area"]; got != "12" {
		t.Errorf("area = %q, want 12", got)
	}
}

// Failed is what decides the exit status, so it must answer for exactly
// one status and not for the others.
func TestOutcomeFailedIsOnlyTheFailedStatus(t *testing.T) {
	for _, s := range []Status{
		StatusCreated, StatusUpdated, StatusSkipped, StatusDryRun, "",
	} {
		if (Outcome{Status: s}).Failed() {
			t.Errorf("status %q reports as failed", s)
		}
	}
	if !(Outcome{Status: StatusFailed}).Failed() {
		t.Error("StatusFailed does not report as failed")
	}
}

// The report is ordered by workbook row so a reviewer can walk it against
// the sheet. The input is not arbitrary: Prepare's parse failures come
// first, already ordered among themselves, followed by the imported rows,
// also ordered. That shape — two sorted runs concatenated — is what the
// insertion sort is chosen for, and it is the case worth testing.
func TestSortOutcomesMergesTwoSortedRuns(t *testing.T) {
	out := []Outcome{
		// Prepare's failures, ascending.
		{ExcelRow: 5, Status: StatusFailed},
		{ExcelRow: 11, Status: StatusFailed},
		{ExcelRow: 40, Status: StatusFailed},
		// The imported rows, ascending, interleaving with the above.
		{ExcelRow: 6, Status: StatusCreated},
		{ExcelRow: 7, Status: StatusCreated},
		{ExcelRow: 20, Status: StatusCreated},
		{ExcelRow: 41, Status: StatusCreated},
	}
	sortOutcomes(out)

	var rows []int
	for _, o := range out {
		rows = append(rows, o.ExcelRow)
	}
	want := []int{5, 6, 7, 11, 20, 40, 41}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %v, want %v", rows, want)
	}
}

// sortOutcomes handles an empty and a one-row report, and keeps rows that
// share a number in their original order.
func TestSortOutcomesHandlesEdgeCases(t *testing.T) {
	sortOutcomes(nil)                      // must not panic
	sortOutcomes([]Outcome{{ExcelRow: 1}}) // must not panic

	// Equal row numbers keep their relative order, which matters because
	// a row can produce a failure note and an outcome.
	out := []Outcome{
		{ExcelRow: 3, Label: "first"},
		{ExcelRow: 3, Label: "second"},
		{ExcelRow: 1, Label: "third"},
	}
	sortOutcomes(out)
	if out[0].Label != "third" {
		t.Errorf("out[0] = %q, want third", out[0].Label)
	}
	if out[1].Label != "first" || out[2].Label != "second" {
		t.Errorf("equal rows reordered: %q then %q",
			out[1].Label, out[2].Label)
	}
}

// Register keeps registration order, Lookup builds what was registered,
// and an unknown name reports false.
func TestRegisterLookupAndNames(t *testing.T) {
	withCleanRegistry(t)

	Register("beta", func() Dataset { return named("beta") })
	Register("alpha", func() Dataset { return named("alpha") })

	// Registration order, not alphabetical: the list output reads better
	// grouped by when things were added.
	if want := []string{"beta", "alpha"}; !reflect.DeepEqual(
		Names(), want) {
		t.Errorf("Names = %v, want %v", Names(), want)
	}

	ds, ok := Lookup("alpha")
	if !ok {
		t.Fatal("Lookup(alpha) = false")
	}
	if got := ds.Info().Name; got != "alpha" {
		t.Errorf("Info().Name = %q, want alpha", got)
	}

	if _, ok := Lookup("absent"); ok {
		t.Error("Lookup(absent) = true")
	}
}

// Names hands back a copy. A caller that sorted the result in place would
// otherwise reorder the registry itself, and the next -dataset list would
// disagree with the one before it.
func TestNamesReturnsACopy(t *testing.T) {
	withCleanRegistry(t)
	Register("one", func() Dataset { return named("one") })
	Register("two", func() Dataset { return named("two") })

	got := Names()
	got[0] = "clobbered"

	if Names()[0] != "one" {
		t.Error("mutating the returned slice changed the registry")
	}
}

// Each Lookup constructs a FRESH dataset, which is what lets a dataset
// hold per-run state — a parsed row slice, a lookup cache — without two
// runs sharing it.
func TestLookupConstructsAFreshDataset(t *testing.T) {
	withCleanRegistry(t)

	calls := 0
	Register("counting", func() Dataset {
		calls++
		return named("counting")
	})

	if calls != 0 {
		t.Errorf("the constructor ran %d times at registration", calls)
	}
	_, _ = Lookup("counting")
	_, _ = Lookup("counting")
	if calls != 2 {
		t.Errorf("the constructor ran %d times for two lookups, want 2",
			calls)
	}
}

// A duplicate name panics rather than replacing, because the alternative
// is one of the two datasets silently never being reachable.
func TestRegisterPanicsOnADuplicateName(t *testing.T) {
	withCleanRegistry(t)
	Register("same", func() Dataset { return named("same") })

	p := testutil.CapturePanic(func() {
		Register("same", func() Dataset { return named("same") })
	})
	if p == nil {
		t.Fatal("a duplicate registration did not panic")
	}
	if msg, _ := p.(string); !strings.Contains(msg, "same") {
		t.Errorf("panic %v does not name the dataset", p)
	}
}

// Only is what lets a command with a single dataset accept no -dataset at
// all, so it has to answer false for none and for more than one.
func TestOnly(t *testing.T) {
	withCleanRegistry(t)

	if _, ok := Only(); ok {
		t.Error("Only = true with nothing registered")
	}

	Register("solo", func() Dataset { return named("solo") })
	name, ok := Only()
	if !ok || name != "solo" {
		t.Errorf("Only = (%q, %v), want (solo, true)", name, ok)
	}

	Register("second", func() Dataset { return named("x") })
	if _, ok := Only(); ok {
		t.Error("Only = true with two datasets registered")
	}
}

// The happy path, and the ordering that makes it correct.
func TestExecuteRunsInOrder(t *testing.T) {
	path := writeSheet(t, []string{"Code", "Name"}, 3)
	ds := &recorder{columns: matchingColumns(), rows: 3}

	run := newRun(Options{})
	outcomes, err := Execute(context.Background(), ds, path, run)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	// Columns (the header check) strictly before Prepare, and Prepare
	// strictly before any Import.
	want := []string{"Columns", "Prepare", "Import", "Import", "Import"}
	if strings.Join(ds.calls, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v, want %v", ds.calls, want)
	}
	if len(outcomes) != 3 {
		t.Errorf("%d outcomes, want 3", len(outcomes))
	}
	if run.Count.Parsed != 3 {
		t.Errorf("Parsed = %d, want 3", run.Count.Parsed)
	}
	if run.Count.Created != 3 {
		t.Errorf("Created = %d, want 3 — the dataset moves its own "+
			"counters", run.Count.Created)
	}
}

// Execute fills in the resolved sheet name before anything downstream
// reads it, which is what lets a summary say which sheet was imported when
// the caller let it default.
func TestExecuteResolvesTheSheetName(t *testing.T) {
	path := writeSheet(t, []string{"Code", "Name"}, 1)
	ds := &recorder{columns: matchingColumns(), rows: 1}

	run := newRun(Options{})
	if _, err := Execute(context.Background(), ds, path, run); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if run.Opt.Layout.Sheet != xlsxtest.Sheet {
		t.Errorf("Layout.Sheet = %q, want %q",
			run.Opt.Layout.Sheet, xlsxtest.Sheet)
	}
}

// The header check is the one gate, and it has to stop the run BEFORE
// anything is parsed: everything downstream of a moved column is
// confidently wrong rather than visibly broken.
func TestHeaderMismatchStopsBeforeParsing(t *testing.T) {
	path := writeSheet(t, []string{"Code", "Something Else"}, 3)
	ds := &recorder{
		columns: matchingColumns(),
		rows:    3,
		headerAdvice: errors.New(
			"the column table lives in columns.go"),
	}

	run := newRun(Options{})
	outcomes, err := Execute(context.Background(), ds, path, run)

	if err == nil {
		t.Fatal("Execute imported a sheet whose header does not match")
	}
	if !strings.Contains(err.Error(), "columns.go") {
		t.Errorf("err = %v, want the dataset's own advice", err)
	}
	if outcomes != nil {
		t.Errorf("outcomes = %v, want none", outcomes)
	}
	// Nothing was parsed and nothing was imported.
	want := []string{"Columns", "HeaderAdvice"}
	if strings.Join(ds.calls, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v, want %v", ds.calls, want)
	}
}

// -skip-header-check warns and continues, which is the escape hatch for a
// workbook that really has been restructured deliberately.
func TestSkipHeaderCheckImportsAnyway(t *testing.T) {
	path := writeSheet(t, []string{"Code", "Something Else"}, 2)
	ds := &recorder{columns: matchingColumns(), rows: 2}

	run := newRun(Options{SkipHeader: true})
	outcomes, err := Execute(context.Background(), ds, path, run)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(outcomes) != 2 {
		t.Errorf("%d outcomes, want 2", len(outcomes))
	}
	// HeaderAdvice is not consulted: the run was not stopped, so there
	// is nothing to advise about.
	for _, c := range ds.calls {
		if c == "HeaderAdvice" {
			t.Error("HeaderAdvice ran on a skipped header check")
		}
	}
}

// Parsed is the number Prepare found, BEFORE the limit, so a limited run
// still reports how big the workbook was. The limit changes only how many
// rows are imported.
func TestLimitStopsEarlyButParsedReportsTheWhole(t *testing.T) {
	path := writeSheet(t, []string{"Code", "Name"}, 10)
	ds := &recorder{columns: matchingColumns(), rows: 10}

	run := newRun(Options{Limit: 3})
	outcomes, err := Execute(context.Background(), ds, path, run)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if run.Count.Parsed != 10 {
		t.Errorf("Parsed = %d, want 10 — the limit should not change "+
			"what was parsed", run.Count.Parsed)
	}
	if len(ds.importedRows) != 3 {
		t.Errorf("imported %v, want three rows", ds.importedRows)
	}
	if len(outcomes) != 3 {
		t.Errorf("%d outcomes, want 3", len(outcomes))
	}
}

// A limit above the row count is not an error and not a truncation.
func TestLimitAboveTheRowCountImportsEverything(t *testing.T) {
	path := writeSheet(t, []string{"Code", "Name"}, 2)
	ds := &recorder{columns: matchingColumns(), rows: 2}

	run := newRun(Options{Limit: 99})
	if _, err := Execute(context.Background(), ds, path, run); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(ds.importedRows) != 2 {
		t.Errorf("imported %v, want both rows", ds.importedRows)
	}
}

// A cancelled context stops between rows rather than mid-row, and keeps
// what it already did. An import that threw away the completed rows would
// leave the operator with no record of what had been written.
func TestCancellationStopsBetweenRowsAndKeepsTheWork(t *testing.T) {
	path := writeSheet(t, []string{"Code", "Name"}, 10)

	ctx, cancel := context.WithCancel(context.Background())
	ds := &recorder{columns: matchingColumns(), rows: 10}
	ds.onImport = func(i int, run *Run) Outcome {
		if i == 2 {
			cancel()
		}
		run.Count.Created++
		return Outcome{ExcelRow: 10 + i, Status: StatusCreated}
	}

	outcomes, err := Execute(ctx, ds, path, newRun(Options{}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	// Rows 0, 1 and 2 ran; the check at the top of row 3 stopped it.
	if len(ds.importedRows) != 3 {
		t.Errorf("imported %v, want three rows before the stop",
			ds.importedRows)
	}
	if len(outcomes) != 3 {
		t.Errorf("%d outcomes, want the completed rows kept",
			len(outcomes))
	}
}

// Prepare's parse failures are merged with the imported rows and the whole
// lot is ordered by workbook row, so a reviewer can walk the report
// against the sheet instead of finding the failures in a block at the top.
func TestPrepareFailuresAreMergedAndSorted(t *testing.T) {
	path := writeSheet(t, []string{"Code", "Name"}, 3)

	ds := &recorder{
		columns: matchingColumns(),
		rows:    3,
		prepareOutcomes: []Outcome{
			{ExcelRow: 11, Status: StatusFailed, Label: "parse-11"},
			{ExcelRow: 13, Status: StatusFailed, Label: "parse-13"},
		},
	}
	// Imported rows land on 10, 12 and 14, interleaving with the above.
	ds.onImport = func(i int, run *Run) Outcome {
		run.Count.Created++
		return Outcome{ExcelRow: 10 + i*2, Status: StatusCreated,
			Label: fmt.Sprintf("import-%d", 10+i*2)}
	}

	outcomes, err := Execute(context.Background(), ds, path, newRun(
		Options{}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	var rows []int
	for _, o := range outcomes {
		rows = append(rows, o.ExcelRow)
	}
	want := []int{10, 11, 12, 13, 14}
	if fmt.Sprint(rows) != fmt.Sprint(want) {
		t.Errorf("rows = %v, want %v", rows, want)
	}
}

// An error from Prepare stops the run, and the outcomes it returned
// alongside are dropped: a dataset that could not prepare has not told a
// coherent story about the rows it managed.
func TestPrepareErrorStopsTheRun(t *testing.T) {
	path := writeSheet(t, []string{"Code", "Name"}, 3)

	ds := &recorder{
		columns:         matchingColumns(),
		rows:            3,
		prepareOutcomes: []Outcome{{ExcelRow: 11}},
		prepareErr:      errors.New("the lookup endpoint is down"),
	}

	outcomes, err := Execute(context.Background(), ds, path, newRun(
		Options{}))
	if err == nil {
		t.Fatal("Execute continued after Prepare failed")
	}
	if !strings.Contains(err.Error(), "lookup endpoint") {
		t.Errorf("err = %v, want Prepare's own error", err)
	}
	if outcomes != nil {
		t.Errorf("outcomes = %v, want none", outcomes)
	}
	if len(ds.importedRows) != 0 {
		t.Errorf("imported %v after a failed Prepare", ds.importedRows)
	}
}

// A workbook that will not open is one of the three things that stop a
// run, and the error has to name the file.
func TestMissingWorkbookIsReported(t *testing.T) {
	ds := &recorder{columns: matchingColumns()}
	path := filepath.Join(t.TempDir(), "absent.xlsx")

	_, err := Execute(context.Background(), ds, path, newRun(Options{}))
	if err == nil {
		t.Fatal("Execute opened a file that does not exist")
	}
	if !strings.Contains(err.Error(), "absent.xlsx") {
		t.Errorf("err = %v, want it to name the file", err)
	}
	if len(ds.calls) != 0 {
		t.Errorf("calls = %v, want none before the file opened",
			ds.calls)
	}
}

// A dataset with nothing to import is not an error: an empty sheet, or one
// whose rows were all rejected by Prepare, still produces a report.
func TestNoImportableRowsIsNotAnError(t *testing.T) {
	path := writeSheet(t, []string{"Code", "Name"}, 0)
	ds := &recorder{columns: matchingColumns(), rows: 0}

	outcomes, err := Execute(context.Background(), ds, path, newRun(
		Options{}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(outcomes) != 0 {
		t.Errorf("%d outcomes, want none", len(outcomes))
	}
	want := []string{"Columns", "Prepare"}
	if strings.Join(ds.calls, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v, want %v", ds.calls, want)
	}
}
