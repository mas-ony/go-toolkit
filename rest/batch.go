package rest

import (
	"context"
	"strconv"

	"github.com/gofiber/fiber/v3"
)

// MaxBatchItems is the most items one POST /batch may carry, 500 unless
// a service assigns another at startup, as it would request.MaxLimit.
// Each item is one INSERT in one transaction, so an unbounded batch
// holds a connection and the table's locks for as long as the client
// makes it: a body limit wide enough for an upload fits a million small
// items.
var MaxBatchItems = 500

// BatchRows checks the envelope of a POST /batch and builds one row per
// item with row. items must not be empty or hold more than
// MaxBatchItems, and parent, the id every row goes under, sent once in
// the envelope as the parameter name, is required; each check answers
// 400 when it fails, in that order.
//
//	rows, err := rest.BatchRows(req.Items, req.MasukID, "masuk_id",
//		func(item dispRequest) Disp {
//			return Disp{MasukID: req.MasukID, KepadaID: item.KepadaID}
//		})
func BatchRows[I, T any](
	items []I,
	parent *int,
	name string,
	row func(item I) T,
) ([]T, error) {
	if len(items) == 0 {
		return nil, BadRequest("items must not be empty")
	}
	if len(items) > MaxBatchItems {
		return nil, BadRequest("items must not hold more than " +
			strconv.Itoa(MaxBatchItems))
	}
	if err := Required(parent, name); err != nil {
		return nil, err
	}
	rows := make([]T, 0, len(items))
	for _, item := range items {
		rows = append(rows, row(item))
	}
	return rows, nil
}

// CreateBatch creates rows through create, which inserts them in one
// transaction, as the CreateBatch of a crud.BatchService does, and
// answers 201 "created" with the rows created.
func CreateBatch[T any](
	c fiber.Ctx,
	b Base,
	create func(ctx context.Context, rows []T) ([]*T, error),
	rows []T,
) error {
	created, err := create(c.Context(), rows)
	return b.created(c, created, err)
}
