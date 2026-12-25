//go:build integration

package database

// Integration tests for refusal.go: that the numbers it lists are the ones
// a server answers with. See dialect_integration_test.go for the harness.

import (
	"errors"
	"maps"
	"testing"

	"github.com/jmoiron/sqlx"
)

// Each value is one its column cannot hold, and the server's answer to it
// is a refused row. Which number that is depends on the engine, the
// column's type and the type the value was sent as, so each pair here is a
// number refusal could be missing.
func TestIntegrationRejectedReadsABadValue(t *testing.T) {
	bad := map[string][]any{
		"INT NOT NULL":      {nil, "abc", "99999999999", int64(1) << 40, 1e20},
		"INT CHECK (v > 0)": {-1},
		"SMALLINT":          {"abc", "70000", 70000, 1e10},
		"DECIMAL(5,2)":      {"abc", 123456, 1e9},
		"FLOAT":             {"abc", "1e999"},
		"DATE":              {"abc", "2026-02-30"},
		"DATETIME":          {"abc", "2026-02-30"},
		"VARCHAR(3)":        {"abcd"},
	}
	own := map[Dialect]map[string][]any{
		DialectMySQL: {
			"ENUM('a','b')": {"c"},
			"JSON":          {"{"},
			"INT UNSIGNED":  {-1},
		},
		DialectSQLServer: {
			"SMALLDATETIME":    {"abc", "1800-01-01"},
			"MONEY":            {"abc", 1e30},
			"SMALLMONEY":       {"abc", 1e10},
			"UNIQUEIDENTIFIER": {"abc"},
		},
	}
	forEachEngine(t, func(t *testing.T, db *sqlx.DB) {
		columns := maps.Clone(bad)
		maps.Copy(columns, own[activeDialect()])
		for column, values := range columns {
			table := scratchTable(t, db, "refusal",
				"CREATE TABLE %s (v "+column+")")
			insert := db.Rebind("INSERT INTO " + table + " (v) VALUES (?)")
			for _, v := range values {
				_, err := db.Exec(insert, v)
				if !errors.Is(Rejected(err), ErrRejected) {
					t.Errorf("%s given %#v: answered %v, want a refused row",
						column, v, err)
				}
			}
		}
	})
}
