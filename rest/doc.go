// Package rest is the HTTP side of package crud: the endpoints of a table
// whose service is a crud.ServiceOf, and the pieces an endpoint of a
// handler's own is written with.
//
// TableOf serves the two endpoints every table has, GET on the
// collection and DELETE on one row. CRUDOf adds POST on the collection,
// and GET and PUT on one row, over a crud.ServiceOf. Both are generic in
// the key. Table and CRUD are the two for a table keyed by an id, whose
// route names a row as /:id; NewTableOf and NewCRUDOf take the reader of
// any other key, a code or a date, which Param builds. A handler embeds
// the one that fits and adds endpoints, or declares one of the same
// name, which shadows the promoted one. Either way a handler keeps only
// what is its own: the request body, how that body becomes a row, the
// list filters and any access rule.
//
//	type UnitHandler struct {
//		*rest.CRUD[Unit, *Unit, UnitReadOption]
//	}
//
//	func NewUnitHandler(log zerolog.Logger, svc UnitService) *UnitHandler {
//		h := &UnitHandler{}
//		h.CRUD = rest.NewCRUD(rest.NewBase(log, "unit", "unit"),
//			svc, h.filter, h.decode)
//		return h
//	}
//
// A table keyed by a code its rows carry says which parameter names a
// row, how to read it, and how a row takes the key PUT's route names:
//
//	h.CRUDOf = rest.NewCRUDOf(rest.NewBase(log, "card", "card"),
//		rest.Param("kode", request.Key), svc, h.filter, h.decode,
//		func(c *Card, kode string) { c.Kode = &kode })
//
// A table the API only reads is a TableOf built without remove, whose
// routes mount GET on the collection and no DELETE; an endpoint that
// reads one of its rows is written with Key and Fetch.
//
// Base, Fetch, List, BatchRows, CreateBatch and RequireOwner are what an
// endpoint of a handler's own is written with, so it answers as the
// promoted ones do. Fetch takes a key of any type, so an endpoint of a
// table keyed by a date or a code reads its row as GetByID reads one by
// id, and Key reads that key from the route as the promoted endpoints
// read it. Base.Bind reads a JSON body and Base.ReadFile an uploaded
// file, and Base.SendFile sends a stored one.
//
// # Errors are returned, never written
//
// Every failure is answered by returning a *fiber.Error, which
// server.ErrorHandler renders in response's envelope, as every success
// is rendered. A helper that checks something returns such an error for
// its caller to return in turn. One that wrote the response itself would
// get nil back from c.JSON, and its caller would carry on and overwrite
// the response it meant to stop at; package request keeps the same rule
// for the same reason.
//
// # What is logged, and where
//
// A 500 carries only a message naming what failed, "failed to <action>
// <entity>". The error behind it is logged here, once, at error level,
// with the request's method and path, and never sent to the client: this
// is the HTTP layer that the crud documentation says logs a failure where
// it answers 500. A body that does not decode, a refused caller, a row
// the table refused and a stored file SendFile cannot send are logged at
// warn level, the refusal with the caller's id when Base.Caller is set,
// the row with the server's message and the file with its path on disk.
// Any other 404 is not logged, nor is a file ReadFile refuses.
//
// sql.ErrNoRows from a service, a write that matched no row, answers 404
// with the handler's Missing message rather than 500, and a key the
// table already holds, which database.Duplicate reads, answers 409
// "<entity> already exists": a row whose key the client chose, or a
// value a unique index holds once, is the request's mistake rather than
// a failure of the server. Any other row the table refuses, which
// database.Rejected reads, answers 422 "<entity> was rejected" for the
// same reason: a value its column cannot hold, a foreign key or CHECK
// the row breaks, or a delete of a row others still point at.
//
// # Writes are guarded before the body is read
//
// TableOf.Guard, when set, runs before PUT and DELETE touch the row, and
// before PUT decodes its body, so a caller the guard refuses learns
// nothing from how the body would have been checked. RequireOwner builds
// the usual guard. A write of a handler's own opens with Guarded, as PUT
// and DELETE do, which returns the route's key once the guard has admitted
// the caller. PUT writes the row its route names whatever key the body
// carries, since the guard has admitted the caller to that row and no
// other.
//
// # An upload is checked before it is read
//
// Base.ReadFile makes the checks fileutil leaves to the edge, on the name
// the file is stored under and on its counted size, and only then reads
// it. A name too long and an empty file answer 400, a file too large 413
// and a type the service does not take 415. The limits and the types are
// fileutil's, which a service sets once at startup.
//
// # A stored file is sent as it is on disk
//
// Base.SendFile sends the version on disk at each request, so a file
// replaced under its name, as fileutil.Write replaces one, is seen at
// once. c.SendFile alone can answer with the version before it, from a
// file Fiber still holds open or from the browser's own copy.
//
// # What the tests hold in place
//
// The unit suite drives every endpoint through a real Fiber router, with
// server.ErrorHandler installed, over a fake service, so each status and
// message asserted is what a client receives: the 201, 200 and 404
// paths, the 400s of Bind and Required, the 500 that keeps its cause in
// the log, the 409 of a key already stored, Fetch's answers over a key
// that is not an int, the endpoints of a table keyed by a code and the
// 405 of a table that only reads, RequireOwner's 403 and 404 and its log
// line, the order of guard and decode, the key Guarded hands a write of a
// handler's own, the envelope checks of BatchRows, the 400, 413 and 415
// of ReadFile and the 500 of a file it cannot read whole, and the version
// SendFile sends once a file was replaced, its 304 and its 404. Each
// source file's tests sit in the test file named for it, over the fixture
// base_test.go declares.
package rest
