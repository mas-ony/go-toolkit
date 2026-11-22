package rest

// Tests for crud.go: POST on the collection, GET /:id and PUT /:id, and
// the same endpoints of a table keyed by a code, over the fixture of
// base_test.go.

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

// POST answers 201 with the row as the service returns it, its generated
// id included.
func TestPost(t *testing.T) {
	svc, app := serveRow()

	res := send(t, app, "4", "POST", "/r", `{"name":"a","owner":4}`)
	expect(t, res, 201, "created")
	if svc.written == nil || *svc.written.ID != 100 ||
		*svc.written.Owner != 4 {
		t.Errorf("created row: %s", res.raw)
	}
}

// GET /:id answers the row, a missing one with 404, an id that is not
// one with request.ID's 400, and a service failure with a 500 that names
// what failed.
func TestGetByID(t *testing.T) {
	svc, app := serveRow()

	expect(t, send(t, app, "4", "GET", "/r/7", ""), 200, "ok")
	expect(t, send(t, app, "4", "GET", "/r/8", ""), 404, "row not found")
	expect(t, send(t, app, "4", "GET", "/r/x", ""), 400, "invalid id")

	svc.readByIDErr = errors.New("down")
	expect(t, send(t, app, "4", "GET", "/r/7", ""),
		500, "failed to fetch row")
}

// A CRUDOf keyed by a code keeps the code a POST body chose, answers a
// code already stored with 409, reads the code from its route on GET,
// PUT and DELETE, and writes the card its route names whatever code the
// body carries.
func TestCRUDOfANaturalKey(t *testing.T) {
	svc, app := serveCard()

	res := send(t, app, "", "POST", "/c", `{"code":"B2","name":"b"}`)
	expect(t, res, 201, "created")
	if !strings.Contains(string(res.Data), `"code":"B2"`) {
		t.Errorf("POST /c: %s", res.raw)
	}
	expect(t, send(t, app, "", "POST", "/c", `{"code":"A1","name":"a"}`),
		409, "card already exists")
	expect(t, send(t, app, "", "POST", "/c", `{"name":"a"}`),
		400, "code is required")

	res = send(t, app, "", "GET", "/c/A1", "")
	expect(t, res, 200, "ok")
	if !strings.Contains(string(res.Data), `"name":"first"`) {
		t.Errorf("GET /c/A1: %s", res.raw)
	}
	expect(t, send(t, app, "", "GET", "/c/Z9", ""), 404, "card not found")

	expect(t, send(t, app, "", "PUT", "/c/A1",
		`{"code":"B2","name":"renamed"}`), 200, "updated")
	if svc.written == nil || *svc.written.Code != "A1" ||
		*svc.rows["B2"].Name != "b" {
		t.Errorf("PUT /c/A1 wrote %+v over B2 %+v", svc.written,
			svc.rows["B2"])
	}
	expect(t, send(t, app, "", "PUT", "/c/Z9", `{"name":"z"}`),
		404, "card not found")

	expect(t, send(t, app, "", "DELETE", "/c/A1", ""), 200, "deleted")
	if svc.removed != "A1" {
		t.Errorf("DELETE /c/A1 removed %q", svc.removed)
	}
}

// PUT writes the row under the id of its route, leaving out the owner
// decode keeps for POST, and answers a row the service did not match
// with 404.
func TestPut(t *testing.T) {
	svc, app := serveRow()

	expect(t, send(t, app, "4", "PUT", "/r/7", `{"name":"b"}`),
		200, "updated")
	if *svc.written.ID != 7 || svc.written.Owner != nil {
		t.Errorf("PUT wrote %+v", svc.written)
	}
	svc.updateErr = sql.ErrNoRows
	expect(t, send(t, app, "4", "PUT", "/r/7", `{"name":"b"}`),
		404, "row not found")
}
