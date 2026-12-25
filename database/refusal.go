package database

// Telling a row the table refuses from a database that has failed.

import (
	"errors"
	"fmt"

	"github.com/go-sql-driver/mysql"
	mssql "github.com/microsoft/go-mssqldb"
)

// ErrRejected is what Rejected wraps for a statement the table refused
// for the values it was sent: a NULL in a NOT NULL column, a value too
// long or out of range for its column, a value of the wrong type, a
// foreign key or CHECK constraint the row breaks, a parent row deleted
// while children still point at it, or a key that is already stored.
//
// It is about the row rather than the database, so a caller storing many
// rows records it against the row and goes on to the next. Any other
// error is the database's own, and the next row would most likely fail
// the same way.
var ErrRejected = errors.New("the table refused the row")

// ErrDuplicate is what Rejected wraps for a row whose key, primary or
// unique, the table already holds. It wraps ErrRejected in turn, since a
// key already stored is one of the refusals ErrRejected stands for, so
// a caller matching ErrRejected matches a duplicate as well, and one
// that has to tell a duplicate from the other refusals matches this.
var ErrDuplicate = fmt.Errorf("%w: the key is already stored", ErrRejected)

// Rejected returns err wrapped in ErrRejected, with the server's own
// message, when err is the answer of either engine to a row the table
// refused; see ErrRejected for which those are. A duplicate key is
// wrapped in ErrDuplicate, which wraps ErrRejected. It returns every
// other error as it came, and nil for nil, so it can be applied to the
// result of any statement:
//
//	_, err = tx.ExecContext(ctx, query, args...)
//	return database.Rejected(err)
//
// The server's message names the column or the key, and is kept because
// that is what the person who has to fix the row needs. It can quote the
// value that was refused, so it is no more fit for a client that did not
// send the row than the row itself is.
//
// The answer is told by the error's number, never by its text, which
// changes with the server's version and language. A duplicate key is
// among the refusals: where a table has a unique key, it is how a row
// that is already stored is kept from being stored again.
func Rejected(err error) error {
	if err == nil {
		return nil
	}
	if message, kind := refusal(err); kind != nil {
		return fmt.Errorf("%w: %s", kind, message)
	}
	return err
}

// Duplicate reports whether err is the answer of either engine to a row
// whose key, primary or unique, the table already holds: the driver's
// own error, alone or wrapped, as a repository's error wraps it, or one
// Rejected has already wrapped in ErrDuplicate. nil is not one.
//
//	if _, err := repo.Create(ctx, m); database.Duplicate(err) {
//		return nil, ErrCodeTaken
//	}
//
// It is for a create whose key the client chooses, such as a code or a
// date, where a key already stored is a mistake in the request rather
// than a failure of the database. Asking whether the key is free before
// the insert does not settle it: it costs a round trip and still loses
// to a concurrent insert, which only the key refuses. Reading the
// refusal answers both, in the statement that was sent anyway.
//
// Rejected and Duplicate read an error through the same table of
// numbers, so a refusal Duplicate reports is one Rejected wraps in
// ErrDuplicate.
func Duplicate(err error) bool {
	if errors.Is(err, ErrDuplicate) {
		return true
	}
	_, kind := refusal(err)
	return kind == ErrDuplicate
}

// refusal returns the server's message and the sentinel a refusal is
// wrapped in, ErrDuplicate for a key already stored and ErrRejected for
// the others, when err is either engine's answer to a row the table
// refused. kind is nil for every other error. Rejected and Duplicate
// both read err through it, so the two cannot disagree on a number.
//
// SQL Server has a number of its own for most of the types a value is
// converted to. The numbers for a value no conversion exists for, 206 and
// 257, are left out: they fault the type the program sent, so every row
// would get the same answer.
func refusal(err error) (message string, kind error) {
	var sqlServer mssql.Error
	if errors.As(err, &sqlServer) {
		switch sqlServer.Number {
		case 2601, 2627: // duplicate key: unique index, constraint
			return sqlServer.Message, ErrDuplicate
		case 515, // NULL in a NOT NULL column
			2628, 8152, // value too long
			8114, 235, 241, 245, 293, 295, 8169, // value of the wrong type
			8115, 220, 232, 242, 244, 248, // value out of range
			547: // FOREIGN KEY or CHECK constraint
			return sqlServer.Message, ErrRejected
		}
	}
	var mySQL *mysql.MySQLError
	if errors.As(err, &mySQL) {
		switch mySQL.Number {
		case 1062: // duplicate key
			return mySQL.Message, ErrDuplicate
		case 1048, // NULL in a NOT NULL column
			1406,                   // value too long
			1366, 1292, 1265, 3140, // value of the wrong type
			1264,       // value out of range
			1451, 1452, // foreign key: parent in use, parent missing
			1217, 1216, // the same, for an account without DDL rights
			3819, 4025: // CHECK constraint, on MySQL and on MariaDB
			return mySQL.Message, ErrRejected
		}
	}
	return "", nil
}
