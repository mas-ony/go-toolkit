package rest

// Tests for table.go: GET on the collection and DELETE /:id, the DELETE
// of a table that only reads, and Guarded in a write of a handler's own,
// over the fixture of base_test.go.

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog"
)

// GET answers one page, read with the option filter builds around the
// page and limit, and a service failure with a 500 that names the list.
func TestGet(t *testing.T) {
	svc, app := serveRow()

	expect(t, send(t, app, "4", "GET", "/r?name=sev&page=2", ""),
		200, "ok")
	if svc.opt.Name == nil || *svc.opt.Name != "sev" ||
		svc.opt.Page != 2 || svc.opt.Limit != 10 {
		t.Errorf("read option: %+v", svc.opt)
	}

	svc.readErr = errors.New("down")
	expect(t, send(t, app, "4", "GET", "/r", ""),
		500, "failed to fetch row list")
}

// DELETE answers 200, a row the service did not match with 404, and a
// service failure with a 500 that names what failed and nothing more.
func TestDelete(t *testing.T) {
	svc, app := serveRow()

	expect(t, send(t, app, "4", "DELETE", "/r/7", ""), 200, "deleted")
	svc.deleteErr = errors.New("fk constraint on secret_table")
	res := send(t, app, "4", "DELETE", "/r/7", "")
	expect(t, res, 500, "failed to delete row")
	if strings.Contains(res.raw, "secret_table") {
		t.Errorf("the cause reached the client: %s", res.raw)
	}
	svc.deleteErr = sql.ErrNoRows
	expect(t, send(t, app, "4", "DELETE", "/r/7", ""),
		404, "row not found")

	// A row others still point at is the request's mistake, not an outage.
	svc.deleteErr = fmt.Errorf("row.Delete: %w", &mysql.MySQLError{
		Number: 1451, Message: "parent row in child_table"})
	res = send(t, app, "4", "DELETE", "/r/7", "")
	expect(t, res, 422, "row was rejected")
	if strings.Contains(res.raw, "child_table") {
		t.Errorf("the server's message reached the client: %s", res.raw)
	}
}

// A table built without remove serves GET, and answers a DELETE mounted
// all the same with the 405 Fiber gives a method no route serves.
func TestATableThatOnlyReads(t *testing.T) {
	_, app := serveCard()

	expect(t, send(t, app, "", "GET", "/l", ""), 200, "ok")
	res := send(t, app, "", "DELETE", "/l/7", "")
	if res.status != 405 || res.Success ||
		res.Message != fiber.ErrMethodNotAllowed.Message {
		t.Errorf("DELETE /l/7: %d %s", res.status, res.raw)
	}
}

// Guarded hands a write of a handler's own the key its route names, once
// the Guard, when there is one, admits the caller to that row. A key that
// is not one answers 400 before the Guard is asked.
func TestGuarded(t *testing.T) {
	svc := &fakeService{}
	h := newHandler(zerolog.Nop(), svc)
	app := newApp(h, svc)
	app.Post("/r/:id/copy", func(c fiber.Ctx) error {
		id, err := h.Guarded(c)
		if err != nil {
			return err
		}
		return OK(c, id)
	})
	copied := func(id string) result {
		return send(t, app, "4", "POST", "/r/"+id+"/copy", "")
	}

	expect(t, copied("8"), 200, "ok")

	var asked []int
	h.Guard = func(_ fiber.Ctx, id int) error {
		asked = append(asked, id)
		if id != 7 {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		return nil
	}
	res := copied("7")
	expect(t, res, 200, "ok")
	if string(res.Data) != "7" {
		t.Errorf("Guarded returned %s, want 7", res.Data)
	}
	expect(t, copied("8"), 403, "forbidden")
	expect(t, copied("x"), 400, "invalid id")
	if !slices.Equal(asked, []int{7, 8}) {
		t.Errorf("the Guard was asked about %v, want 7 and 8", asked)
	}
}
