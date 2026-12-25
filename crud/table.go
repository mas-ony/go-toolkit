package crud

import (
	"slices"

	"github.com/mas-ony/go-toolkit/database"
)

// TableSpec describes the table a repository owns. T is the model a row
// maps to and K the Go type of its key.
//
// Every field is written in code, and most reach the query text as
// written, so none may come from a request. NewBaseRepo keeps a pointer
// to the spec rather than a copy, so a spec must not change once a
// repository is built on it.
type TableSpec[T any, K comparable] struct {
	// Name is the unqualified table name. BaseRepo qualifies it with the
	// active namespace through database.Qualify, which quotes it when it
	// would not parse bare.
	Name string
	// Alias is the table alias the SELECT statements use.
	Alias string

	// Key is the primary-key column Create, Update, Patch and Delete
	// address. When Writable leaves it out, the database generates it on
	// INSERT, Create returns it, and K must be int, the type
	// database.InsertReturningID returns. When Writable lists it, the key
	// is natural: the caller supplies it, KeyOf reads it from the model,
	// and Updatable usually leaves it out.
	//
	// Cols lists the key under the same name, so that every SELECT
	// carries it; see database.SelectClause.
	Key string
	// KeyOf reads a natural key from m in the form Update binds and
	// Create returns, reporting false when m carries none. It is set
	// exactly when Writable lists Key.
	KeyOf func(m *T) (K, bool)

	// Cols maps caller-facing column names to the SQL expressions
	// emitted in the SELECT list. A name that is not a key here never
	// reaches SQL.
	Cols map[string]string
	// DefaultCols is the SELECT list used when the caller names none.
	DefaultCols []string

	// Writable is the ordered column list written by Create and Update.
	// It is the single source of truth for both statements, so a column
	// cannot be added to one and forgotten in the other. Each name is
	// also the db tag its value is bound from.
	Writable []string
	// Updatable is the column list Update writes when it differs from
	// Writable, e.g. to leave a write-once foreign key alone. Nil means
	// Writable.
	Updatable []string
	// Stamps are the columns Create and Update write after the Writable
	// or Updatable ones as COALESCE(:name, <now>): the value bound from
	// the model, or the server's clock, database.NowExpr, when that is
	// NULL, for a date a client may leave for the server to fill. Each
	// name is also the db tag its value is bound from. None may be the
	// key or be listed in Writable or Updatable, which would write it
	// twice. Patch writes those PatchStamps lists.
	Stamps []string
	// Patchable is the allowlist of columns Patch may write on their
	// own, without the rest of the row, such as a password that has an
	// endpoint of its own. Column names reach the SET clause as text,
	// not as bound values, so this list is a security boundary: Patch
	// refuses any other name before it builds SQL. It must not list Key.
	// Empty means Patch refuses every column.
	Patchable []string
	// PatchStamps are the stamps Patch writes after the columns it is
	// handed, as Create and Update write them, with nothing bound, so
	// the server's clock fills each: the column a row keeps the time of
	// its last change in, which a patch changes as surely as an Update
	// does. Each must be listed in Stamps, and none in Patchable, which
	// would let a patch name it and write it twice. Empty means Patch
	// stamps nothing.
	PatchStamps []string

	// SearchCols are the qualified columns ReadOption.Search matches,
	// ORed together. Empty means the repository has no search.
	SearchCols []string

	// SortCols is the ORDER BY allowlist. Fetch adds the key after the
	// columns a caller names, so rows that are equal in them keep one
	// order from page to page. A spec that allows the key itself lists
	// it as Fetch writes it, Alias.Key: SQL Server refuses a column
	// twice, however each is spelled.
	SortCols []string
	// DefaultSort is the ORDER BY used when the caller names none, or
	// only names columns outside SortCols. It is required: a list read
	// without it would send a bare ORDER BY. Fetch adds nothing to it,
	// so end it in the key as well.
	DefaultSort string
}

// column returns name as a statement writes it: bare when it parses bare
// on both engines, and quoted in the selected grammar otherwise, so a
// column named after a reserved word, user in T-SQL or rank in MySQL,
// needs nothing at the call site. It is database.Qualify without a
// namespace, so a column follows the rule a table name does, and a plain
// name never consults the grammar.
func column(name string) string {
	return database.Qualify("", name)
}

// columns is column applied to each of names.
func columns(names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = column(name)
	}
	return out
}

// values returns what a write sets each of names and then each of stamps
// to: the named parameter of the column's own name, and for a stamp that
// parameter or, when it is NULL, the server's clock. Create, Update and
// Patch all take their values from here, so a stamp is written alike by
// the three, and the grammar is consulted only when there is a stamp.
func values(names, stamps []string) []string {
	out := make([]string, 0, len(names)+len(stamps))
	for _, name := range names {
		out = append(out, ":"+name)
	}
	for _, name := range stamps {
		out = append(out,
			"COALESCE(:"+name+", "+database.NowExpr()+")")
	}
	return out
}

// check panics unless the key and the written columns are described
// consistently: KeyOf is set exactly when Writable lists the key, a
// generated key is an int, Patchable leaves the key out, since Patch
// binds the key under its column name beside the patched columns,
// Stamps names neither the key nor a column Writable or Updatable lists,
// which a statement would then write twice, and PatchStamps names only
// stamps, none of them Patchable, for the same reason, and DefaultSort
// is set, since every list read orders by it. A mismatch is a
// wiring mistake, so it stops the program when the repository is
// constructed rather than failing its first write.
//
// Every panic names the table the same way, through fail, so a mistake
// is reported as "crud: <Name>: <what is wrong>" whichever rule it broke.
func (s *TableSpec[T, K]) check() {
	fail := func(why string) { panic("crud: " + s.Name + ": " + why) }
	natural := slices.Contains(s.Writable, s.Key)
	if natural != (s.KeyOf != nil) {
		fail("KeyOf must be set exactly when Writable lists the key " +
			s.Key)
	}
	if _, isInt := any(*new(K)).(int); !natural && !isInt {
		fail("generated key " + s.Key + " needs K int")
	}
	if slices.Contains(s.Patchable, s.Key) {
		fail("Patchable lists the key " + s.Key)
	}
	for _, c := range s.Stamps {
		if c == s.Key || slices.Contains(s.Writable, c) ||
			slices.Contains(s.Updatable, c) {
			fail("stamp " + c +
				" is the key or a column Writable or Updatable lists")
		}
	}
	for _, c := range s.PatchStamps {
		if !slices.Contains(s.Stamps, c) ||
			slices.Contains(s.Patchable, c) {
			fail("patch stamp " + c +
				" is missing from Stamps or listed in Patchable")
		}
	}
	if s.DefaultSort == "" {
		fail("DefaultSort is empty, so a list read sends a bare ORDER BY")
	}
}
