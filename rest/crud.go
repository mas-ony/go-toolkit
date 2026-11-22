package rest

import (
	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/crud"
	"github.com/mas-ony/go-toolkit/request"
)

// CRUDOf serves the five endpoints of a table whose service is a
// crud.ServiceOf, whatever its key: GET on the collection and DELETE on
// one row from TableOf, and POST on the collection and GET and PUT on
// one row. T is the row, K the Go type of its key and O the service's
// read option. A table keyed by an id the database generates is a CRUD.
type CRUDOf[T any, K comparable, O any] struct {
	*TableOf[T, K, O]

	// svc is the table's service.
	svc crud.ServiceOf[T, K, O]
	// decode reads the body of POST and PUT; see NewCRUDOf.
	decode func(c fiber.Ctx, create bool) (*T, error)
	// setKey puts the key PUT's route names on the row decode returns.
	setKey func(row *T, key K)
}

// CRUD is the CRUDOf of a table keyed by an int the database generates,
// whose service is a crud.Service and whose route names a row as /:id.
//
// PT, the pointer type of T, takes no part in the type, so that
// CRUD[Unit, *Unit, O] is CRUDOf[Unit, int, O]. NewCRUD sets the id of
// PUT's route through it, and a handler that embeds a CRUD spells it as
// NewCRUD's result is spelled.
type CRUD[T any, PT crud.Keyed[T], O any] = CRUDOf[T, int, O]

// NewCRUDOf returns a CRUDOf over svc, whose rows a route names by the
// parameter key reads, which Param builds, and with filter as
// NewTableOf's.
//
// decode binds the body of POST (create true) or PUT, usually with
// Base.Bind, checks it, and returns the row it describes or the error to
// answer with. setKey puts the key of PUT's route on that row once
// decode returns it, so a body that names another key still writes the
// row the route names, and the Guard's answer holds for the row
// written. On POST the row keeps whatever key decode gave it: none, for
// a key the database generates, or the one the client chose.
//
// T, K and O are inferred.
func NewCRUDOf[T any, K comparable, O any](
	b Base,
	key func(c fiber.Ctx) (K, error),
	svc crud.ServiceOf[T, K, O],
	filter func(c fiber.Ctx, lo crud.ListOption) (O, error),
	decode func(c fiber.Ctx, create bool) (*T, error),
	setKey func(row *T, key K),
) *CRUDOf[T, K, O] {
	return &CRUDOf[T, K, O]{
		TableOf: NewTableOf(b, key, svc.Read, svc.Delete, filter),
		svc:     svc,
		decode:  decode,
		setKey:  setKey,
	}
}

// NewCRUD returns a CRUD over svc: a NewCRUDOf whose rows a route names
// as /:id, read with request.ID and set on PUT's row through PT, with
// filter and decode as there. On PUT the id comes from the route, so
// decode leaves it out.
//
// PT and O are inferred, and T as well when decode or svc names it.
func NewCRUD[T any, PT crud.Keyed[T], O any](
	b Base,
	svc crud.Service[T, O],
	filter func(c fiber.Ctx, lo crud.ListOption) (O, error),
	decode func(c fiber.Ctx, create bool) (*T, error),
) *CRUD[T, PT, O] {
	return NewCRUDOf(b, Param(idParam, request.ID), svc, filter, decode,
		func(row *T, id int) { PT(row).SetID(id) })
}

// Post handles POST on the collection and answers 201 "created" with the
// row as the service returns it, its generated key included.
func (h *CRUDOf[T, K, O]) Post(c fiber.Ctx) error {
	row, err := h.decode(c, true)
	if err != nil {
		return err
	}
	saved, err := h.svc.Create(c.Context(), row)
	return h.created(c, saved, err)
}

// GetByID handles GET on one row: the row, or 404 with the Missing
// message. The name is the service's, ReadByID, whatever the key.
func (h *CRUDOf[T, K, O]) GetByID(c fiber.Ctx) error {
	key, err := h.Key(c)
	if err != nil {
		return err
	}
	row, err := Fetch(c, h.Base, key, h.svc.ReadByID)
	if err != nil {
		return err
	}
	return OK(c, row)
}

// Put handles PUT on one row once the Guard admits the caller, and
// answers 200 "updated" with the row as written. The service writes
// every updatable column, so a field the body leaves out is stored as
// NULL.
func (h *CRUDOf[T, K, O]) Put(c fiber.Ctx) error {
	key, err := h.guarded(c)
	if err != nil {
		return err
	}
	row, err := h.decode(c, false)
	if err != nil {
		return err
	}
	h.setKey(row, key)
	if err := h.svc.Update(c.Context(), row); err != nil {
		return h.Fail(c, err, "update")
	}
	return Reply(c, fiber.StatusOK, "updated", row)
}
