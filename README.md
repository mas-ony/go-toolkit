# go-toolkit

Shared Go packages for the HTTP services in this stack: typed
configuration, a SQL layer that speaks both MySQL and SQL Server, the
repository and service bases built on it, spreadsheet reading and
import, upload handling, the request and response shapes and the error
handling every service uses, an HTTP client, logging, and email,
Telegram and WhatsApp notifications.

Everything here, `examples/` aside, is a library. Nothing starts a server
or reads a config file by itself, and the only process-wide state is the
handful of startup settings listed under [Conventions](#conventions).

```
go get github.com/mas-ony/go-toolkit
```

## Requirements

- Go 1.27.5 or newer.
- MySQL / MariaDB, or SQL Server / Azure SQL, for `database` and `crud`.
- No cgo. The SQLite store behind `whatsapp` is pure Go, built from
  Wasm, so there is no gcc at build time.

## Packages

| Package      | What it does                                       |
| ------------ | -------------------------------------------------- |
| `config`     | Typed `config.yaml` sections, validated at start   |
| `crud`       | Repository and service bases over `database`       |
| `database`   | sqlx setup, MySQL/T-SQL grammar, clause builders   |
| `datetime`   | Time type that parses many formats, JSON and SQL   |
| `digest`     | Answers and checks HTTP Digest logins (RFC 7616)   |
| `document`   | One-pass index of a document directory             |
| `email`      | Sends mail with attachments through an SMTP relay  |
| `fileutil`   | Upload paths, safe names, type allowlist, writes   |
| `httpclient` | JSON client with retries and typed errors          |
| `importer`   | Drives a spreadsheet import, a file or an upload   |
| `logger`     | zerolog configured per environment                 |
| `notify`     | Runs a best-effort notification, sync or detached  |
| `ptr`        | Reads an optional value, nil as its zero value     |
| `request`    | Fiber route and query parameter helpers            |
| `response`   | The JSON envelope every handler returns            |
| `rest`       | Fiber handlers over a `crud.ServiceOf`, any key    |
| `server`     | Error and limit handlers, serving with a drain     |
| `telegram`   | Sends text or documents as a Telegram bot          |
| `whatsapp`   | Pairs a device and sends text or documents         |
| `xlsx`       | Reads a workbook against an expected layout        |

Each package is one directory, and each carries a `doc.go` holding the
contract and the reasoning behind it. This file is the map; `doc.go` is
the detail.

A rule more than one package applies is written once, under `internal/`,
so the packages that apply it cannot drift apart:

- `internal/upstream`: checking, trimming and quoting the address of a
  server the toolkit talks to, the hosts a credential may reach in clear
  text, the mark a masked credential leaves, the form an HTTP method is
  compared in, the statuses its answers succeed with and how much of one
  is kept, how a failed step of an exchange is reported, the range a
  port falls in, the words a key left unset and a section never built
  are refused in, and how a section left out is told from one filled in
  wrong.
- `internal/strlist`: comma-separated lists, the form a configured word
  is read in, and how a word is found in a list that keeps its own
  spellings, which `config` holds SameSite to and `email` picks an AUTH
  mechanism by.
- `internal/dbdriver`: the driver names and encrypt modes `config`
  validates and `database` connects with.
- `internal/basename`: the last element of a supplied name, cut at a
  slash or a backslash, which `fileutil` stores an upload under and
  `email` and `telegram` send a file under, and the path elements that
  name no file, which those three fold onto a fallback name and `xlsx`
  refuses as a link target.
- `internal/bytesize`: how a limit counted in bytes is named in a
  message, which `fileutil` names its upload cap and the cap on a name's
  length by and `xlsx` its unzip cap.
- `internal/logfield`: the key a handler's lines carry its name under,
  and the keys a log line about a request carries its method and path
  under, which `rest` and `server` both log by, the keys a recovered
  panic is logged under, which `server` and `notify` share, the key a
  line about a table's rows carries their entity under, which `crud` and
  `notify` share, and the keys a line about a delivered notification
  carries its recipient, its file and its message id under, which
  `email`, `telegram` and `whatsapp` share.

A service cannot import any of them; they are how the packages above
agree with each other.

Test helpers follow the same rule: one that a single suite needs stays
in that package's `_test.go` files, and one that two or more need lives
under `internal/testutil`, so the copies cannot differ. `testutil` itself
needs only the standard library; beneath it, `sqltest` fakes a
`database/sql` driver, `dbtest` runs a suite against each real server
whose DSN is set, `xlsxtest` builds workbooks with excelize, and
`fibertest` sends an app a request in process or serves it on a
loopback port. They are split by what they link, so a test binary
carries only what its helpers need.

## Config

`config` turns a `*viper.Viper` into typed sections, and builds that
Viper too, through `NewViper`, so the environment overrides below are
wired the same way in every service. Reading the file stays in the
application — where configuration lives is a deployment decision — so a
service can load from wherever it likes and still get the same validated
structs.

Sections, and the key prefix each is nested behind:

| Section      | Prefix                  | Covers                            |
| ------------ | ----------------------- | --------------------------------- |
| App          | `app`                   | Name, env, host, port, time zone  |
| Database     | `database`              | Driver, host, credentials, pool   |
| Notification | `notification`          | Channels in use                   |
| WhatsApp     | `notification.whatsapp` | Sync or async sending             |
| Email        | `notification.email`    | SMTP relay, TLS, sender, async    |
| Telegram     | `notification.telegram` | Token, API URL, timeout, async    |
| Fiber        | `fiber`                 | Server and router settings        |
| Auth         | `fiber.auth`            | Session, JWT, or none             |
| JWT          | `fiber.jwt`             | Secret and expiry                 |
| Client       | `fiber.client`          | Base URL, token or login, retries |
| HCaptcha     | `fiber.hcaptcha`        | Secret key, site verify URL       |
| Limiter      | `fiber.limiter`         | Rate limit max, window, strategy  |
| Listen       | `fiber.listen`          | TLS, prefork, shutdown timeout    |
| Otel         | `fiber.otel`            | Trust in a caller's trace         |
| Recover      | `fiber.recover`         | Stack traces on panic             |
| RequestID    | `fiber.requestid`       | Correlation header                |
| Session      | `fiber.session`         | Cookie flags and timeouts         |
| Zerolog      | `fiber.zerolog`         | Access log fields and levels      |

Every section implements `SectionConfig` — `Validate() error` and
`String() string` — so one list drives both the startup check and the
startup log line.

Seven of the Fiber sections — Fiber, Limiter, Listen, Recover, RequestID,
Session and Zerolog — embed the framework's or the middleware's own config
type, so each drops straight into the call that takes it:
`fiber.New(*cfg.Fiber.Config)`, `limiter.New(*cfg.Limiter.Config)`. Auth,
JWT, Client, HCaptcha and Otel are plain structs. The service hands Otel's
one setting to the tracing middleware itself, as below, so a service that
does not trace does not build OpenTelemetry in.

Two carry a method for a value only the application holds — build the
access logger from `cfg.Zerolog.WithLogger(log)` and the recover
middleware from `cfg.Recover.WithStackTraceHandler(h)`, with `h` from
[`server`](#server). Skipping either is not an error: the middleware falls
back to its own stderr writer, and the service logs in two formats.
Fiber's `ErrorHandler`, which `server` supplies too, is assigned on the
copy the application passes; without it an error answers in plain text.
Listen's `GracefulContext` is `server.Serve`'s to set: a service that calls
`app.Listen` itself has to, or `fiber.listen.shutdown_timeout` is read by
nothing.

Four of them configure the middleware every request passes through —
Zerolog, RequestID, Recover and Limiter — and assume one order, outermost
first. Each section's documentation says which guarantee its position
carries: every request logged, a panic's stack trace carrying the request
id, a panic in the limiter recovered. A service that traces mounts Otel in
front of them all: it answers a chain's error itself and returns nil, as
Zerolog does, so it sits outside Zerolog for the access log to keep its
error field. Otel only records once the service has set up a tracer
provider; where spans go is code, not configuration. HCaptcha goes on the
routes it guards instead, through `server.HCaptcha`.

```go
field := cfg.Zerolog.RequestIDField()

app.Use(fiberotel.New(fiberotel.WithPublicEndpointFn(
    func(fiber.Ctx) bool { return cfg.Otel.PublicEndpoint })))
app.Use(fiberzerolog.New(cfg.Zerolog.WithLogger(log)))
app.Use(requestid.New(*cfg.RequestID.Config))
app.Use(fiberrecover.New(cfg.Recover.WithStackTraceHandler(
    server.StackTraceHandler(log, field))))
app.Use(limiter.New(*cfg.Limiter.Config))
app.Use(server.Deadline(30 * time.Second))

app.Post("/register", server.HCaptcha(cfg.HCaptcha), register)
```

### Environment spelling

A key's environment name is the key uppercased with dots replaced by
underscores: `fiber.limiter.max` is `FIBER_LIMITER_MAX`, and the variable
overrides the file. `NewViper` wires that — the key replacer and
`AutomaticEnv` — and is the reason the package builds the instance: one
made with `viper.New()` ignores every variable, with no error to say so.
`EnvName` returns a key's variable, for code that has to name one. The
constructor functions in this package are the authoritative list of
which keys exist at all.

### Only what a deployment supplies

`SuppliedSections` reports which sections some source actually supplied a
key for, reading both the process environment and every key registered on
the Viper — the file's, and any set or defaulted in code. Swapping an
unsupplied section for `AbsentSection` spares it validation and keeps its
zero values out of the startup log, where `Timeout=0s` reads as a
setting somebody chose rather than as no setting at all. Swap only a
section the service can run without: one it needs stays in the list as
itself and is validated, so a deployment that leaves out a key it
requires is refused, with the key named, rather than started on a zero
value.

The environment half matches variable names by prefix, so a
`DATABASE_URL` exported for another tool marks `database` as supplied.
The section then fails validation naming the keys it wants, which is loud
rather than silent.

```go
v := config.NewViper()
v.SetConfigFile("config.yaml")
err := v.ReadInConfig()
if err != nil && !errors.Is(err, fs.ErrNotExist) {
    log.Fatal().Err(err).Msg("reading config.yaml")
}

sections := []config.Section{
    {Name: "app", Prefix: "app",
        Value: config.NewAppConfig(v)},
    {Name: "database", Prefix: "database",
        Value: config.NewDatabaseConfig(v)},
    {Name: "limiter", Prefix: "fiber.limiter",
        Value: config.NewLimiterConfig(v)},
    {Name: "email", Prefix: "notification.email",
        Value: config.NewEmailConfig(v)},
}

// The sections this service runs without. Any other is validated even
// when nothing supplied it, so its missing keys are named at startup.
optional := map[string]bool{"database": true, "email": true}

supplied := config.SuppliedSections(v, sections)
for i, s := range sections {
    if optional[s.Name] && !supplied.Configured(s.Name) {
        sections[i].Value = config.AbsentSection{}
    }
}

// Validate everything before failing, so one restart lists every problem.
var errs []error
for _, s := range sections {
    if err := s.Value.Validate(); err != nil {
        errs = append(errs, err)
    }
}
if err := errors.Join(errs...); err != nil {
    log.Fatal().Err(err).Msg("invalid configuration")
}
for _, s := range sections {
    log.Info().Str("section", s.Name).
        Str("config", s.Value.String()).Send()
}
```

A missing `config.yaml` is tolerated, so a deployment can run from the
environment alone; one that will not parse is not.

A list value may be written as a YAML sequence or as a comma-separated
string, and both parse the same way. That is not cosmetic: Viper splits a
bare environment string on whitespace, so `FIBER_REQUEST_METHODS=GET,POST`
would otherwise leave the router one method nobody sends, and the first
`GET` route registered would panic at startup.

### Example

[`examples/service`](examples/service) is a complete setup to copy into a
service:

- `config.yaml` sets every key the sections read, leaves the credentials
  to the environment, and comments every value that is not obvious.
- `internal/config/doc.go` says when each section is validated, and what
  the caller does before and after `New`.
- `internal/config/config.go` builds every section, validates the ones
  the deployment uses, and adds the checks that need two sections at
  once.
- `internal/config/config_test.go` pins each of those checks.

It is built and tested with the rest of the module, so a change that
breaks it fails `go test ./...` instead of leaving a stale example behind.

### Notification channels

`notification.channels` chooses the channels in use — `whatsapp`,
`email`, `telegram`, any of them together, or none — and each channel is
configured by the section named after it. Each carries its own `async`,
because a WhatsApp document upload and an SMTP conversation are different
waits, and a deployment may want one in the background and another waited
for.

```go
notif := config.NewNotificationConfig(v)

var mailer *email.Service // nil: every send returns ErrNotConfigured
if notif.Enabled(config.ChannelEmail) {
    mailer, err = email.New(config.NewEmailConfig(v), log)
    if err != nil {
        return err // chosen, so a missing section is fatal too
    }
}

var bot *telegram.Service // nil: every send returns ErrNotConfigured
if notif.Enabled(config.ChannelTelegram) {
    bot, err = telegram.New(config.NewTelegramConfig(v), log)
    if err != nil {
        return err // chosen, so a missing section is fatal too
    }
}

var wa *whatsapp.Service // nil: every send returns ErrNotConfigured
if notif.Enabled(config.ChannelWhatsApp) {
    wa, err = whatsapp.New(log)
    if err != nil {
        return err // ErrNotPaired if the QR window closed
    }
}
```

Leaving a channel out of the list switches it off and keeps its section.
A nil `*Service` of any of the three answers every send with
`ErrNotConfigured`, so no call site needs a guard.

`notify.Run` sends under a channel's `async`: on the request's goroutine
or a detached one, on a context that keeps the request's values but not
its cancellation, under a deadline of its own, with a panic in the send
logged rather than fatal.

```go
notify.Run(ctx, log, "surat_masuk", cfg.WhatsApp.Async, time.Minute,
    func(ctx context.Context) {
        if err := wa.SendText(ctx, phone, msg); err != nil {
            log.Error().Err(err).Msg("whatsapp notification failed")
        }
    })
```

## Database

`database` opens the connection, picks the SQL grammar, qualifies table
names, and assembles the clauses a list endpoint needs. It uses
`jmoiron/sqlx`; everything it returns is a plain `*sqlx.DB` or `*sqlx.Tx`,
so a repository is free to ignore the rest of the package.

Both drivers are linked in regardless of which one the config selects:
`microsoft/go-mssqldb` for `sqlserver` and `mssql`, `go-sql-driver/mysql`
for `mysql`. The DSN never leaves the package — a driver that quotes the
connection string in a parse error would route the password to the log
aggregator, so open errors are replaced with `ErrMalformedDSN`.

```go
loc, err := time.LoadLocation(cfg.App.Location)
if err != nil {
    return err
}
time.Local = loc

db, err := database.New(cfg.Database, cfg.App)
if err != nil {
    return err
}

d, err := database.ParseDialect(cfg.Database.Driver)
if err != nil {
    return err
}
database.SetDialect(d)
database.Configure(cfg.Database.Namespace())
```

`New` takes the app section as well: `app.name` labels the session on
SQL Server, and `app.location` becomes the driver's time zone —
`timezone=` on SQL Server, `Loc` on MySQL. Set `time.Local` to the same
zone first, as above, because `datetime` resolves input without an offset
there, and two zones that disagree shift every timestamp by the
difference. `NewContext` is `New` with a context that can end the
startup ping early.

`Ping` asks the server again later, for a readiness check. It ends with
its context even when SQL Server accepts the connection and then stays
silent, where `db.PingContext` waits for as long as the server does. It
sets no deadline of its own, so give the context one:

```go
app.Get("/readyz", healthcheck.New(healthcheck.Config{
    Probe: func(c fiber.Ctx) bool {
        ctx, cancel := context.WithTimeout(c.Context(), 3*time.Second)
        defer cancel()
        return database.Ping(ctx, db) == nil
    },
}))
```

`SetDialect` and `Configure` are process-wide and belong at startup,
before the first repository is constructed. Until `SetDialect` runs,
every helper that needs the grammar panics rather than guess an engine.
`Configure` writes a plain variable, so calling it while requests are in
flight is a data race; `SetDialect` is atomic, but a query built while it
changes can still mix both grammars.

### Two engines, one query

Every helper that depends on the grammar has a package-level form that
reads the selected one and a method form on `Dialect` that takes it as a
receiver. The package-level form suits a service that talks to one
engine; the method form is what lets a migration or a sync job spell SQL
for both in one process, and what lets a test cover both grammars without
touching global state.

|                   | MySQL                 | SQL Server                   |
| ----------------- | --------------------- | ---------------------------- |
| row cap           | `LIMIT n`             | `TOP (n)`                    |
| page              | `LIMIT … OFFSET …`    | `OFFSET … FETCH NEXT …`      |
| server clock      | `NOW()`               | `SYSDATETIME()`              |
| recursive CTE     | `WITH RECURSIVE x AS` | `WITH x AS`                  |
| quoted identifier | `` `name` ``          | `[name]`                     |
| generated key     | `LastInsertId()`      | `OUTPUT INSERTED.pk INTO @t` |
| LIKE escape       | `ESCAPE '!'`          | `ESCAPE '!'`                 |

`ApplyLimit`, `PageClause`, `NowExpr`, `RecursiveCTE`, `QuoteIdent`,
`InsertReturningID` and `Qualify` cover the rows that differ. The last
row agrees only because the escape is `!`: a backslash cannot be written
the same way on both, so `LikeArg` escapes a search term and
`LikePredicate` declares the matching `ESCAPE`. Anything else a query
builder writes has to be spelled identically on both. `Insert` is one
such statement: the plain `INSERT` of a row whose key the caller
supplies, the one `InsertReturningID` sends on MySQL before it reads the
generated key back.

A few more helpers keep a query portable where the obvious spelling is
not. `AsText` casts a numeric column for a `LIKE` search, which SQL
Server would otherwise fail by converting the pattern to a number.
`ExistsFlag` renders a 1-or-0 column from `EXISTS`, since T-SQL has no
boolean select-list value. `NeedsJoin` says when the requested columns
let a builder leave a `JOIN` out.

### Table names

Table references are qualified rather than left bare, because a bare name
resolves against the connection's default database and is right only by
coincidence. A qualified name has three parts on SQL Server and two on
MySQL, so the prefix is rendered by whoever knows the driver, and
`Qualify` joins it to the table name, quoting that name only when it
would not parse bare on both engines (`user` is reserved in T-SQL, `rank`
in MySQL).

```go
database.Qualify("app2026.dbo", "invoice")     // app2026.dbo.invoice
database.Qualify("app2026", "invoice")         // app2026.invoice
database.NamespaceForYear("app2026.dbo", 2025) // app2025.dbo
```

`NamespaceForYear` rewrites the database segment for a deployment that
keeps one database per year, `app2025` beside `app2026`, so a request can
read the year it asks for. It needs the whole prefix configured: given the
schema alone it rewrites the schema, and given an empty prefix it has
nothing to rewrite, so a request for another year silently reads the
current one. Pass `Configure` what `DatabaseConfig.Namespace` builds, as
above.

### Clause builders and allowlists

Client input never reaches the query text directly. `SelectClause` and
`SortClause` each take an allowlist, and a column not in it is dropped
rather than rejected — an unknown sort column yields the fallback order,
not a 400.

```go
allowed := map[string]string{
    "id":   "t.id",
    "code": "t.code",
    "name": "t.name",
}

page, limit := request.Page(c)
args := map[string]any{}

q := "SELECT " + database.SelectClause(
    request.Cols(c), allowed, []string{"code"}, "id",
) + "\nFROM " + database.Qualify(ns, "invoice") + " t"

total, err := database.CountQuery(ctx, db, q, args)
if err != nil {
    return err
}

q += database.SortClause(
    request.Sort(c), []string{"t.code", "t.name"}, "t.id",
)
q += database.PageClause(args, page, limit)

var rows []Invoice
err = database.SelectList(ctx, db, q, args, &rows)
```

`SelectClause` prepends the key column when the request leaves it out,
which is why `id` sits in the allowlist. Count before sorting and paging:
`CountQuery` wraps the query as a derived table, which SQL Server will
not accept with an `ORDER BY` inside, and a count over one page counts
only that page. The tail fragments, `SortClause` and `PageClause`, each
carry their own leading newline and keyword, so they concatenate in order
without any spacing logic at the call site.
`GetOne` returns `(found bool, err error)` rather than making the caller
match on `sql.ErrNoRows`.

### Transactions

```go
err := database.WithTxContext(ctx, db, nil, func(tx *sqlx.Tx) error {
    if err := repoA.WithTx(tx).Delete(ctx, id); err != nil {
        return err
    }
    return repoB.WithTx(tx).Delete(ctx, id)
})
```

Pass the request's context; the options set the isolation level, nil
for the server's default. The context governs the whole transaction
lifetime, not just the `BEGIN` round trip, so a context that ends rolls
the transaction back and releases its row locks at once. Fiber's request
context never ends, a client that hangs up included, so give it a
deadline with [`server.Deadline`](#server).

Transactions do not nest. Calling `WithTxContext` inside `fn` checks out a
second connection, which then waits on the locks the first still holds
until the lock timeout. Pass the `*sqlx.Tx` down instead, as above.

### Refused rows

```go
_, err = tx.ExecContext(ctx, query, args...)
return database.Rejected(err)
```

`Rejected` wraps a statement's error in `ErrRejected` when the table
refused the row for its values — a NULL in a NOT NULL column, a value
too long, out of range or of the wrong type, or a duplicate key — on
either engine, told by the error's number. Every other error comes back
as it was, and nil stays nil. An import records an `ErrRejected` against
its row and goes on; any other error is the database's own, and the next
row would fail the same way.

```go
if _, err := repo.Create(ctx, card); database.Duplicate(err) {
    return nil, ErrCodeTaken
}
```

A duplicate key is wrapped in `ErrDuplicate`, which is `ErrRejected` as
well. `Duplicate` reads one from the driver's error however it was
wrapped, or after `Rejected`, so a create whose key the client chooses
reads the refusal of the insert it sent rather than asking first whether
the key is free, which would still lose to a concurrent insert.

### Repositories and services

`crud` is the layer a service would otherwise write again for every
table. A `TableSpec` describes the table, `BaseRepo` derives its
`INSERT`, `UPDATE`, `DELETE` and `SELECT` from that description, and
`BaseService` implements the `Service` contract over any repository
whose key the database generates. `BaseServiceOf` implements
`ServiceOf`, the same contract for a key of any type, such as a date or
a code the row carries. `BaseBatchService` implements `BatchService`,
which is `Service` with `CreateBatch`: it inserts many rows in one
transaction, all of them or none.

```go
var unitSpec = crud.TableSpec[Unit, int]{
    Name:        "m_unit",
    Alias:       "u",
    Key:         "id",
    Cols:        map[string]string{"id": "u.id", "nama": "u.nama"},
    DefaultCols: []string{"id", "nama"},
    Writable:    []string{"nama"},
    SearchCols:  []string{"u.nama"},
    SortCols:    []string{"u.nama"},
    DefaultSort: "u.id",
}

type unitRepository struct {
    crud.BaseRepo[Unit, int, UnitRepository]
}

func (r *unitRepository) Read(
    ctx context.Context, opt UnitReadOption,
) (crud.ReadResult[Unit], error) {
    q, filter := r.Begin(opt.ReadOption)
    if filter {
        crud.AndEq(q, "u.jenis_id", "jenis_id", opt.JenisID)
    }
    return r.Fetch(ctx, q, opt.ListOption)
}
```

The repository embeds `BaseRepo` by value and is handed `Create`,
`Update`, `Patch` and `Delete`, and the scoped copies `WithTx`,
`WithNamespace` and `WithYear`; what a `TableSpec` cannot describe it
writes itself, with the same builders. `Begin` turns the shared read
option into a lookup by key or a search, and `Fetch` runs the statement
as a lookup, a page that is counted first, or a plain list. A `Read`
whose filters are built in a method of their own, apart from `Fetch`,
is tested with no driver: `Query.SQL` and `Query.Args` return the text
and the values its filters built, and a repository over a nil
`*sqlx.DB` builds them as any other does.

`NewBaseRepo` panics on a `TableSpec` that contradicts itself or names a
column the model has no field for, so a misspelled column stops the
program at startup instead of failing the first request that reads or
writes it. A test finds one without a database, by calling the
constructor with a nil `*sqlx.DB`.

`BeginJoined` adds joins and extra SELECT expressions written in code,
such as a flag `database.ExistsFlag` renders, and `AndIn` binds a list
through `database.InList`. A column the client may leave for the server
to fill, such as the date of a row, goes in `Stamps`: `Create` and
`Update` write it as the bound value or, when that is NULL, the
server's clock. `PatchStamps` names the stamps `Patch` writes as well,
always from the clock, for the column a row keeps the time of its last
change in; `Patch` refuses a column `Patchable` leaves out, and a stamp
is never `Patchable`.

Nothing in `crud` logs a failure of its own accord. Every error a
repository returns names its table and method, as
`m_unit.Update: <cause>`, except the `sql.ErrNoRows` of a write that
matched no row, which comes back as is. A service that wants every
database failure logged where it happened as well hands `NewBaseRepo`
`crud.LogErrors(log)`, or `crud.OnError` for a hook of its own; the hook
sits in `Wrap`, so a hand-written method is covered too.
On MySQL that count is the rows matched only under `ClientFoundRows`,
which `database.New` sets; a pool opened any other way must set it too.
Column names a statement writes are quoted when they are reserved on
either engine, as table names are.

## HTTP

### request

Parameter helpers for Fiber v3 handlers.

```go
id, err := request.ID(c, "id")          // /items/:id, positive int
unit, err := request.QueryID(c, "unit") // ?unit=3, same rule as ID
code, err := request.Key(c, "code")     // /cards/:code, trimmed text
day, err := request.Date(c, "day")      // /days/:day, 2026-01-02
ids := request.IDs(c, "ids")            // ?ids=1,2,3, junk skipped
page, limit := request.Page(c)          // ?page=2&limit=50
cols := request.Cols(c)                 // ?cols=code,name
sort := request.Sort(c)                 // ?sort=t.code:desc,t.id
name := request.StringPtr(c, "name")    // nil when absent or empty
year := request.IntPtr(c, "year")       // nil unless a positive int
to, err := request.DateBound(c, "to")   // ?to=2026-01-02, nil when absent
paid := request.BoolPtr(c, "paid")      // nil unless true/false/yes/no/1/0
```

`ID`, `QueryID`, `Key`, `Date` and `DateBound` are the five that can
fail, each with a `*fiber.Error` carrying 400 that the caller returns
unchanged; `Bounds` reads several `DateBound`s and keeps the first
failure, for a filter that checks once. The rest
correct bad input rather than reject it: a junk id is skipped, an
unknown column is dropped by the repository's allowlist, and a `limit`
outside `1..MaxLimit` becomes `DefaultLimit` — not the ceiling, so a client
that asked for too much notices.

`Date` and `DateBound` return the date as text in `time.DateOnly`'s layout,
because that text is what a repository binds and the engine compares; a
looser spelling would reach SQL Server as a conversion error and come
back as a 500.

`DefaultPage`, `DefaultLimit` and `MaxLimit` are package variables. A
service that serves wider pages assigns them at startup, before the first
request. Strings the helpers return are cloned: without
`fiber.immutable` they would point into a request buffer the framework
reuses once the handler returns.

### response

One envelope for every response, success or failure.

```go
return c.Status(201).JSON(response.OK("created", item))
return c.Status(404).JSON(response.Fail("invoice not found"))
return c.JSON(response.OKList("ok", items))
return c.JSON(response.OK("ok",
    response.NewPaginated(items, total, page, limit)))
```

A 2xx status always carries `success: true` and a non-2xx always carries
`success: false` — never HTTP 200 with a failure body, since clients
branch on the status and parsing the body is optional. `Message` must be
safe to show a user; internal error text is logged, not returned.

`OKList` and `NewPaginated` exist to dodge the typed-nil trap: a nil
slice assigned to `Data any` is a non-nil interface, so it would render
as `null` instead of `[]`.

`Response` is defined from `Envelope[any]`, the generic envelope declared
once for both directions: a handler encodes a `Response`, and a client
decodes into `Envelope[T]` for the type it expects, which is what
`httpclient.Envelope` names.

### server

The handlers that close over the application's logger, which is why
`config` builds every `fiber.*` section and leaves these out, and the call
that serves the application.

```go
field := cfg.Zerolog.RequestIDField()

fiberCfg := *cfg.Fiber.Config
fiberCfg.ErrorHandler = server.ErrorHandler(log, field)
app := fiber.New(fiberCfg)
// the middleware and the routes

ctx, stop := signal.NotifyContext(context.Background(),
    syscall.SIGINT, syscall.SIGTERM)
defer stop()
err := server.Serve(ctx, log, app, cfg.Addr(), cfg.Listen)
```

`Serve` returns once `ctx` has ended and the requests in flight are
answered, so the caller can close the database next;
`fiber.listen.shutdown_timeout` bounds that wait. It logs each step and
returns nil after a shutdown, one whose wait ran out included. An error
means the server stopped by itself, for a port already taken for instance.

`ErrorHandler` renders every error a route returns in `response`'s
envelope. A `*fiber.Error` keeps its status and its message, which has to
be safe to show; anything else is logged in full and answered 500 with
`internal server error`, so a driver's text never reaches a client. A
body over `fiber.body_limit` is logged as well: fasthttp refuses it
before routing, so the access log gives the 413 without an error, or
reads 401 when a login check refuses the caller first, and this line is
the only one with the reason.

`StackTraceHandler` logs a recovered panic with its stack; the recover
middleware calls it only under `fiber.recover.enable_stack_trace`.
`Deadline` gives every request a context that ends after the time it is
given, and when the handler returns. Fiber's own request context never
ends, even when the client hangs up, so without it a query, a wait for a
free connection or an `httpclient` call runs as long as the other side
takes. Mount it before the routes; an async `notify.Run` drops the
deadline, as it drops the request's cancellation.
`LimitReached` goes on the copy of the limiter's config and answers a
client over its quota with a 429 in the same envelope, where the
limiter's own default is plain text; the `Retry-After` header is kept.
`HCaptcha` goes on the routes a bot should not reach and lets a request
through only when hCaptcha says a person solved the token in the
`hcaptcha_token` field of its JSON body. A request without a token is
answered 400 and a token hCaptcha turns down 403. The check ends after ten
seconds, or with the request's deadline if that is sooner; one that gets no
answer, or is refused for a wrong secret, lets nobody through and is a logged
500. A self-hosted [Cap](https://trycap.dev) server takes hCaptcha's place when
`fiber.hcaptcha.site_verify_url` is `https://<host>/<site key>/siteverify`;
the page then sends the Cap widget's token in the same field. Plain `http`
is accepted only on loopback and for a host name without a dot, such as that
of a container in the same Docker network.
`DigestAuth` goes on the routes it guards and lets a request through only
with a digest login its `digest.Verifier` accepts, answering any other
with a 401, in the envelope, carrying a fresh challenge. The request that
opens an exchange, with no `Authorization` at all, is not logged; a wrong
login is, at warn, without the header's value, since a client with a
wrong password keeps resending and the log is how anyone finds out.

Every line either handler logs carries the request id under `field`, the
key the access log uses, with the method and the path, so it can be
joined to the request's access log line. That needs `requestid` outside
every route, in the order shown under [Config](#config).

### rest

The HTTP side of `crud`. `Table` serves GET on the collection and
DELETE `/:id`; `CRUD` adds POST, GET `/:id` and PUT `/:id` over a
`crud.Service`. A handler embeds one and keeps only its own body, filter
and access rule.

```go
type UnitHandler struct {
    *rest.CRUD[Unit, *Unit, UnitReadOption]
}

func NewUnitHandler(log zerolog.Logger, svc UnitService) *UnitHandler {
    h := &UnitHandler{}
    h.CRUD = rest.NewCRUD(rest.NewBase(log, "unit", "unit"),
        svc, h.filter, h.decode)
    return h
}
```

`TableOf` and `CRUDOf` are the same two for a key of any type, `CRUDOf`
over a `crud.ServiceOf`; `Table` and `CRUD` are the ones keyed by an id.
A table keyed by a code names the route parameter and how to read it,
and how a row takes the key of PUT's route, which wins over any key the
body carries:

```go
h.CRUDOf = rest.NewCRUDOf(rest.NewBase(log, "card", "card"),
    rest.Param("kode", request.Key), svc, h.filter, h.decode,
    func(c *Card, kode string) { c.Kode = &kode })
```

A table the API only reads is built with a nil `remove`, and its routes
mount GET alone; a DELETE mounted all the same answers 405. `Key` reads
the route's key for an endpoint of a handler's own as the promoted ones
read it.

Every failure is returned as a `*fiber.Error` for `server.ErrorHandler`
to render. A service's `sql.ErrNoRows` answers 404, a key the table
already holds 409 `<entity> already exists`, any other row the table
refuses (a value its column cannot hold, a foreign key or CHECK it
breaks, a delete of a row others still point at) 422 `<entity> was
rejected`, and any other error a 500
whose message names what failed while the cause is logged here, once.
`Fetch` reads one row for an endpoint of a handler's own, by an id or by
a key of any other type, and refuses a missing one as GET `/:id` does.
`Guard`, which `RequireOwner` builds for a key of any type, runs before
PUT and DELETE touch the row, and before PUT reads its body. A write of
a handler's own opens with `Guarded`, which returns the route's key once
the `Guard` has admitted the caller. `BatchRows` and `CreateBatch` serve
a `POST /batch` over a `crud.BatchService`, whose rows share one parent,
at most `MaxBatchItems` of them, 500 unless a service sets another.

`ReadFile` reads an uploaded file, and answers 400, 413 or 415 for one
that `fileutil`'s limits or its list of types keep out:

```go
part, err := c.FormFile("scan")
if err != nil {
    return rest.BadRequest("scan is required")
}
name, data, err := h.ReadFile(c, part)
if err != nil {
    return err
}
stored, err := fileutil.Write(uploadDir, id, name, data)
```

`SendFile` sends a stored file in the version that is on disk. With
`c.SendFile` alone, a file that was replaced or deleted can still go out
for some seconds, and a browser may show its own copy for days:

```go
return h.SendFile(c, fileutil.Path(uploadDir, id, name))
```

### httpclient

A JSON client bound to one upstream service, built on the Fiber client
and configured from the `fiber.client` section.

```go
c, err := httpclient.New(cfg.Client, httpclient.Options{
    TrimPathSuffix: "/api/v1",
    Headers:        map[string]string{"X-App": "example"},
    Log:            log,
})
if err != nil {
    return err
}

var out httpclient.Envelope[Invoice]
err = c.Do(ctx, fiber.MethodGet,
    c.URL("/invoices/42", nil), nil, "", &out)
```

A transport error or a 429, 500, 502, 503 or 504 is retried up to
`fiber.client.retries` more times, backing off from 500ms, doubling to a
ceiling of 8s, with no jitter. POST gets one attempt unless
`fiber.client.no_retry_methods` says otherwise, because a replayed create
whose first attempt landed writes a second row.

A non-2xx yields an `*httpclient.Error` carrying the status, the method,
the URL and the message the envelope held, or the body itself when it is
no envelope. Once the retries are spent it arrives wrapped, so reach it
with `errors.As`; `errors.Is` reaches `ErrNotFound`, `ErrConflict` and
`ErrUnprocessable`, the statuses worth branching on. A non-2xx body is
capped at 1 MiB as it is copied out of the transport, and the message
carried on the error is cut at 200 characters, with `...` marking the
cut.

A base URL carrying userinfo is refused, and no error repeats one,
including the fragment of a malformed URL that `url.Parse` would quote,
which for a password holding a `/` is the password up to that slash. The
exception is a password that begins with `/`, `?` or `#`, or with digits
and then one of them: `url.Parse` finds a host where userinfo was meant,
so the URL passes and every error naming it quotes it whole. A credential
belongs in `fiber.client.token`, in the digest login below, or in a header.

A server that answers 401 with a Digest challenge, as IP cameras and door
terminals do, is logged in to with `fiber.client.username` and
`fiber.client.password`: the request goes out again at once with the
answer, which spends no retry, POST included, since the server refused the
first before acting on it. A refused answer comes back as a 401 `*Error`
and is not retried, because a device that locks an account after a few
failures turns retries into an outage. A token and a digest login are
refused together.

`out` may be a `*[]byte`, which receives the body undecoded: a photo or a
file rather than JSON.

```go
var photo []byte
err = c.Do(ctx, fiber.MethodGet, c.URL("/LOCALS/pic/1.jpg", nil),
    nil, "", &photo)
```

### digest

HTTP Digest access authentication (RFC 7616) from both ends.
`ParseChallenge` reads a `WWW-Authenticate` header and `Answer` logs in to
it for one request, with MD5, SHA-256 or SHA-512-256, plain or `-sess`,
and qop `auth`; `httpclient` uses it for the login above. `Verifier` is
the server's half: it issues challenges for one account and checks the
answers, and `server.DigestAuth` mounts it on a route.

```go
v, err := digest.NewVerifier("events", user, password)
...
app.Post("/events", server.DigestAuth(log, field, v), receive)
```

A Verifier offers MD5, the one algorithm every client sends. Its nonces
carry their issue time and an HMAC under a key drawn at startup, so it
keeps no table: a nonce lives five minutes, a restart invalidates every
one, and an answer captured in that window can be replayed. Over TLS
nobody captures one; a route whose effect must not repeat needs a replay
check of its own. Each copy of a service draws its own key, so behind a
load balancer a client has to reach the same copy every time.

## Spreadsheets

### xlsx

Reads a workbook against a layout the caller declares.

```go
cols := []xlsx.Column{
    {Col: "B", Captions: []string{"Code", "Kode"}, Purpose: "code"},
    {Col: "F", Captions: []string{"Amount", "Nilai"}, Purpose: "amount"},
    {Col: "H", Captions: []string{"Date", "Tanggal"}, Purpose: "date"},
}

wb, err := xlsx.Open(path, xlsx.Layout{
    Sheet:     "Data",
    HeaderRow: 6, // GroupRow defaults to the row above
    FirstRow:  8,
})
if err != nil {
    return err
}
if err := wb.VerifyHeaders(cols); err != nil {
    return err // *xlsx.LayoutError, wrap it with your own advice
}

for _, row := range wb.DataRows(cols) {
    code := xlsx.Str(wb.Cell(row, "B"))
    amount, err := xlsx.Decimal(wb.Cell(row, "F"))
    date, err := xlsx.Date(wb.Cell(row, "H"), wb.Date1904())
}
```

A `Column` lists the caption spellings it accepts rather than one
canonical string, because variation in a hand-maintained header is real
and harmless — `(m2)` in one revision and `(m²)` in the next. Rejecting
those is how operators learn to bypass the check.

Coercion returns pointers. An empty cell is `nil`, which writes SQL NULL
rather than a zero that looks like data, and a cell that will not parse
is `nil` with an error quoting it as typed. `Link` resolves a cell's
hyperlink against the workbook's own directory, not the working
directory; `ResolveLink` does the same for a target and a directory the
caller supplies, and `ErrNotAFile` separates a link to a web page or
another cell from a broken one.

Three readings are rules rather than certainties, and each can be wrong
without an error: text dates are read day-first only, so `03/04/2005` is
3 April; a lone `.` or `,` in a number is a decimal point, so `1,234` is
1.234; and the 1904 epoch is taken from the workbook, where a wrong one
shifts every date by four years and a day. Read the package documentation
before importing a workbook from another locale. A column known to be
written as `1.234.567,89` is read without the guess by
`DecimalDotGrouped`, and a written date may name its month in English or
in Indonesian, between spaces or dashes and with or without a full
stop: `2 Januari 2026`, `02-Jan-2026` and `2 Jan. 2026` are one day.

An upload is opened where it is, in memory, and a program's export is
laid out from its captions:

```go
wb, err := xlsx.OpenBytes(data, xlsx.Layout{
    HeaderRow: 5, GroupRow: -1, FirstRow: 6,
})
if err != nil {
    return err // ErrNotWorkbook, say: each is safe to show the sender
}

cols := xlsx.ColumnsFromA("Kode SKPD", "Nama SKPD", "Nilai")
if err := wb.VerifyHeaders(cols); err != nil {
    return err
}
```

The workbook is checked before it is read: content that is no ZIP
archive or lists no sheet is refused, and so is one whose ZIP directory
alone says it would expand past `MaxUnzippedBytes`, a variable set to
1 GiB, or past `MaxUnzippedRatio` times its own size, 30, which keeps a
small upload from asking for minutes of work. So is one whose cells
together show more text than ten times what it expands to, since any number
of cells can share one long text. A sheet with a fault among
its rows is refused with how far it reads, where excelize would hand back
the rows above the fault as all there is. The sheet is kept as the text
of its filled cells, a repeated text once, so what it takes in memory
follows from the size of the file. No workbook is handed to excelize,
which a crafted file of a few kilobytes can keep busy for minutes, and
nothing stays open, so there is nothing to close. `HasMacros` reports a
VBA project for a caller with a policy on them, and `Unescape` decodes
the `_x000D_` escapes some writers leave in a cell.

### importer

The half of a spreadsheet import that is the same every time: open, check
the header, parse, hand each row to whatever writes it. What a row means
and where it goes is a `Dataset`, implemented once per workbook shape.

```go
ds, ok := importer.Lookup(*dataset)
if !ok {
    return fmt.Errorf("unknown dataset %q", *dataset)
}
run := &importer.Run{
    Log: log, Opt: opt, Count: &importer.Counters{},
}
if err := ds.Connect(ctx, transport, run); err != nil {
    return err
}
report, err := os.OpenFile(*reportPath,
    os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
if err != nil {
    return err
}
outcomes, err := importer.Execute(ctx, ds, path, run)
if err != nil {
    // No row was written, so the empty file can go.
    return errors.Join(err, report.Close(), os.Remove(*reportPath))
}
importer.PrintSummary(os.Stdout, path, ds, run, outcomes)
return errors.Join(importer.WriteReport(report, ds, outcomes),
    report.Close())
```

`Execute` opens, checks, parses and imports; the command drives the rest
of the `Dataset` itself, in the interface's order. `Flags` and `Validate`
run around flag parsing, `Layout` supplies the default for `opt.Layout`,
and `Connect` runs before the workbook is parsed, so a wrong URL or a
rejected token fails in a second rather than after the whole sheet.

The unit of failure is the **row**, not the run. A cell that will not
coerce leaves its field unset and the row continues, unless the field is
wrapped in `Must`; a row that cannot be parsed at all is recorded and the
run goes on. Three things stop a run: the workbook will not open, the
header check fails, or the dataset's `Prepare` gives up. A cancelled
context ends the row loop early and returns what was done.

The header check is the one gate, and it runs before any parsing, because
a moved column is confidently wrong rather than visibly broken — the new
occupant is usually the same type and a plausible length, so it imports
cleanly as a value that is simply wrong. `Opt.SkipHeader` imports anyway,
with a warning.

`Table[T]` keeps the column letter, the accepted captions and the
coercion in one entry, so a column moves in a single edit:

```go
var table = importer.Table[Row]{
    importer.Must(importer.Text("B", "code", 50,
        func(r *Row) **string { return &r.Code },
        "Code", "Kode")),
    importer.Decimal("F", "amount", func(r *Row) **decimal.Decimal {
        return &r.Amount
    }, "Amount", "Nilai"),
}
```

`Table.Validate` is worth calling once at startup: every problem it
reports is a typo in a table nobody reads end to end, and each fails in a
way that looks like a problem with the workbook rather than with the
code. A column letter is held to `xlsx.ColumnIndex`, the reading every
`xlsx` lookup gives one, so a letter it refuses is one that would read as
empty on every row.

`Register` is meant to be called from a dataset's own `init`, so adding
one is a new file and no edit to `main`. The registry is package state
with no lock, which is safe for that and nothing else, and a name
registered twice panics.

Keep the report `WriteReport` produces. For a dataset whose re-run
duplicates, its id column is the only record of what the run created.
That is why the file is opened before `Execute`, where a path that cannot
be written stops the run before it creates anything, and with `O_EXCL`,
so a second run does not replace the report of the first. An error from
`Execute` comes before the first row, so the file is still empty then and
is removed for the next try.

#### Uploads

A service that imports an uploaded export rather than a file holds an
`UploadDataset` per kind of export: its `Name`, the `UploadLayout` of
its sheet, and `Import`, which stores one record. `OpenUpload` reads the
upload's bytes against the layout and hands back its rows, each read by
the caption of its column.

```go
sheet, err := importer.OpenUpload(data, ds.Layout())
if err != nil {
    // ErrMacros, xlsx's own refusals, or an *xlsx.LayoutError for a
    // header row that is not the layout's.
    return err
}
for _, row := range sheet.Rows() {
    err := ds.Import(ctx, []*importer.Row{row})
    if errors.Is(err, database.ErrRejected) {
        row.Fail(err.Error())
    } else if err != nil {
        return err
    }
}
```

An `UploadLayout` is for a sheet a program exports: the `xlsx.Layout` of
its header and data, the captions of its header row from column A, the
ones a row cannot be stored without, and the closing row that is not
data. A dataset reads a cell with `Text`, `Int`, `Code`, `Decimal`,
`DecimalDotGrouped` or `Date`, which note what will not read by the rule
`Table.Apply` follows: a required cell fails the row, and any other is
left nil with a warning. `Fail`, `FailCell` and `FailEmpty` fail a row
for what the readers cannot see, and `Peek`, `PeekAbove` and `Probe` look
at a row without noting anything on it. Reading a caption the layout does
not list panics, and `UploadLayout.Check` belongs at startup.

## Files

### fileutil

Upload storage laid out per record, plus the checks that belong in front
of it.

```go
if fileutil.TooLarge(len(data)) {
    return fiber.NewError(413, "max "+fileutil.MaxFileLabel())
}
name := fileutil.SafeName(header.Filename)
if fileutil.NameTooLong(name) {
    return fiber.NewError(400, "name over "+fileutil.MaxNameLabel())
}
if !fileutil.HasAllowedExt(name) {
    return fiber.NewError(415, "unsupported file type")
}
stored, err := fileutil.Write(uploadDir, invoiceID, name, data)
```

`Write` enforces neither limit: the checks belong at the edge, where a
rejection can still be a 4xx rather than a half-finished upload. In a
Fiber handler, `ReadFile` of [`rest`](#rest) makes all of them. Writes
go through a temp file and a rename, so a concurrent reader sees the
complete old file or the complete new one and never a truncated prefix.

`Write` replaces a file of the same name, which is right for a record
that holds one file; `SendFile` of [`rest`](#rest) sends the new one
from then on. A record that holds many uses `WriteUnique`, which
never overwrites: it stores a second `scan.pdf` as `scan (2).pdf`, and
the name it returns is the one to save. `CopyUnique` copies a stored
file under a free name in the same way.

Extensions are allowlisted — PDF and the common image types by default;
`RegisterExts(OfficeExts)` adds the office formats and `RegisterExt` any
other — and `DetectContentType` will only report a type the allowlist
admits or the generic `application/octet-stream`, so a `.pdf` full of
text never comes back as `text/plain`. A text format such as CSV sniffs
as plain text, so registering `.csv` admits the name and the file is
recorded as `application/octet-stream`. `MaxFileBytes` (20 MiB) and
`MaxNameLen` (100 bytes) are variables; `MaxNameLen` mirrors a database
column width, so widen the column before raising it.

### document

A one-pass index of a directory of documents, keyed both by full filename
and by stem, for the case where a reference in a spreadsheet says `1` and
the file on disk is `1.PDF`.

```go
idx, err := document.NewIndex(dir, true)
if err != nil {
    return err
}
log.Info().Int("files", idx.Count()).
    Int("skipped", idx.Skipped()).Send()

name, data, err := idx.Load("1")
switch {
case errors.Is(err, document.ErrNotFound):
case errors.Is(err, document.ErrAmbiguous):
}
```

`ErrAmbiguous` is what happens when the same stem is stored as both a PDF
and a JPEG; the wrapped message names the candidates rather than picking
one. `Skipped` is worth logging: a directory of `.bak` files indexes as
empty, and saying so once beats every later reference reporting a miss.

The index accepts exactly the extensions `fileutil` does, so register any
extra types before building it. `ReadFile` reads an explicit path — a
resolved hyperlink, say — under the same extension gate and size cap,
with no index at all.

## Adapters

### logger

```go
log := logger.New(cfg.App.Env)
log = log.With().Str("service", "invoice").Logger()
```

Development gets a colourised console writer at debug level; staging and
production get JSON at info. Both write to **stdout**, because container
runtimes capture it by default and splitting the stream across two
descriptors makes access logs and application logs hard to correlate.
`logger.Level(env)` reports that threshold, for a check that has to agree
with it, such as the example service refusing a request-log level its
logger would drop.

### datetime

A `time.Time` that accepts what browsers and drivers actually send —
RFC 3339 with or without fractional seconds, `datetime-local` with and
without seconds, a bare date, and the space-separated SQL timestamp — and
always marshals back as RFC 3339.

```go
type Invoice struct {
    IssuedAt *datetime.Datetime `db:"issued_at" json:"issued_at"`
}
```

It implements `sql.Scanner` and `driver.Valuer`, so sqlx reads and writes
time columns without a conversion step. Models use pointers, which gives
two routes to a JSON null — a nil pointer and a zero value — that
serialise identically and both write SQL NULL.

Input without an offset — `datetime-local`, a bare date, the SQL
timestamp — resolves in `time.Local`, which is why the process zone has
to match the driver's; see [Database](#database).

`MonthName` gives the Indonesian name of a month, for writing a date out:
`"2 " + MonthName(t.Month()) + " 2026"` reads `2 Februari 2026`.

### whatsapp

A thin wrapper over `whatsmeow` with a pure-Go SQLite credential store.

```go
svc, err := whatsapp.New(log)
if err != nil {
    return err // ErrNotPaired if the QR window closed
}

err = svc.SendText(ctx, "628123456789", "Report is ready")
err = svc.SendDocument(ctx, "628123456789", pdf,
    "report.pdf", "application/pdf", "Monthly report")
```

First run prints a QR code to stdout and waits to be paired — for
minutes, with nothing bounding the wait. The device credentials land in
`whatsapp.db` in the working directory, readable by the service's own user
alone, and later runs reconnect silently. `NewContext` takes a context that
bounds the wait and a store path, so two services started from one directory
need not share a device. `ErrNotPaired` separates that first-run state from
a broken store or network, so a caller can carry on with notifications off.

A paired device whose network is down at startup is no error: it keeps
dialling in the background, so notifications start by themselves once the
line is there, and until then every send returns an error. A process about
to exit needs no `Disconnect`, which waits for a dial in progress.

While a code is on screen it is also logged at info level under `qr`, as
a fallback for a terminal that cannot draw it. That line is the whole
pairing credential, so pair where the log is not shared.

A number starts with its country code. `+`, spaces and hyphens are
stripped, and anything else left over is `ErrInvalidPhone`; a number that
is empty once stripped is a silent no-op, so an unfilled column needs no
guard. The context is the only bound on a send, and worth a deadline for a
document, whose upload is the slowest call here; a send that meets a dial in
progress waits for that first, up to 30 seconds on a dead line. Under
`notification.whatsapp.async` no request is left to end a send, so give it
a deadline of its own, derived from `c.Context()` before the goroutine
starts rather than from the `fiber.Ctx` the framework recycles:
`context.WithTimeout(context.WithoutCancel(c.Context()), time.Minute)`.

### email

Sends notification mail through an SMTP relay, one connection per
message, with the standard library's `net/smtp` underneath. Building the
service is shown under [Notification channels](#notification-channels).

```go
err = mailer.Send(ctx, email.Message{
    To:      []string{"Budi Santoso <budi@example.go.id>"},
    Cc:      []string{"arsip@example.go.id"},
    Subject: "Laporan realisasi Triwulan III",
    Text:    "Laporan terlampir.",
    Attachments: []email.Attachment{{
        Filename:    "realisasi.pdf",
        ContentType: "application/pdf",
        Data:        pdf,
    }},
})
err = mailer.SendText(ctx, "budi@example.go.id", "Subjek", "Isi")
```

Without any `notification.email.*` key, `New` returns `ErrNotConfigured`,
which is fatal where email is chosen. A nil `*Service` returns the same
error from every send rather than panic, so call sites need no guard.
`tls` is `starttls`, `implicit` or `none`, with no fallback: under
`starttls`, a relay that does not offer the upgrade fails the send.
Credentials go only over TLS or to a relay on loopback, with PLAIN, or
LOGIN where the relay offers LOGIN but not PLAIN.

Every send is bounded by `notification.email.timeout` and by the
context. Under `notification.email.async`, take
`context.WithoutCancel(c.Context())` and build the `Message` from copies
before the goroutine starts, since Fiber reuses request memory once the
handler returns. The detached context keeps only the values stored in
it, and the request id is among them only while
`fiber.pass_locals_to_context` is on.

A nil error means the relay accepted the message; a missing mailbox is a
bounce, later. A refused recipient fails the whole send before anything
is uploaded, and the error unwraps to `*textproto.Error`: 4xx is worth
retrying, 5xx is not. `ErrInvalidAddress` marks a stored address that
does not parse. Each entry holds one address, never a list.

### telegram

Sends notifications as a Telegram bot, over the Bot API with the standard
library's `net/http`. Building the service is shown under
[Notification channels](#notification-channels).

```go
err = bot.SendText(ctx, "123456789", "Laporan sudah siap")
err = bot.SendDocument(ctx, "-1001234567890", pdf,
    "realisasi.pdf", "Laporan realisasi Triwulan III")
```

A chat is a numeric id, negative for a group or channel, or `@username`
for a public channel. A person cannot be written to by username: the bot
reaches them only after they have started it, so store the id their first
message carries. An empty chat, blank text or an empty document is a
silent no-op, and a chat that is neither a number nor `@name` is
`ErrInvalidChatID`.

Text goes as plain text, so nothing needs escaping. The Bot API takes 4096
characters of text and 1024 of caption; more is `ErrTooLong`, returned
before any request. A blank document name is sent as `document`.

Without any `notification.telegram.*` key, `New` returns
`ErrNotConfigured`, which is fatal where telegram is chosen. A nil
`*Service` returns the same error from every send rather than panic, so
call sites need no guard.

The token is part of every request URL. Errors and logs from the package
never carry it, a redirect is never followed, and an `http://` API URL is
refused unless it is on loopback.

Every send is bounded by `notification.telegram.timeout` and by the
context. Under `notification.telegram.async`, send on
`context.WithoutCancel(ctx)` and pass copies of the arguments, since Fiber
reuses request memory once the handler returns.

A nil error means the API accepted the message, not that it was read. A
refusal is an `*APIError` with Telegram's own code and description: 403
when the person blocked the bot, 400 for a chat that does not exist, and
429 with `RetryAfter` when sending too fast. Nothing retries.

## Testing

```
go test ./...
```

Every package has a unit suite that needs no server and no configuration.
Integration suites sit behind a build tag and are skipped entirely
without it:

```
go test -tags integration -run Integration ./...
```

Several of them check that one value is safe to share between
goroutines, which only the race detector can hold them to:

```
go test -race -tags integration -run Integration ./...
```

`database`, `crud` and `datetime` share two DSN variables, and each
test runs once per engine whose DSN is set, skipping when neither is:

```
DB_TEST_MYSQL_DSN
    user:pass@tcp(host:3306)/scratch?parseTime=true&loc=Asia%2FJakarta
DB_TEST_SQLSERVER_DSN
    sqlserver://user:pass@host?database=scratch&timezone=Asia%2FJakarta
```

The zone parameters are for `datetime`, and they have to name the zone
the test process runs in (set `TZ` to be sure); a mismatch fails that
suite, since it is the misconfiguration the package exists to expose.
`database` and `crud` pass with or without them.

These tests create and drop their own tables. Point the DSNs at a scratch
database, never at one holding data.

`.github/workflows/test.yml` runs all of this, against both engines, on
every pull request and every push to `main`.

The suites for `fileutil.go`, unit and integration alike, carry a `unix`
build constraint, because the permission tests need `syscall.Umask`, so
they run only on Unix-like systems. A test that needs what the machine
cannot provide — a case-sensitive filesystem, an unprivileged user,
symlinks, a zone other than UTC, a DSN — skips rather than fails, so a
skip means the claim was not checked there.

An integration file here does not mean "the same tests, now with real
I/O". The unit suites already write real workbooks, serve real HTTP and
use `t.TempDir()`. It means the claims that cannot be made without a
certificate, a clock, a second engine, a real listener, or two goroutines
racing — the ones a unit test would have to assume rather than assert.

## Conventions

- **Allowlist anything that reaches SQL text.** Client input picks from a
  list written in code; it never supplies an identifier.
- **Sentinel errors over message matching.** Callers branch with
  `errors.Is`, so a message can be reworded without breaking anyone.
- **Pointers for optional values.** A `nil` is "absent"; a zero is a
  value somebody chose. Cell coercion and query parameters both rely on
  the distinction, and `ptr.Value` reads one back, nil as the zero
  value of its type.
- **Startup state is set once, at startup.** The SQL grammar and table
  prefix, the paging defaults, the upload limits and allowlist, the
  workbook size caps, and the import registry are process-wide. Most are
  plain variables read without synchronisation, so changing one while
  requests are in flight is a data race; `SetDialect` and the allowlist
  are synchronised, and changing them mid-flight is merely a bug.
- **The doc comment carries the reasoning.** What a function does is in
  the signature; why it does it that way, and what breaks if it changes,
  is in `doc.go` and above the declaration.