package rest

// Tests for base.go, and the fixture every test file of this package
// shares: a fakeService, a CRUD over it whose caller is the user the
// X-User header names, and an app serving that CRUD under /r, and a read
// by name through Fetch under /n; and a cardService keyed by a code, and
// an app serving a CRUDOf over it under /c beside a Table that only
// reads under /l. Both start as a bareApp, which has server.ErrorHandler
// installed, so every status and message a test asserts is what a client
// receives.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bytedance/sonic"
	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/crud"
	"github.com/mas-ony/go-toolkit/database"
	"github.com/mas-ony/go-toolkit/internal/testutil"
	"github.com/mas-ony/go-toolkit/internal/testutil/fibertest"
	"github.com/mas-ony/go-toolkit/request"
	"github.com/mas-ony/go-toolkit/server"
	"github.com/rs/zerolog"
)

// row is a row of the fake table: an id, the user who owns it and a
// name.
type row struct {
	ID    *int    `json:"id"`
	Owner *int    `json:"owner"`
	Name  *string `json:"name"`
}

// rowOption is the read option of fakeService.
type rowOption struct {
	crud.ListOption
	Name *string
}

// rowRequest is the body of POST and PUT, and one item of POST /batch.
type rowRequest struct {
	Owner *int    `json:"owner"`
	Name  *string `json:"name"`
}

// rowBatch is the body of POST /batch.
type rowBatch struct {
	Parent *int         `json:"parent"`
	Items  []rowRequest `json:"items"`
}

// card is a row of a fake table keyed by a code the client chooses, and
// the body of its POST and PUT.
type card struct {
	Code *string `json:"code"`
	Name *string `json:"name"`
}

// cardService is a crud.ServiceOf over cards, keyed by their code. A
// create under a code already stored fails as a repository's would, with
// the duplicate key database.Rejected wraps; a write to a code no card
// carries fails with sql.ErrNoRows. written and removed record what
// Update and Delete were handed.
type cardService struct {
	rows    map[string]*card
	written *card
	removed string
}

// errTaken is the error cardService's Create answers a code already
// stored with, the server's message naming the key as MySQL's does.
var errTaken = fmt.Errorf("card.Create: %w: Duplicate entry for key "+
	"'card.PRIMARY'", database.ErrDuplicate)

// fakeService is a crud.Service over rows. Each method fails with its
// error field when that is set, and records that it ran and what it was
// given.
type fakeService struct {
	rows map[int]*row

	createErr, readErr, readByIDErr, updateErr, deleteErr error

	calls   []string
	opt     rowOption
	written *row
	batch   []row
}

// result is a decoded response.
type result struct {
	status  int
	raw     string
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

var (
	_ crud.Service[row, rowOption]            = (*fakeService)(nil)
	_ crud.ServiceOf[card, string, rowOption] = (*cardService)(nil)
)

// reply sends req to app and decodes the envelope it gets back.
func reply(t *testing.T, app *fiber.App, req *http.Request) result {
	t.Helper()
	status, raw := fibertest.Send(t, app, req)
	res := result{status: status, raw: string(raw)}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("%s %s: %v: %s", req.Method, req.URL, err, raw)
	}
	return res
}

// send sends one request to app as the user named, "" for none, with
// body as written, and returns its reply.
func send(
	t *testing.T,
	app *fiber.App,
	user, method, path, body string,
) result {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if user != "" {
		req.Header.Set("X-User", user)
	}
	return reply(t, app, req)
}

// expect fails t unless res carries status and msg.
func expect(t *testing.T, res result, status int, msg string) {
	t.Helper()
	if res.status != status || res.Message != msg {
		t.Errorf("got %d %q, want %d %q (%s)",
			res.status, res.Message, status, msg, res.raw)
	}
}

// serveRow returns a fakeService holding row 7, which user 4 owns, and an
// app serving a CRUD over it that logs nowhere.
func serveRow() (*fakeService, *fiber.App) {
	svc := &fakeService{rows: map[int]*row{
		7: {ID: new(7), Owner: new(4), Name: new("seven")},
	}}
	return svc, newApp(newHandler(zerolog.Nop(), svc), svc)
}

// newHandler returns a CRUD over svc whose caller is the user the X-User
// header names. Its filter reads ?name=, and its decode requires a name
// and takes the owner on POST only.
func newHandler(
	log zerolog.Logger,
	svc *fakeService,
) *CRUD[row, *row, rowOption] {
	b := NewBase(log, "row", "row")
	b.Caller = func(c fiber.Ctx) int {
		n, _ := strconv.Atoi(c.Get("X-User"))
		return n
	}
	filter := func(c fiber.Ctx, lo crud.ListOption) (rowOption, error) {
		return rowOption{ListOption: lo,
			Name: request.StringPtr(c, "name")}, nil
	}
	decode := func(c fiber.Ctx, create bool) (*row, error) {
		var req rowRequest
		if err := b.Bind(c, &req); err != nil {
			return nil, err
		}
		if err := Required(req.Name, "name"); err != nil {
			return nil, err
		}
		r := &row{Name: req.Name}
		if create {
			r.Owner = req.Owner
		}
		return r, nil
	}
	return NewCRUD(b, svc, filter, decode)
}

// bareApp returns an app without a route that renders errors with
// server.ErrorHandler.
func bareApp() *fiber.App {
	return fiber.New(fiber.Config{
		ErrorHandler: server.ErrorHandler(zerolog.Nop(), "request_id"),
	})
}

// newApp returns a bareApp that serves h under /r, with POST /r/batch
// over svc, and GET /n/:name, a row read by its name through Fetch, as a
// table keyed by a natural key reads one.
func newApp(h *CRUD[row, *row, rowOption], svc *fakeService) *fiber.App {
	app := bareApp()
	app.Get("/n/:name", func(c fiber.Ctx) error {
		r, err := Fetch(c, h.Base, c.Params("name"), svc.ReadByName)
		if err != nil {
			return err
		}
		return OK(c, r)
	})
	app.Post("/r/batch", func(c fiber.Ctx) error {
		var req rowBatch
		if err := h.Bind(c, &req); err != nil {
			return err
		}
		rows, err := BatchRows(req.Items, req.Parent, "parent",
			func(item rowRequest) row {
				return row{Owner: req.Parent, Name: item.Name}
			})
		if err != nil {
			return err
		}
		return CreateBatch(c, h.Base, svc.CreateBatch, rows)
	})
	app.Post("/r", h.Post)
	app.Get("/r", h.Get)
	app.Get("/r/:id", h.GetByID)
	app.Put("/r/:id", h.Put)
	app.Delete("/r/:id", h.Delete)
	return app
}

// serveCard returns a cardService holding card A1, and an app serving a
// CRUDOf over it under /c, its cards named by the code request.Key reads,
// and a Table over a fakeService under /l built without remove, with its
// DELETE mounted all the same. The CRUDOf's decode requires a code on
// POST only, since on PUT the route names the card.
func serveCard() (*cardService, *fiber.App) {
	svc := &cardService{rows: map[string]*card{
		"A1": {Code: new("A1"), Name: new("first")},
	}}
	b := NewBase(zerolog.Nop(), "card", "card")
	filter := func(c fiber.Ctx, lo crud.ListOption) (rowOption, error) {
		return rowOption{ListOption: lo}, nil
	}
	decode := func(c fiber.Ctx, create bool) (*card, error) {
		var m card
		if err := b.Bind(c, &m); err != nil {
			return nil, err
		}
		if create {
			if err := Required(m.Code, "code"); err != nil {
				return nil, err
			}
		}
		return &m, nil
	}
	h := NewCRUDOf(b, Param("code", request.Key), svc, filter, decode,
		func(m *card, code string) { m.Code = &code })

	rows := &fakeService{rows: map[int]*row{}}
	lookup := NewTable(NewBase(zerolog.Nop(), "row", "row"), rows.Read,
		nil, filter)

	app := bareApp()
	app.Post("/c", h.Post)
	app.Get("/c", h.Get)
	app.Get("/c/:code", h.GetByID)
	app.Put("/c/:code", h.Put)
	app.Delete("/c/:code", h.Delete)
	app.Get("/l", lookup.Get)
	app.Delete("/l/:id", lookup.Delete)
	return svc, app
}

func (s *cardService) Create(_ context.Context, c *card) (*card, error) {
	if _, taken := s.rows[*c.Code]; taken {
		return nil, errTaken
	}
	s.rows[*c.Code] = c
	return c, nil
}

func (s *cardService) Read(
	_ context.Context,
	_ rowOption,
) ([]card, int, error) {
	var items []card
	for _, c := range s.rows {
		items = append(items, *c)
	}
	return items, len(items), nil
}

func (s *cardService) ReadByID(
	_ context.Context,
	code string,
) (*card, error) {
	return s.rows[code], nil
}

func (s *cardService) Update(_ context.Context, c *card) error {
	if _, ok := s.rows[*c.Code]; !ok {
		return sql.ErrNoRows
	}
	s.rows[*c.Code], s.written = c, c
	return nil
}

func (s *cardService) Delete(_ context.Context, code string) error {
	if _, ok := s.rows[code]; !ok {
		return sql.ErrNoRows
	}
	delete(s.rows, code)
	s.removed = code
	return nil
}

// called reports whether the method name ran.
func (f *fakeService) called(name string) bool {
	return slices.Contains(f.calls, name)
}

// Create gives r the id 100, as an insert would, and keeps it as the row
// written.
func (f *fakeService) Create(_ context.Context, r *row) (*row, error) {
	f.calls = append(f.calls, "Create")
	if f.createErr != nil {
		return nil, f.createErr
	}
	r.SetID(100)
	f.written = r
	return r, nil
}

// CreateBatch keeps rows as the batch written and returns a pointer to
// each, in order. It fails as Create does.
func (f *fakeService) CreateBatch(
	_ context.Context,
	rows []row,
) ([]*row, error) {
	f.calls = append(f.calls, "CreateBatch")
	if f.createErr != nil {
		return nil, f.createErr
	}
	f.batch = rows
	out := make([]*row, len(rows))
	for i := range rows {
		out[i] = &rows[i]
	}
	return out, nil
}

// Read keeps opt as the option it was given and returns every row, in no
// particular order, with their number as the total.
func (f *fakeService) Read(
	_ context.Context,
	opt rowOption,
) ([]row, int, error) {
	f.calls = append(f.calls, "Read")
	f.opt = opt
	if f.readErr != nil {
		return nil, 0, f.readErr
	}
	var items []row
	for _, r := range f.rows {
		items = append(items, *r)
	}
	return items, len(items), nil
}

// ReadByID returns the row kept under id, or nil when there is none.
func (f *fakeService) ReadByID(_ context.Context, id int) (*row, error) {
	f.calls = append(f.calls, "ReadByID")
	if f.readByIDErr != nil {
		return nil, f.readByIDErr
	}
	return f.rows[id], nil
}

// ReadByName returns the row named name, or nil, and fails as ReadByID
// does.
func (f *fakeService) ReadByName(
	_ context.Context,
	name string,
) (*row, error) {
	f.calls = append(f.calls, "ReadByName")
	if f.readByIDErr != nil {
		return nil, f.readByIDErr
	}
	for _, r := range f.rows {
		if r.Name != nil && *r.Name == name {
			return r, nil
		}
	}
	return nil, nil
}

// Update keeps r as the row written, whether or not it then fails.
func (f *fakeService) Update(_ context.Context, r *row) error {
	f.calls = append(f.calls, "Update")
	f.written = r
	return f.updateErr
}

// Delete removes nothing: a test reads that it ran, not what is left.
func (f *fakeService) Delete(_ context.Context, _ int) error {
	f.calls = append(f.calls, "Delete")
	return f.deleteErr
}

// SetID takes the id a route or an insert gives the row.
func (r *row) SetID(id int) { r.ID = &id }

// A body that does not decode is answered with Bind's 400, and one that
// leaves out a field the handler needs with Required's.
func TestBindAndRequired(t *testing.T) {
	_, app := serveRow()

	expect(t, send(t, app, "4", "POST", "/r", `{`),
		400, "invalid request body")
	expect(t, send(t, app, "4", "POST", "/r", `{"owner":4}`),
		400, "name is required")
}

// A body that does not decode is logged without its text, which can hold a
// password. The error quotes it when sonic decodes, as it does in an app
// built from config.FiberConfig.
func TestBindLogsNothingOfTheBody(t *testing.T) {
	var buf bytes.Buffer
	b := NewBase(zerolog.New(&buf), "login", "user")
	app := fiber.New(fiber.Config{JSONDecoder: sonic.Unmarshal})
	app.Post("/login", func(c fiber.Ctx) error {
		var req struct {
			PIN int `json:"pin"`
		}
		return b.Bind(c, &req)
	})
	req := httptest.NewRequest("POST", "/login",
		strings.NewReader(`{"password":"hunter2","pin":"x"}`))
	if status, _ := fibertest.Send(t, app, req); status != 400 {
		t.Errorf("answered %d, want 400", status)
	}
	if got := buf.String(); strings.Contains(got, "hunter2") ||
		!strings.Contains(got, "failed to bind request body") {
		t.Errorf("the log line: %s", got)
	}
}

// Fetch answers a read by a key that is not an int as GetByID answers
// one by id: the row, 404 with the Missing message when there is none,
// and a 500 that names what failed when the read fails.
func TestFetch(t *testing.T) {
	svc, app := serveRow()

	res := send(t, app, "4", "GET", "/n/seven", "")
	expect(t, res, 200, "ok")
	if !strings.Contains(string(res.Data), `"id":7`) {
		t.Errorf("GET /n/seven: %s", res.raw)
	}
	expect(t, send(t, app, "4", "GET", "/n/eight", ""),
		404, "row not found")

	svc.readByIDErr = errors.New("down")
	expect(t, send(t, app, "4", "GET", "/n/seven", ""),
		500, "failed to fetch row")
}

// A key the table already holds answers 409 "<entity> already exists",
// and is logged once at warn level with the server's message, which
// names the key and does not reach the client.
func TestADuplicateKeyAnswers409(t *testing.T) {
	var buf bytes.Buffer
	svc := &fakeService{
		rows: map[int]*row{},
		createErr: fmt.Errorf("row.Create: %w: Duplicate entry for key "+
			"'uq_row_name'", database.ErrDuplicate),
	}
	app := newApp(newHandler(zerolog.New(&buf), svc), svc)

	res := send(t, app, "4", "POST", "/r", `{"name":"a"}`)
	expect(t, res, 409, "row already exists")
	if strings.Contains(res.raw, "uq_row_name") {
		t.Errorf("the server's message reached the client: %s", res.raw)
	}
	lines := testutil.LogLines(t, buf.Bytes())
	if len(lines) != 1 || lines[0]["level"] != "warn" ||
		lines[0]["message"] != "row already exists" ||
		!strings.Contains(fmt.Sprint(lines[0]["error"]), "uq_row_name") {
		t.Errorf("409 log: %s", buf.Bytes())
	}
}

// A 500 is logged once at error level with its cause, and a refusal at
// warn level with the caller.
func TestLogging(t *testing.T) {
	var buf bytes.Buffer
	svc := &fakeService{
		rows:      map[int]*row{7: {ID: new(7), Owner: new(4)}},
		deleteErr: errors.New("disk on fire"),
	}
	h := newHandler(zerolog.New(&buf), svc)
	h.Guard = RequireOwner(h.Base, svc.ReadByID,
		func(r *row) *int { return r.Owner }, nil)
	app := newApp(h, svc)

	send(t, app, "4", "DELETE", "/r/7", "")
	send(t, app, "5", "DELETE", "/r/7", "")
	lines := testutil.LogLines(t, buf.Bytes())
	if len(lines) != 2 {
		t.Fatalf("%d log lines, want 2: %s", len(lines), buf.Bytes())
	}
	failed, denied := lines[0], lines[1]
	if failed["level"] != "error" || failed["error"] != "disk on fire" ||
		failed["message"] != "failed to delete row" ||
		failed["handler"] != "row" || failed["method"] != "DELETE" ||
		failed["path"] != "/r/7" {
		t.Errorf("500 log: %v", failed)
	}
	if denied["level"] != "warn" || denied["caller"] != float64(5) ||
		denied["message"] != "row denied: not owned by the caller" {
		t.Errorf("403 log: %v", denied)
	}
}
