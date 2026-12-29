package crud

import (
	"context"

	"github.com/jmoiron/sqlx"
	"github.com/mas-ony/go-toolkit/database"
	"github.com/mas-ony/go-toolkit/internal/logfield"
	"github.com/rs/zerolog"
)

// Batch is the part of a repository CreateAll needs: Create, and WithTx
// to put Create on the transaction CreateAll opens. R is the repository's
// own interface, which WithTx returns. A repository built on a BaseRepo
// keyed by an int satisfies it with the promoted methods, as long as its
// interface embeds Scoped[R] and declares Create.
type Batch[T, R any] interface {
	// Create inserts e and returns the key the database generated.
	Create(ctx context.Context, e *T) (int, error)
	// WithTx returns the repository scoped to tx.
	WithTx(tx *sqlx.Tx) R
}

// BatchRepository is the part of a repository BaseBatchService needs: a
// Repository that is a Batch as well. R is the repository's own
// interface, which WithTx returns.
type BatchRepository[T, O, R any] interface {
	Repository[T, O]
	Batch[T, R]
}

// BatchService is the Service of a table whose rows can also be created
// together, such as the recipients of one letter. BaseBatchService
// implements it.
type BatchService[T, O any] interface {
	Service[T, O]

	// CreateBatch inserts items in one transaction and returns them with
	// their generated keys set. One failed insert rolls the whole batch
	// back; CreateEach says what that leaves on items.
	CreateBatch(ctx context.Context, items []T) ([]*T, error)
}

// BaseBatchService implements BatchService over a BatchRepository: it is
// BaseService with CreateBatch. A service with extra behaviour embeds
// *BaseBatchService as it would *BaseService. DB and Repo are there for
// its own methods too, such as a Delete that removes a row and its
// children in one transaction.
//
// T, PT and O are those of BaseService, and R is the repository's own
// interface.
type BaseBatchService[
	T any,
	PT Keyed[T],
	O any,
	R BatchRepository[T, O, R],
] struct {
	*BaseService[T, PT, O]

	// DB opens the transaction of CreateBatch.
	DB *sqlx.DB
	// Repo is the persistence layer for the table under its own
	// interface, whose WithTx puts the batch on that transaction. It
	// shadows BaseService's Repo, which holds the same repository.
	Repo R
}

// NewBaseBatchService returns a BaseBatchService over repo whose rows the
// log calls entity. db is the pool repo runs on, and byID builds the read
// option of a lookup by id, which ReadByID runs. Only T needs to be given
// explicitly; PT, O and R are inferred from it, from byID and from repo.
func NewBaseBatchService[
	T any,
	PT Keyed[T],
	O any,
	R BatchRepository[T, O, R],
](
	entity string,
	log zerolog.Logger,
	db *sqlx.DB,
	repo R,
	byID func(id int) O,
) *BaseBatchService[T, PT, O, R] {
	return &BaseBatchService[T, PT, O, R]{
		BaseService: NewBaseService[T, PT](entity, log, repo, byID),
		DB:          db,
		Repo:        repo,
	}
}

// CreateAll inserts items in one transaction on db, through repo scoped
// to it, writes each generated id back and returns pointers into items.
// One failed insert rolls the whole batch back, and the error it returns
// is that insert's; CreateEach says what a failure leaves on items.
//
// Only db and repo have to be given; T, PT and R are inferred from items
// and repo:
//
//	created, err := crud.CreateAll(ctx, s.db, s.repo, items)
//
// It logs nothing. BaseBatchService, which calls it, logs the batch once,
// with the count; a service that calls it by hand does the same, where it
// decides what the batch means.
func CreateAll[T any, PT Keyed[T], R Batch[T, R]](
	ctx context.Context,
	db *sqlx.DB,
	repo R,
	items []T,
) ([]*T, error) {
	var created []*T
	err := database.WithTxContext(ctx, db, nil, func(tx *sqlx.Tx) error {
		scoped := repo.WithTx(tx)
		var err error
		created, err = CreateEach[T, PT](items, func(e *T) (int, error) {
			return scoped.Create(ctx, e)
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// CreateBatch inserts items in one transaction and returns them with
// their generated keys set, rolling the whole batch back on any error.
func (s *BaseBatchService[T, PT, O, R]) CreateBatch(
	ctx context.Context,
	items []T,
) ([]*T, error) {
	created, err := CreateAll[T, PT](ctx, s.DB, s.Repo, items)
	if err != nil {
		return nil, err
	}
	logfield.Entity(s.Log.Info(), s.Entity).
		Int("count", len(created)).
		Msg("batch created")
	return created, nil
}
