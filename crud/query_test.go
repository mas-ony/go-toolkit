package crud

// Tests for query.go. The builders inspect strings and open nothing, so
// each test asserts the text and the arguments a Query holds; repo_test.go
// shows the same text reaching a driver.

import (
	"reflect"
	"testing"

	"github.com/mas-ony/go-toolkit/internal/testutil/sqltest"
)

// wantQuery fails t unless q holds exactly sql and args.
func wantQuery(t *testing.T, q *Query, sql string, args map[string]any) {
	t.Helper()
	if q.sql != sql {
		t.Errorf("sql:\ngot  %q\nwant %q", q.sql, sql)
	}
	if !reflect.DeepEqual(q.args, args) {
		t.Errorf("args = %#v, want %#v", q.args, args)
	}
}

// NewSelect opens the WHERE clause with a tautology, so every predicate
// after it is appended the same way.
func TestNewSelect(t *testing.T) {
	q := NewSelect("t.id, t.code", "app.item AS t")
	wantQuery(t, q, "SELECT t.id, t.code\nFROM app.item AS t\nWHERE (1=1)",
		map[string]any{})
	if q.single || q.prefix != "" {
		t.Errorf("a new query is single %t with prefix %q",
			q.single, q.prefix)
	}
}

// And appends a parenthesised predicate, Bind sets its parameter, and One
// marks a lookup.
func TestAndBindAndOne(t *testing.T) {
	q := NewSelect("t.id", "t").
		And("t.a = :a OR t.b = :a").Bind("a", 1).One()
	wantQuery(t, q, "SELECT t.id\nFROM t\nWHERE (1=1)"+
		"\n  AND (t.a = :a OR t.b = :a)", map[string]any{"a": 1})
	if !q.single {
		t.Error("One did not mark the query")
	}
}

// Each value helper filters only when it has a value: a nil pointer and
// an empty slice add nothing, so an unset field of a read option is no
// filter.
func TestValueHelpersSkipAnAbsentValue(t *testing.T) {
	q := NewSelect("t.id", "t")
	AndEq[int](q, "t.a", "a", nil)
	AndCmp[int](q, "t.b", ">=", "b", nil)
	AndLike(q, "t.c", "c", nil)
	AndAnyLike(q, "d", nil, "t.d")
	AndAnyLike(q, "e", new("x"))
	AndIn[int](q, "t.f", "f", nil)
	wantQuery(t, q, "SELECT t.id\nFROM t\nWHERE (1=1)", map[string]any{})
}

// The value helpers bind what they are given under the parameter name
// they are given, and a LIKE escapes the pattern's own metacharacters.
func TestValueHelpers(t *testing.T) {
	q := NewSelect("t.id", "t")
	AndEq(q, "t.a", "a", new(1))
	AndCmp(q, "t.b", ">=", "b", new("2026-01-01"))
	AndLike(q, "t.c", "c", new("50%_off"))
	AndAnyLike(q, "s", new("x"), "t.d", "t.e")
	AndIn(q, "t.f", "f", []int{3, 4})
	wantQuery(t, q, "SELECT t.id\nFROM t\nWHERE (1=1)"+
		"\n  AND (t.a = :a)"+
		"\n  AND (t.b >= :b)"+
		"\n  AND (t.c LIKE :c ESCAPE '!')"+
		"\n  AND (t.d LIKE :s ESCAPE '!'\n    OR t.e LIKE :s ESCAPE '!')"+
		"\n  AND (t.f IN (:f_0, :f_1))",
		map[string]any{
			"a":   1,
			"b":   "2026-01-01",
			"c":   "%50!%!_off%",
			"s":   "%x%",
			"f_0": 3,
			"f_1": 4,
		})
}

// A later Prepend goes in front of an earlier one, and neither touches
// the SELECT.
func TestPrepend(t *testing.T) {
	q := NewSelect("t.id", "t").Prepend("B").Prepend("A")
	if q.prefix != "A\nB\n" {
		t.Errorf("prefix = %q, want %q", q.prefix, "A\nB\n")
	}
	wantQuery(t, q, "SELECT t.id\nFROM t\nWHERE (1=1)", map[string]any{})
}

// SQL returns the statement with its prefix, and Args the values bound
// to it, as a copy that can be changed without changing the Query.
func TestSQLAndArgs(t *testing.T) {
	q := NewSelect("t.id", "t").Prepend("WITH w AS (SELECT 1 AS n)")
	AndEq(q, "t.a", "a", new(1))

	want := "WITH w AS (SELECT 1 AS n)\nSELECT t.id\nFROM t" +
		"\nWHERE (1=1)\n  AND (t.a = :a)"
	if got := q.SQL(); got != want {
		t.Errorf("SQL:\ngot  %q\nwant %q", got, want)
	}
	args := q.Args()
	if !reflect.DeepEqual(args, map[string]any{"a": 1}) {
		t.Errorf("Args = %#v, want a: 1", args)
	}
	args["a"], args["b"] = 2, 3
	if !reflect.DeepEqual(q.args, map[string]any{"a": 1}) {
		t.Errorf("changing what Args returned changed the Query: %#v",
			q.args)
	}
}

// A repository's own filters are read off the Query its Read builds,
// with no driver to receive it: a repository over no database builds its
// statements as any other does, since nothing is sent before Fetch.
func TestAReadsFiltersWithoutADriver(t *testing.T) {
	r := newItemRepo(nil)
	from := "SELECT " + sqltest.Selected("i.id", "i.code", "i.title") +
		"\nFROM item AS i\nWHERE (1=1)"

	q := r.query(itemReadOption{Code: new("A-1")})
	if got, want := q.SQL(), from+"\n  AND (i.code = :code)"; got != want {
		t.Errorf("filtered:\ngot  %q\nwant %q", got, want)
	}
	if got := q.Args(); !reflect.DeepEqual(got,
		map[string]any{"code": "A-1"}) {
		t.Errorf("filtered: Args = %#v, want code: A-1", got)
	}

	// A lookup by key leaves the table's own filters out.
	q = r.query(itemReadOption{ReadOption: ReadOption[int]{ID: new(7)},
		Code: new("A-1")})
	if got, want := q.SQL(), from+"\n  AND (i.id = :id)"; got != want {
		t.Errorf("lookup:\ngot  %q\nwant %q", got, want)
	}
	if got := q.Args(); !reflect.DeepEqual(got, map[string]any{"id": 7}) {
		t.Errorf("lookup: Args = %#v, want id: 7", got)
	}
}
