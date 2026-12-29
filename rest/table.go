package rest

import (
	"context"

	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/crud"
	"github.com/mas-ony/go-toolkit/request"
	"github.com/mas-ony/go-toolkit/response"
)

// TableOf serves the two endpoints every table has, whatever its key:
// GET on the collection, one page of the rows the query string selects,
// and DELETE on one row. T is the row, K the Go type of its key and O
// the read option of its service. A table keyed by an id is a Table.
type TableOf[T any, K comparable, O any] struct {
	Base

	// Guard, when set, runs before PUT and DELETE touch the row key
	// names, and returns the error to answer with when the caller may
	// not; RequireOwner builds one.
	Guard func(c fiber.Ctx, key K) error

	// key reads the key of the row a route names; see NewTableOf.
	key func(c fiber.Ctx) (K, error)
	// read and remove are the service's Read and Delete. remove is nil
	// for a table the API only reads.
	read   func(ctx context.Context, opt O) ([]T, int, error)
	remove func(ctx context.Context, key K) error
	// filter builds the read option of GET; see NewTableOf.
	filter func(c fiber.Ctx, lo crud.ListOption) (O, error)
}

// Table is the TableOf of a table keyed by an int, whose route names a
// row as /:id.
type Table[T, O any] = TableOf[T, int, O]

// idParam is the route parameter /:id names a row by, the one NewTable
// and NewCRUD read with request.ID, so every endpoint of a Table and a
// CRUD that addresses one row reads the same parameter.
const idParam = "id"

// Param returns a reader of the route parameter param, which parses it
// with parse, as NewTableOf and NewCRUDOf take one: request.ID for an
// id, request.Key for a code, request.Date for a date.
//
//	key := rest.Param("kode", request.Key)
func Param[K any](
	param string,
	parse func(c fiber.Ctx, param string) (K, error),
) func(c fiber.Ctx) (K, error) {
	return func(c fiber.Ctx) (K, error) { return parse(c, param) }
}

// NewTableOf returns a TableOf over the service methods read and remove,
// whose rows a route names by the parameter key reads, and which Param
// builds. filter builds the read option of GET from the query string,
// around the page and limit already parsed into lo, and returns the
// error to answer with for a query it refuses.
//
// remove is nil for a table the API only reads, such as a lookup, whose
// routes then mount no DELETE. Delete answers 405 should one be mounted
// all the same.
func NewTableOf[T any, K comparable, O any](
	b Base,
	key func(c fiber.Ctx) (K, error),
	read func(ctx context.Context, opt O) ([]T, int, error),
	remove func(ctx context.Context, key K) error,
	filter func(c fiber.Ctx, lo crud.ListOption) (O, error),
) *TableOf[T, K, O] {
	return &TableOf[T, K, O]{
		Base:   b,
		key:    key,
		read:   read,
		remove: remove,
		filter: filter,
	}
}

// NewTable returns a Table over the service methods read and remove: a
// NewTableOf whose rows a route names as /:id, read with request.ID.
// remove is nil for a table the API only reads, as it is there.
func NewTable[T, O any](
	b Base,
	read func(ctx context.Context, opt O) ([]T, int, error),
	remove func(ctx context.Context, id int) error,
	filter func(c fiber.Ctx, lo crud.ListOption) (O, error),
) *Table[T, O] {
	return NewTableOf(b, Param(idParam, request.ID), read, remove, filter)
}

// Key reads the key of the row the route names, as Delete and CRUDOf's
// GetByID and Put read it, and returns it, or the 400 to answer with
// when the parameter is not one. An endpoint of a handler's own that
// addresses one row reads its key here, or through Guarded when it
// writes the row, so that it reads the parameter the promoted ones read,
// in the same way.
func (h *TableOf[T, K, O]) Key(c fiber.Ctx) (K, error) {
	return h.key(c)
}

// Guarded reads the key of the row a write names and runs Check on it,
// and returns the key once the caller may write that row, or the error
// to answer with: the key's 400 or the Guard's refusal. Delete and
// CRUDOf's Put open with it, and so does a write of a handler's own, so
// every write holds the Guard to one order, before the row is touched
// and before a body is read:
//
//	id, err := h.Guarded(c)
//	if err != nil {
//		return err
//	}
func (h *TableOf[T, K, O]) Guarded(c fiber.Ctx) (K, error) {
	var zero K
	key, err := h.Key(c)
	if err != nil {
		return zero, err
	}
	if err := h.Check(c, key); err != nil {
		return zero, err
	}
	return key, nil
}

// Check runs the Guard, when there is one, on the row key names, and
// returns what it returns. Guarded calls it with the key its route names;
// a write whose row the route does not name calls it directly.
func (h *TableOf[T, K, O]) Check(c fiber.Ctx, key K) error {
	if h.Guard == nil {
		return nil
	}
	return h.Guard(c, key)
}

// Get handles GET on the collection: one page of the rows filter
// selects, as a response.Paginated. page and limit are read as
// request.Page reads them; the rest of the query string is filter's.
func (h *TableOf[T, K, O]) Get(c fiber.Ctx) error {
	page, limit := request.Page(c)
	lo := crud.ListOption{Page: page, Limit: limit}
	opt, err := h.filter(c, lo)
	if err != nil {
		return err
	}
	return List(c, h.Base, h.read, opt, lo)
}

// Delete handles DELETE on one row once the Guard admits the caller,
// and answers 200 "deleted". A table built without remove answers 405
// before it reads the key or runs the Guard, since no caller could be
// admitted to what it does not serve.
func (h *TableOf[T, K, O]) Delete(c fiber.Ctx) error {
	if h.remove == nil {
		return fiber.ErrMethodNotAllowed
	}
	key, err := h.Guarded(c)
	if err != nil {
		return err
	}
	if err := h.remove(c.Context(), key); err != nil {
		return h.Fail(c, err, "delete")
	}
	return Reply(c, fiber.StatusOK, "deleted", nil)
}

// List answers a GET on a collection with the page read returns for opt,
// as a response.Paginated. lo carries the page and limit opt was built
// around.
func List[T, O any](
	c fiber.Ctx,
	b Base,
	read func(ctx context.Context, opt O) ([]T, int, error),
	opt O,
	lo crud.ListOption,
) error {
	items, total, err := read(c.Context(), opt)
	if err != nil {
		return b.Internal(c, err, "failed to fetch "+b.Entity+" list")
	}
	return OK(c, response.NewPaginated(items, total, lo.Page, lo.Limit))
}
