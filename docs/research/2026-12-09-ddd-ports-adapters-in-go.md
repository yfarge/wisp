# Domain-driven design with ports and adapters in Go, from real code

Date: 2026-12-09. Read six Go codebases at the commits linked below, three tools that check layer rules, and the Go team's own guidance on interfaces and packages. The goal is a layout for `wisp`: logical layers, domains with a hierarchy, an import graph with no cycles, an interface in front of every I/O component, and a clear interface to the TUI.

This is the companion to [How large Go CLIs are layered](2026-12-09-go-cli-layering.md), which covers dependency injection in gh, kubectl, docker, terraform, goreleaser and hugo. This note covers the domain and storage side.

## Question

How do real Go projects do layered domain-driven design with abstracted I/O ("ports and adapters", also called hexagonal or clean architecture)? How do they enforce the layer rules? Where does Go idiom push back? And which shape fits a small single-binary CLI with SQLite, tmux, git and a bubbletea TUI?

## Terms

Each term is defined once here and used with this meaning below.

- **Domain**: the types and rules that describe what the program does, with no I/O. In wisp that would be tasks, workspaces, agents and their states.
- **Port**: an interface that the core of the program declares, so it can talk to the outside without knowing what is there. "Get this workspace" or "start this tmux session" would be ports.
- **Adapter**: code that implements a port with a real technology (SQLite, tmux, git), or that turns outside input (an HTTP request, a key press) into a call on the core. The first kind is a *driven* adapter: the core calls it. The second is a *driving* adapter: it calls the core. A TUI is a driving adapter.
- **Repository**: a port for loading and saving domain objects. The caller sees domain types, never rows.
- **Application service**: one operation the program offers, such as "cancel a training" or "remove a workspace". It loads domain objects through repositories, asks them to apply rules, and saves the result. It holds no business rules itself and does no I/O of its own.
- **CQRS** (command query responsibility segregation): writes ("commands") and reads ("queries") go through different code. A command loads the full domain object and changes it. A query can skip the domain object and read a flat shape straight from storage.
- **Composition root**: the one function that builds the real adapters and hands them to everything else. Usually `main` or a function it calls.

## Method

Shallow clones, read as data and never built or run. Links are pinned to the commit read.

| Project | What it is | Commit |
|---|---|---|
| [ThreeDotsLabs/wild-workouts-go-ddd-example](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/tree/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791) | Teaching example for DDD, CQRS and clean architecture; three HTTP/gRPC services | `8ecfcdf` |
| [benbjohnson/wtf](https://github.com/benbjohnson/wtf/tree/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63) | Ben Johnson's reference app for his "Standard Package Layout"; SQLite behind service interfaces; a server and a CLI | `05bc90c` |
| [nao1215/sqly](https://github.com/nao1215/sqly/tree/0c9fd26da711ec77d1305b4506ced4cb65140684) | Interactive SQL shell over CSV/Excel files, backed by in-memory SQLite; layered, checked by go-arch-lint in CI | `0c9fd26` |
| [charmbracelet/crush](https://github.com/charmbracelet/crush/tree/d96b60b49f7c8371c6747e6826d3f9cb9cd41684) | Coding-agent TUI on bubbletea; SQLite through sqlc; the TUI talks to one interface | `d96b60b` |
| [charmbracelet/soft-serve](https://github.com/charmbracelet/soft-serve/tree/e87b6c01725c8f5fc3632dfc7e01c1d3f4573840) | Git server with an SSH TUI on bubbletea; SQLite or Postgres behind a store interface | `e87b6c0` |
| [mattermost/mattermost](https://github.com/mattermost/mattermost/tree/fbc2e25ab9f592a0ffebde24069277434168ac3a) (store only) | Chat server; one store interface, a SQL implementation, and generated wrapper layers | `fbc2e25` |

Also read: [go-cleanarch](https://github.com/roblaszczak/go-cleanarch/tree/03b96056c4c9ff2a739629f1e39f32715d3f9e65), [go-arch-lint](https://github.com/fe3dback/go-arch-lint/tree/6843109e80be0458ecf6de191cba9363040090a6), [archtest](https://github.com/matthewmcnew/archtest/tree/f1b53a45c22dc9c8b9cfc0ac08ecfec2a2fd67e4) and Fleet's fork of it, the [depguard README](https://github.com/OpenPeeDeeP/depguard/blob/32db8cfae7d1140ff435bb1eeece0b322a6f1104/README.md), [evrone/go-clean-template](https://github.com/evrone/go-clean-template/tree/6ec2e3ed3d22a209b88561a203dc8567c84b3962), the Go wiki's [CodeReviewComments](https://github.com/golang/wiki/blob/fbacc0d59e99695c246a9c49039093abecd2d591/CodeReviewComments.md), the `go` command's docs on `internal`, Ben Johnson's [Standard Package Layout](https://www.gobeyond.dev/standard-package-layout/) (2016) and Dave Cheney's [Practical Go](https://dave.cheney.net/practical-go/presentations/qcon-china.html).

## Answer

**The recurring shape.** Every codebase has the same four parts, under different names:

1. Domain types that import nothing else from the app.
2. Interfaces for storage and other I/O, written in terms of those domain types.
3. One package per technology that implements those interfaces (`sqlite/`, `adapters/`, `infrastructure/memory/`, `store/database/`).
4. One composition root that builds the real adapters and passes them in by hand. None of the six uses a DI framework. sqly used to use google/wire and [removed it](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/di/di.go#L1-L10).

The UI is always a driving adapter: it holds an interface (or a struct of interfaces) and calls methods on it. It never touches SQL.

**Where they disagree.**

- *How many layers.* wild-workouts has four (domain, app, adapters, ports) per service. wtf has two: domain types and interfaces at the root, and implementations in subpackages. Its SQLite package is also where the application logic lives. soft-serve and crush have no separate application layer at all.
- *Where interfaces live.* The Go wiki says the consumer defines them. wild-workouts does that for its read models and outside services, but puts repositories in the domain. wtf puts every service interface in the root package. crush defines `session.Service` next to its only implementation, which the wiki calls out by name as "DO NOT DO IT".
- *Whether every I/O gets an interface.* wild-workouts and wtf say yes. sqly went the other way: its arch-lint config has comments explaining which interfaces it deleted because "nothing ever substituted one". soft-serve calls `git.Init` and `os.Mkdir` directly from its backend.
- *Who owns the transaction.* wild-workouts hides it inside the repository behind an `updateFn` callback. wtf opens one transaction per service method inside the SQLite package. soft-serve passes a `db.Handler` into every store method, so the backend owns the transaction.
- *CQRS.* Only wild-workouts separates commands and queries in code. The others have one service per area with both reads and writes.

**Enforcement.** The compiler already rejects import cycles. Beyond that, three projects check layer direction in CI or tests: wild-workouts runs `go-cleanarch` in `task lint`, sqly runs `go-arch-lint check` in a GitHub workflow, and Fleet runs `archtest` assertions as ordinary Go tests. wtf, crush, soft-serve and mattermost rely on convention and `internal/`. Mattermost's depguard rules only ban `math/rand`, not layer crossings.

**Best fit for wisp: Ben Johnson's wtf layout, with three pieces taken from the others.** wtf is built around SQLite, has a CLI binary, and is the smallest layout that still puts an interface in front of every I/O component. Its rule "domain at the root, one subpackage per dependency, `main` wires it" gives an acyclic graph almost for free, because the root imports nothing. The three additions:

- from **crush**: give the TUI one narrow interface, do all its I/O inside `tea.Cmd`, and in tests fake that interface by embedding it in a struct and overriding only the methods the test needs;
- from **sqly**: a `.go-arch-lint.yml` that writes down which package may import which, checked in CI. It is a list of the allowed edges, which also documents the layers;
- from **wild-workouts**: domain types with private fields and methods that enforce their own rules (`Training.Cancel()`), so the SQLite adapter only maps and the rules are unit-tested without a database.

Leave out wild-workouts' generic command and query handlers with logging and metrics decorators, and mattermost's generated store layers. Both solve problems of large teams and network services that a single-user CLI doesn't have. See [What this means for wisp](#what-this-means-for-wisp).

## 1. wild-workouts (ThreeDotsLabs)

The most complete example of the classic layering. It's written by the authors of the book *Go with the Domain*, and the README links one blog post per refactoring step. Three services: `trainer`, `trainings` and `users`. Each is its own Go module with the same four layers.

```
internal/trainings/
  domain/training/    Training aggregate, rules, Repository interface
  app/
    app.go            Application{Commands, Queries}
    command/          one handler per write; interfaces for outside services
    query/            one handler per read; read-model interfaces
  adapters/           Firestore repository, gRPC clients for other services
  ports/              HTTP handlers (generated from OpenAPI) that call app
  service/            NewApplication: the composition root
  main.go             builds the app and starts the HTTP server
internal/common/decorator/  logging and metrics wrappers for every handler
```

**Domain.** `Training` has only private fields. The only way to change it is through methods that check the rules, such as [`Cancel`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/domain/training/cancel.go#L18-L25):

```go
func (t *Training) Cancel() error {
	if t.IsCanceled() {
		return ErrTrainingAlreadyCanceled
	}
	t.canceled = true
	return nil
}
```

Loading from storage goes through a separate constructor, `UnmarshalTrainingFromDatabase`, whose comment says it must not be used as a normal constructor because it can skip validation.

**Repository interface, in the domain package.** [`training.Repository`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/domain/training/repository.go#L16-L27):

```go
type Repository interface {
	AddTraining(ctx context.Context, tr *Training) error
	GetTraining(ctx context.Context, trainingUUID string, user User) (*Training, error)
	UpdateTraining(
		ctx context.Context,
		trainingUUID string,
		user User,
		updateFn func(ctx context.Context, tr *Training) (*Training, error),
	) error
}
```

`UpdateTraining` takes a callback. The repository opens a transaction, loads the object, calls `updateFn`, saves what it returns, and commits. If `updateFn` returns an error, it rolls back. So the transaction never shows up in the domain or application code.

**SQL implementation.** The trainer service has a MySQL adapter for its `hour.Repository`. [`updateHour`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainer/adapters/hour_mysql_repository.go#L99-L135) shows the pattern: `Beginx`, `SELECT ... FOR UPDATE`, map the row to a domain `Hour` through a factory, call `updateFn`, upsert, then commit or roll back in a deferred `finishTransaction`. Rows are scanned into a private `mysqlHour` struct and never leave the package. The public [`UpdateHour`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainer/adapters/hour_mysql_repository.go#L83-L97) retries on MySQL deadlocks.

One bug worth knowing about, since wisp would copy this pattern: on a failed commit, [line 175](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainer/adapters/hour_mysql_repository.go#L174-L176) returns `errors.Wrap(err, "failed to commit tx")`. There `err` is the nil error from the callback, not `commitErr`, and `pkg/errors.Wrap(nil, …)` returns nil. A failed commit is reported as success.

**Application service and CQRS.** Each write is a struct plus a handler. [`cancelTrainingHandler.Handle`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/app/command/cancel_training.go#L50-L78):

```go
func (h cancelTrainingHandler) Handle(ctx context.Context, cmd CancelTraining) (err error) {
	return h.repo.UpdateTraining(ctx, cmd.TrainingUUID, cmd.User,
		func(ctx context.Context, tr *training.Training) (*training.Training, error) {
			if err := tr.Cancel(); err != nil {
				return nil, err
			}
			if balanceDelta := training.CancelBalanceDelta(*tr, cmd.User.Type()); balanceDelta != 0 {
				err := h.userService.UpdateTrainingBalance(ctx, tr.UserUUID(), balanceDelta)
				// ...
			}
			if err := h.trainerService.CancelTraining(ctx, tr.Time()); err != nil {
				return nil, errors.Wrap(err, "unable to cancel training")
			}
			return tr, nil
		},
	)
}
```

The other services it calls are interfaces defined by the consumer, in [`command/services.go`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/app/command/services.go). Reads go through a different interface, also declared next to its consumer: [`TrainingsForUserReadModel`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/app/query/trainings_for_user.go#L37-L39) returns a flat `query.Training`, not the domain aggregate. The same Firestore struct implements both the repository and the read model ([`FindTrainingsForUser`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/adapters/trainings_firestore_repository.go#L182)). So the adapters package imports `app/query`. That is the "CQRS-lite" here: separate code paths and types for reads, one database.

Every handler constructor wraps itself in [`decorator.ApplyCommandDecorators`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/common/decorator/command.go#L11-L19), a generic logging and metrics wrapper. All handlers are grouped in [`app.Application`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/app/app.go): a struct with `Commands` and `Queries` fields.

**Composition root.** [`service.newApplication`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/service/service.go#L41-L66) builds the Firestore repository and passes it, with the outside services, into every handler constructor by hand. `NewApplication` passes real gRPC clients. [`NewComponentTestApplication`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/service/service.go#L37-L39) passes mocks for the other services and keeps the real database.

**UI side (port).** The HTTP handler only translates. [`CancelTraining`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/ports/http.go#L92-L107):

```go
err = h.app.Commands.CancelTraining.Handle(r.Context(), command.CancelTraining{
	TrainingUUID: trainingUUID.String(),
	User:         user,
})
```

**Tests, one kind per layer.**

- Domain: plain unit tests, no fakes, such as [`TestTraining_Cancel`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/domain/training/cancel_test.go#L11).
- Application: [`TestCancelTraining`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/app/command/cancel_training_test.go#L17) is table-driven, with hand-written `repositoryMock`, `trainerServiceMock` and `userServiceMock` in the test file.
- Adapters: [`TestRepository`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainer/adapters/hour_repository_test.go#L20-L74) runs the same test functions against Firestore, MySQL and an in-memory repository, in parallel. Each implementation must behave the same, including rollback on error.
- Component: [`service/component_test.go`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/service/component_test.go) starts the HTTP server built with `NewComponentTestApplication` and drives it with a generated client.

**Enforcement.** [`Taskfile.yml`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/Taskfile.yml#L74-L76) runs `go-cleanarch -interfaces ports -infrastructure adapters` as part of `task lint`, and [CI runs `task lint`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/.github/workflows/ci.yml#L32-L35).

## 2. wtf (Ben Johnson)

The reference app for "Standard Package Layout". The [README](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/README.md#L36-L41) states the three rules:

> 1. Application domain types go in the root—`User`, `UserService`, `Dial`, etc.
> 2. Implementations of the application domain go in subpackages—`sqlite`, `http`, etc.
> 3. Everything is tied together in the `cmd` subpackages—`cmd/wtf` & `cmd/wtfd`.

```
wtf/                  package wtf: Dial, User, DialService, UserService, errors, context helpers
  sqlite/             DB, Tx, DialService, UserService ... (implements wtf.*Service)
    migration/*.sql   embedded migrations
  http/               HTTP server (driving adapter) AND HTTP client (implements wtf.DialService)
  inmem/              in-memory EventService
  mock/               hand-written mocks of every wtf.*Service
  csv/                encoder
  cmd/wtfd/           server: sqlite + http server
  cmd/wtf/            CLI: http client only
```

The root package imports nothing else from the repo. Every subpackage imports the root. That is why the graph has no cycles: arrows only point inward. Johnson's post puts it as "The root package should not depend on any other package in your application!" and says subpackages "exist as an adapter between your domain and your implementation". Subpackages "communicate solely through our common domain language" and don't import each other.

**The "repository" here is called a service, and it is wider than a repository.** `wtf.DialService` is not a repository in the DDD sense. Its doc comments include authorization ("Only the dial owner can update a dial") and reports. [`dial.go`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/dial.go#L83-L123):

```go
type DialService interface {
	FindDialByID(ctx context.Context, id int) (*Dial, error)
	FindDials(ctx context.Context, filter DialFilter) ([]*Dial, int, error)
	CreateDial(ctx context.Context, dial *Dial) error
	UpdateDial(ctx context.Context, id int, upd DialUpdate) (*Dial, error)
	DeleteDial(ctx context.Context, id int) error
	SetDialMembershipValue(ctx context.Context, dialID, value int) error
	AverageDialValueReport(ctx context.Context, start, end time.Time, interval time.Duration) (*DialValueReport, error)
}
```

Updates use a patch struct, `DialUpdate`, with pointer fields for "set only if given".

**SQLite implementation.** [`sqlite.DB.Open`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/sqlite/sqlite.go#L73-L112) creates the folder, turns on WAL and `foreign_keys`, and runs embedded migrations, each in its own transaction, recorded in a `migrations` table. [`BeginTx`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/sqlite/sqlite.go#L193-L206) returns a wrapper [`Tx`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/sqlite/sqlite.go#L253-L257) that carries a fixed `now`, taken from a swappable `DB.Now`, so tests control time. [`NullTime`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/sqlite/sqlite.go#L261) stores times as RFC 3339 text.

Each public method opens a transaction, calls private helpers that take `*Tx`, and commits. [`UpdateDial`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/sqlite/dial.go#L98-L113):

```go
func (s *DialService) UpdateDial(ctx context.Context, id int, upd wtf.DialUpdate) (*wtf.Dial, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	dial, err := updateDial(ctx, tx, id, upd)
	if err != nil {
		return dial, err
	} else if err := attachDialAssociations(ctx, tx, dial); err != nil {
		return dial, err
	}
	return dial, tx.Commit()
}
```

The helpers can be combined inside one transaction, which is how `CreateDial` also adds the owner's membership. [`updateDial`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/sqlite/dial.go#L425-L460) loads the dial, checks `wtf.CanEditDial(ctx, dial)`, applies the patch, calls `dial.Validate()`, and runs the `UPDATE`. Row mapping is by hand: [`findDials`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/sqlite/dial.go#L286-L350) builds a `WHERE` list from the filter's non-nil fields and scans each row straight into a `wtf.Dial`, with `(*NullTime)(&dial.CreatedAt)` for time columns. There is no separate row struct.

So the rules are defined in the root (`CanEditDial`, `Validate`), but the SQLite package decides when to call them. There's no application layer between the UI and the database. Johnson's post accepts that trade: a cache or another backend implements the same interface and wraps the SQLite one ("You can add a UserCache that implements UserService which can wrap your PostgreSQL implementation").

**UI side.** The HTTP server is a driving adapter. Its [`Server`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/http/server.go#L68-L72) struct has one exported field per service interface, and [`handleDialIndex`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/http/dial.go#L49-L64) calls `s.DialService.FindDials`. [`cmd/wtfd/main.go`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/cmd/wtfd/main.go#L182-L202) is the composition root: `sqlite.NewDialService(m.DB)` is assigned to `m.HTTPServer.DialService`.

The CLI shows the payoff of the shared interface: [`cmd/wtf/dial_list.go`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/cmd/wtf/dial_list.go#L39) uses `http.NewDialService(...)`, a client that implements the same `wtf.DialService` over HTTP. It also shows the gap: the CLI builds that client inside the command and prints with `fmt.Println`, so it can't be tested with a fake.

**Tests.** The [`mock`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/mock/dial.go) package has one struct per interface, with one function field per method. Each method calls its function field:

```go
var _ wtf.DialService = (*DialService)(nil)

type DialService struct {
	FindDialsFn func(ctx context.Context, filter wtf.DialFilter) ([]*wtf.Dial, int, error)
	// ...
}

func (s *DialService) FindDials(ctx context.Context, filter wtf.DialFilter) ([]*wtf.Dial, int, error) {
	return s.FindDialsFn(ctx, filter)
}
```

[`TestDialIndex`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/http/dial_test.go#L17-L41) sets `s.DialService.FindDialsFn` and checks the HTML and JSON output. The SQLite tests use a real [`:memory:` database](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/sqlite/sqlite_test.go#L21-L41), with a `-dump` flag to keep a file for inspection. So the adapter is tested against real SQLite, and everything above it against mocks.

## 3. sqly (nao1215)

A CLI shell with in-memory SQLite underneath. The closest match to wisp in kind: one binary, one user, SQLite, an interactive UI. It is layered by layer, not by feature, and it enforces the layers with go-arch-lint in CI.

```
main.go               calls di.NewShell, runs it
di/                   composition root, hand-written
shell/                the interactive UI (driving adapter); holds a Usecases struct of interfaces
usecase/              interfaces only: QueryUsecase, ImportUsecase, MetadataUsecase ...
interactor/           implementations of usecase/*
  mock/               mockgen mocks of usecase/*
domain/
  model/              Table, Record, Cell ... (pure types)
  repository/         SQLite3Repository interface
infrastructure/
  memory/             SQLite implementation of SQLite3Repository
  persistence/        file writers, history
  filesql/            file loader
  mock/               mockgen mocks of domain/repository
```

**Repository interface.** [`domain/repository/sqlite.go`](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/domain/repository/sqlite.go#L17-L39) declares `SQLite3Repository` (`TablesName`, `List`, `Query`, `Exec`, …) with a `//go:generate mockgen` line that writes the mock into `infrastructure/mock`.

**SQLite implementation.** [`infrastructure/memory/sqlite3.go`](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/infrastructure/memory/sqlite3.go#L29-L44) returns the interface from its constructor and runs every method through one `inTx` helper. The comment there explains why: eight hand-written copies of begin/rollback/commit "could drift apart and none of them could report a rollback that failed."

```go
func NewSQLite3Repository(db config.MemoryDB) repository.SQLite3Repository {
	return &sqlite3Repository{db: db}
}

func (r *sqlite3Repository) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	_, err := infra.WithTransaction(ctx, infra.SQLTxBeginner{DB: r.db}, fn)
	return err
}
```

**Application service.** The interfaces sit in `usecase/`, for example [`QueryUsecase`](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/usecase/query.go#L10-L31). One struct, [`SQLite3Interactor`](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/interactor/sqlite3.go#L20-L75), implements four of them. Small functions such as `NewQueryUsecase(i) usecase.QueryUsecase { return i }` hand each consumer only the narrow interface it needs.

**Composition root.** [`di.NewShell`](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/di/di.go#L43-L80) builds the database, the repository, the interactor and the shell in order, and returns a cleanup function. Its package comment says it replaced google/wire: "A generator bought nothing for a graph that size."

**UI side.** The shell holds a [`Usecases`](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/shell/usecase.go#L14-L21) struct of interfaces. The `.tables` command is [`s.usecases.metadata.SchemaObjects(ctx)`](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/shell/tables.go#L30) followed by printing. [`TestDialectCommand`](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/shell/dialect_test.go#L15-L20) builds a shell with `Usecases{query: mock.NewMockQueryUsecase(ctrl)}` and sets expectations. One weak spot: commands print to a package-level `config.Stdout`, so tests capture the process's stdout instead of passing a writer.

**Enforcement, and where it bends.** [`.go-arch-lint.yml`](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/.go-arch-lint.yml#L35-L170) lists every component and the components and third-party packages each may use. A [workflow](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/.github/workflows/arch.yml#L41) runs `go-arch-lint check` on every pull request. The config is also a record of decisions. It lets `interactor` depend on `persistence-infra` directly, and says why ([lines 137-142](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/.go-arch-lint.yml#L137-L142)):

> Each format had an interface of its own with one implementation and one consumer, and nothing ever substituted one, so the indirection bought a file to change per format rather than a seam anyone used.

And for the one repository interface that stayed ([lines 143-145](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/.go-arch-lint.yml#L143-L145)):

> What is left in repository is what an interface earns: the session's SQL access, which the mocks in infrastructure/mock stand in for when a test needs a failure a real database will not produce on demand.

## 4. crush (Charmbracelet)

A bubbletea TUI with SQLite through [sqlc](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/sqlc.yaml), which generates typed query functions from `.sql` files. The TUI is one of two front ends; the other is a client for a crush server. Both implement one interface, so the TUI doesn't know which it has. This is the closest example of "the TUI is just one adapter" in a bubbletea app.

```
internal/
  db/              sqlc output: Queries, Querier interface, row structs; migrations
  session/         Session type + Service interface + service (uses db.Queries) + pubsub
  message/ history/ permission/ ...   same shape
  pubsub/          generic Broker[T] used by every service to publish changes
  app/             App{Sessions, Messages, ...}: the composition root
  workspace/       Workspace interface for front ends; AppWorkspace (in-process) and ClientWorkspace (remote)
  ui/              bubbletea models; hold a workspace.Workspace
```

**Domain and storage, in one package.** [`session.Service`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/session/session.go#L67-L91) is an interface defined next to its only implementation, the producer-side pattern the Go wiki warns against. The private `service` struct holds `*db.Queries`. [`Create`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/session/session.go#L105-L117) writes the row, maps it, and publishes an event that the TUI receives:

```go
func (s *service) Create(ctx context.Context, title string) (Session, error) {
	dbSession, err := s.q.CreateSession(ctx, db.CreateSessionParams{
		ID:    uuid.New().String(),
		Title: title,
	})
	if err != nil {
		return Session{}, err
	}
	session := s.fromDBItem(dbSession)
	s.Publish(pubsub.CreatedEvent, session)
	return session, nil
}
```

[`fromDBItem`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/session/session.go#L347-L366) turns sqlc's `db.Session` (with `sql.NullString` fields and JSON in a text column) into the plain `session.Session`. So the domain package imports the storage package, the opposite of wtf. It works because sqlc's generated code is the adapter, and `session` is where the domain type and the mapping both live. Tests run the real service on a SQLite file in [`t.TempDir()`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/session/session_test.go#L11-L17).

**Composition root.** [`app.New`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/app/app.go#L133-L161) does `q := db.New(conn)`, then `session.NewService(q, conn)`, `message.NewService(q)` and so on, and stores them in [`App`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/app/app.go#L65-L72).

**UI side.** [`workspace.Workspace`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/workspace/workspace.go#L137-L140) is documented as "the main abstraction consumed by the TUI and CLI. It groups every operation a frontend needs to perform against a running workspace, regardless of whether the workspace is in-process or remote." `AppWorkspace.ListSessions` is one line, [`return w.app.Sessions.List(ctx)`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/workspace/app_workspace.go#L58-L60). `ClientWorkspace.ListSessions` makes an RPC. Events reach the TUI through [`Subscribe(program *tea.Program)`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/workspace/workspace.go#L313), which forwards service events to the program as `tea.Msg`.

The UI guide, [`ui/AGENTS.md`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/ui/AGENTS.md#L9-L10), says: "Never do IO or expensive work in `Update`; always use a `tea.Cmd`. Never change the model state inside of a command." So workspace calls go inside the returned function, for example in [`loadInitialSession`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/ui/model/ui.go#L831-L852):

```go
return func() tea.Msg {
	sessions, err := m.com.Workspace.ListSessions(ctx)
	if err != nil || len(sessions) == 0 {
		return nil
	}
	return m.sessionLoadCmd(ctx, seq, sessions[0].ID)()
}
```

Not every call follows it: [`NewSessions`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/ui/dialog/sessions.go#L69-L76) lists sessions synchronously when the dialog opens.

**Fakes for the UI.** The interface is large (about 170 lines), so tests don't implement it. They embed it, which satisfies the interface, and override only what the test touches. [`helpers_test.go`](https://github.com/charmbracelet/crush/blob/d96b60b49f7c8371c6747e6826d3f9cb9cd41684/internal/ui/dialog/helpers_test.go#L29-L36):

```go
type pickerTestWorkspace struct{ workspace.Workspace }

func (pickerTestWorkspace) Config() *config.Config {
	return &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}
}

func (pickerTestWorkspace) WorkingDir() string { return "/nonexistent-crush-test-dir" }
```

A method that isn't overridden calls through a nil interface and panics, so a test that reaches an unexpected call fails loudly. About ten UI test files use this pattern.

**Enforcement.** None beyond `internal/`. crush's lint config has no layer rules.

## 5. soft-serve (Charmbracelet)

A git server whose SSH session runs a bubbletea TUI. Useful as a contrast: it has a store interface but a concrete backend, and its TUI depends on the concrete type.

```
pkg/
  db/                DB, Tx, Handler interface (sqlx), migrations for sqlite and postgres
  db/models/         row structs
  store/             Store interface = RepositoryStore + UserStore + ...
  store/database/    implementation of store.Store
  proto/             Repository, User interfaces (domain view)
  backend/           Backend struct: the application service, concrete
  ssh/cmd/           cobra commands over SSH (driving adapter)
  ui/                bubbletea TUI (driving adapter)
cmd/cmd.go           composition root; puts everything into context.Context
```

**Repository interface.** [`store.RepositoryStore`](https://github.com/charmbracelet/soft-serve/blob/e87b6c01725c8f5fc3632dfc7e01c1d3f4573840/pkg/store/repo.go#L10-L29) takes a `db.Handler` as the second argument of every method, so the caller chooses whether the call runs inside a transaction. It returns `models.Repo` row structs, not domain objects. [`store.Store`](https://github.com/charmbracelet/soft-serve/blob/e87b6c01725c8f5fc3632dfc7e01c1d3f4573840/pkg/store/store.go) embeds seven such interfaces.

**SQL implementation.** [`GetRepoByName`](https://github.com/charmbracelet/soft-serve/blob/e87b6c01725c8f5fc3632dfc7e01c1d3f4573840/pkg/store/database/repo.go#L60-L66) is four lines of sqlx: `tx.Rebind("SELECT * FROM repos WHERE name = ?;")`, `tx.GetContext(...)`, wrap the error. `Rebind` turns `?` into `$1` for Postgres.

**Application service.** [`backend.Backend`](https://github.com/charmbracelet/soft-serve/blob/e87b6c01725c8f5fc3632dfc7e01c1d3f4573840/pkg/backend/backend.go#L17-L44) is a struct holding `*db.DB` and `store.Store`. [`CreateRepository`](https://github.com/charmbracelet/soft-serve/blob/e87b6c01725c8f5fc3632dfc7e01c1d3f4573840/pkg/backend/repo.go#L68-L86) calls `os.Mkdir` and `git.Init` directly, then opens a transaction with [`d.db.TransactionContext`](https://github.com/charmbracelet/soft-serve/blob/e87b6c01725c8f5fc3632dfc7e01c1d3f4573840/pkg/db/db.go#L58-L78) and calls the store inside it. Git and the filesystem have no port. The one seam for git is a package variable, `binVersion`, that tests swap.

**UI side.** [`cmd/cmd.go`](https://github.com/charmbracelet/soft-serve/blob/e87b6c01725c8f5fc3632dfc7e01c1d3f4573840/cmd/cmd.go#L28-L37) builds the store and backend and puts both into the context. The TUI gets the backend back with [`common.Backend()`](https://github.com/charmbracelet/soft-serve/blob/e87b6c01725c8f5fc3632dfc7e01c1d3f4573840/pkg/ui/common/common.go#L76-L79), which returns `*backend.Backend`. The selection page calls [`be.Repositories(ctx)`](https://github.com/charmbracelet/soft-serve/blob/e87b6c01725c8f5fc3632dfc7e01c1d3f4573840/pkg/ui/pages/selection/selection.go#L184-L198) synchronously in `Init`. Because the type is concrete, the TUI can't be tested with a fake. The backend is tested on [real SQLite](https://github.com/charmbracelet/soft-serve/blob/e87b6c01725c8f5fc3632dfc7e01c1d3f4573840/pkg/backend/settings_test.go#L20-L37), and end-to-end behaviour with `testscript` files. The only TUI unit test in `pkg/ui` checks a file-name helper.

## 6. mattermost store layers (short)

The pattern of stacking implementations of one interface, at large scale. [`store.Store`](https://github.com/mattermost/mattermost/blob/fbc2e25ab9f592a0ffebde24069277434168ac3a/server/channels/store/store.go#L25-L37) returns sub-stores (`Channel() ChannelStore`, …). `sqlstore` implements it; [`SqlChannelStore.Get`](https://github.com/mattermost/mattermost/blob/fbc2e25ab9f592a0ffebde24069277434168ac3a/server/channels/store/sqlstore/channel_store.go#L979-L995) runs a squirrel query and maps `sql.ErrNoRows` to `store.NewErrNotFound`. A [`go:generate`](https://github.com/mattermost/mattermost/blob/fbc2e25ab9f592a0ffebde24069277434168ac3a/server/channels/store/store.go#L1) step generates `retrylayer` and `timerlayer` wrappers for every method. [`RetryLayerChannelStore.Get`](https://github.com/mattermost/mattermost/blob/fbc2e25ab9f592a0ffebde24069277434168ac3a/server/channels/store/retrylayer/retrylayer.go#L1904-L1923) retries up to three times. The platform service [stacks them](https://github.com/mattermost/mattermost/blob/fbc2e25ab9f592a0ffebde24069277434168ac3a/server/channels/app/platform/service.go#L326-L363): SQL, then retry, then search, then timer, then local cache. Mocks for every store are generated into `storetest/mocks`. This is Ben Johnson's "layer implementations" idea, carried out with code generation. Data types live in a shared `model` package used by every layer, which is the "models package" Go guidance tries to avoid. It works for Mattermost because `model` is also its public API.

## Enforcing layers and acyclicity

**What Go gives for free.**

- **No import cycles.** The compiler rejects a package that imports itself directly or indirectly. This is the only rule enforced everywhere. It does not stop a lower layer from importing a higher one, as long as no cycle forms.
- **`internal/`.** From the `go` command's [docs](https://github.com/golang/go/blob/62657d689773e42ce5f54efae41a4007f68586d6/src/cmd/go/alldocs.go#L2964-L2991): "Code in or below a directory named "internal" is importable only by code that shares the same import path above the internal directory." This limits who can see a package from outside. It says nothing about direction between siblings. Fleet uses it for bounded contexts: `server/activity/internal/mysql` and `internal/service` can't be imported from outside `server/activity`.

**Tools that check direction.**

| Tool | How rules are written | Real use found |
|---|---|---|
| [go-cleanarch](https://github.com/roblaszczak/go-cleanarch/blob/03b96056c4c9ff2a739629f1e39f32715d3f9e65/cleanarch/cleanarch.go#L38-L43) | No config. Directory names decide the layer: domain=1, application=2, interfaces=3, infrastructure=4. A layer may import only lower numbers in the same module. Across modules, only interfaces→infrastructure is allowed ([lines 137-162](https://github.com/roblaszczak/go-cleanarch/blob/03b96056c4c9ff2a739629f1e39f32715d3f9e65/cleanarch/cleanarch.go#L137-L162)). | wild-workouts, mapping `ports` to interfaces and `adapters` to infrastructure |
| [go-arch-lint](https://github.com/fe3dback/go-arch-lint/blob/6843109e80be0458ecf6de191cba9363040090a6/.go-arch-lint.yml) | YAML: named components (globs of packages), named vendors (third-party imports), and for each component `mayDependOn` and `canUse`. Anything not listed is an error. | [sqly](https://github.com/nao1215/sqly/blob/0c9fd26da711ec77d1305b4506ced4cb65140684/.go-arch-lint.yml), go-arch-lint itself; a GitHub code search lists at least 30 repos with a config |
| [archtest](https://github.com/matthewmcnew/archtest/blob/f1b53a45c22dc9c8b9cfc0ac08ecfec2a2fd67e4/README.md) | Go test code: `archtest.Package(t, "x/...").ShouldNotDependOn("y")`. Runs with `go test`. | Fleet has its own fork in [`server/archtest`](https://github.com/fleetdm/fleet/blob/1f2c06668d382082fdf70b92c2b3a37caf64831e/server/archtest/archtest.go) with `IgnoreDeps` and test-import options. [`server/activity/arch_test.go`](https://github.com/fleetdm/fleet/blob/1f2c06668d382082fdf70b92c2b3a37caf64831e/server/activity/arch_test.go) states per-package rules such as "root package has no Fleet dependencies" and "api/http only depends on api". |
| [depguard](https://github.com/OpenPeeDeeP/depguard/blob/32db8cfae7d1140ff435bb1eeece0b322a6f1104/README.md) (in golangci-lint) | Lists keyed by file globs, each with `allow` and `deny` import prefixes. A layer rule is a list whose `files` match one layer and whose `deny` names the layers above it. | Not found used for layers in the repos read. Mattermost's [depguard rule](https://github.com/mattermost/mattermost/blob/fbc2e25ab9f592a0ffebde24069277434168ac3a/server/.golangci.yml#L82-L89) only bans `math/rand`. |

The three approaches differ in what they cost:

- go-cleanarch needs no config but forces directory names, and it can't express "this adapter may use that vendor".
- go-arch-lint is an allow-list, so a new package fails the check until someone places it. sqly uses the YAML comments to record why each odd edge exists.
- archtest needs no new tool in CI. The rules are Go code next to the packages they guard, and a failure shows up in `go test`.
- depguard is already in golangci-lint, but it matches by file glob, so per-layer rules get long.

## Where Go idiom pushes back

**Define interfaces at the consumer, and return concrete types.** The Go wiki's [CodeReviewComments](https://github.com/golang/wiki/blob/fbacc0d59e99695c246a9c49039093abecd2d591/CodeReviewComments.md#L313-L358):

> Go interfaces generally belong in the package that uses values of the interface type, not the package that implements those values. The implementing package should return concrete (usually pointer or struct) types: that way, new methods can be added to implementations without requiring extensive refactoring.

> Do not define interfaces on the implementor side of an API "for mocking"; instead, design the API so that it can be tested using the public API of the real implementation.

> Do not define interfaces before they are used: without a realistic example of usage, it is too difficult to see whether an interface is even necessary, let alone what methods it ought to contain.

How the codebases measure up:

- wild-workouts follows it for read models and outside services (declared in `app/query` and `app/command`). Its repositories sit in `domain`, which is DDD's rule, not Go's. The domain package doesn't use the interface itself.
- wtf puts every interface in the root package. That is neither consumer nor producer. Johnson treats the root as a shared vocabulary that every subpackage, both consumers and producers, imports.
- crush's `session.NewService` returns the `Service` interface from the producer package. That is the wiki's "DO NOT DO IT" example. sqly's `NewSQLite3Repository` does the same.
- go-clean-template puts interfaces in `contracts.go` files in [`repo/`](https://github.com/evrone/go-clean-template/blob/6ec2e3ed3d22a209b88561a203dc8567c84b3962/internal/repo/contracts.go) and [`usecase/`](https://github.com/evrone/go-clean-template/blob/6ec2e3ed3d22a209b88561a203dc8567c84b3962/internal/usecase/contracts.go), with mockgen lines.

In practice, the wiki rule and DDD agree more than they seem. A repository interface is declared by the core that consumes it, and that is the point of a port. Where they differ is wiring. A producer-side interface lets the composition root hold the interface type, and a consumer-side one means the root holds the concrete type and passes it in. Both work. The wiki's last point, no interface before a real second user, is the one sqly learned the hard way and wrote into its config.

**Avoid packages named after what they contain.** The same [wiki](https://github.com/golang/wiki/blob/fbacc0d59e99695c246a9c49039093abecd2d591/CodeReviewComments.md#L522-L529): "Avoid meaningless package names like util, common, misc, api, types, and interfaces." A `models` package is the same kind of name. soft-serve has `db/models`, sqly has `domain/model`, and mattermost's `model` is its public API. wtf avoids it by making the domain package the app's own name, so code reads `wtf.Dial`.

**Fewer, larger packages.** Dave Cheney, [Practical Go](https://dave.cheney.net/practical-go/presentations/qcon-china.html) §5.1: "prefer fewer, larger packages", "Your default position should be to not create a new package", and "A Java package is equivalent to a single `.go` source file. A Go package is equivalent to a whole Maven module or .NET assembly." wild-workouts' one-package-per-layer-per-service shape gives 7 to 9 packages per service. For a CLI the size of wisp, that is many packages for little code.

**Package by layer versus by feature.** Johnson's post rejects both pure forms. Grouping by layer (Rails-style `models/`, `controllers/`) gives "atrocious" names and "circular dependencies". Grouping by feature or module has "the same issue of circular dependencies". His answer is the third option: group by dependency (`sqlite/`, `http/`), with the domain as a shared root. wild-workouts groups by feature at the top (`trainer`, `trainings`) and by layer inside each, which works because the features are separate binaries that talk over gRPC.

**Interfaces for behaviour the function needs.** Cheney §6.3: let functions "define the behaviour they require", for example by taking an `io.Writer` instead of a file. This is the small-scale version of a port. sqly's narrow `QueryUsecase`, `ImportUsecase` and `MetadataUsecase` interfaces, all implemented by one struct, apply it to services.

## How the UI sits on top

Every codebase treats the UI as a driving adapter. The differences are in how testable it is.

| Codebase | UI depends on | How UI tests replace the core | Gap |
|---|---|---|---|
| wild-workouts | `app.Application` struct of handler interfaces | Component tests keep the real app and mock only other services | HTTP handlers are thin and not unit-tested separately |
| wtf | Exported service-interface fields on `http.Server` | `mock.DialService` with function fields | The CLI builds its client inline and prints to stdout, so it can't use the mocks |
| sqly | `shell.Usecases` struct of narrow interfaces | gomock mocks generated from `usecase/` | Output goes to a package-level `Stdout`; tests capture the process's stdout |
| crush | One `workspace.Workspace` interface | Test structs embed the interface and override a few methods | Some dialogs call it synchronously |
| soft-serve | Concrete `*backend.Backend` from context | None; tests use real SQLite and `testscript` | The TUI can't be tested in isolation |

For bubbletea, crush adds two rules the others don't need. I/O runs in a `tea.Cmd`, never in `Update`, and service changes come back as `tea.Msg` through a subscription. The interface the TUI holds is therefore both a set of calls and a source of events.

## Comparison

| | wild-workouts | wtf | sqly | crush | soft-serve | mattermost |
|---|---|---|---|---|---|---|
| UI | HTTP, gRPC | HTTP server, CLI | interactive shell | bubbletea TUI, CLI | SSH TUI, SSH CLI, HTTP | HTTP, websockets |
| Storage | Firestore, MySQL | SQLite | SQLite in memory | SQLite (sqlc) | SQLite or Postgres (sqlx) | Postgres |
| Layers | domain, app (command, query), adapters, ports | root domain, implementation subpackages, cmd | model, repository, usecase, interactor, infrastructure, shell, di | per-area service packages, app, workspace, ui | store, backend, ui, ssh | model, store layers, app, api |
| Grouped by | feature, then layer | dependency | layer | feature | layer | layer |
| Repository interface lives in | domain package | root package | `domain/repository` | the service's own package | `store` | `store` |
| Domain rules live in | domain methods, private fields | root functions, called from `sqlite` | `domain/model` and interactor | service package | backend | app |
| Transaction owner | repository, through `updateFn` | sqlite service method | repository `inTx` | service | backend, through `db.Handler` | store |
| Reads separate from writes | yes: query handlers and read models | no | no | no | no | no |
| Interface for every I/O | yes | yes | no, removed where unused | database and remote yes; shell, git no | database yes; git, filesystem no | database yes |
| DI | by hand in `service/` | by hand in `cmd/*/main.go` | by hand in `di/` (wire removed) | by hand in `app.New` | by hand, then stored in `context.Context` | by hand |
| Mocks | hand-written in tests | hand-written `mock/` package | gomock | embedded-interface fakes | none | generated (mockery) |
| Layer check | go-cleanarch in CI | none | go-arch-lint in CI | none | none | none (depguard for `math/rand` only) |
| Size for wisp | too heavy | about right | about right, more packages | right UI pattern | the warning | too heavy |

## What this means for wisp

wisp today has top-level packages per area (`store`, `tmux`, `worktree`, `task`, `status`, `pick`, `command`), with `main.go` at the module root. The companion note found that its tests already isolate tmux, git and SQLite with real instances in temporary folders. With that in mind:

1. **Use wtf's shape.** One leaf package holds the domain types (task, workspace, agent and their states), their rules, and the interfaces for each kind of I/O: a store, tmux and git. It imports nothing else from wisp. One package per technology implements those interfaces: `sqlite` (today's `store`), `tmux`, `git` (today's `worktree`). One package holds the application services that need more than one port, such as "remove a workspace", which touches tmux, git and the store. The TUI (`pick`) and the cobra commands (`command`) are driving adapters on top. `main` wires everything. Domains with a hierarchy fit inside the domain package as types (a task has workspaces, a workspace has agents). They don't need a package each until one grows large.
2. **Take wild-workouts' domain discipline, not its machinery.** Private fields and methods such as `Workspace.Archive()` that return an error when the state doesn't allow it. A `StoreUpdate(ctx, id, func(*Workspace) error)` callback, so transactions stay inside the SQLite adapter, with a test that a failed commit is reported (wild-workouts' own version doesn't do that). Skip the generic command and query handlers and the decorators. If reads for the picker need a flat shape, add one read method to the store that returns it. That is the useful part of CQRS at this size.
3. **Take crush's UI boundary.** `pick` holds one interface with the operations the picker needs and an event subscription. It does every call inside a `tea.Cmd`. Tests use a struct that embeds the interface and overrides only the methods the test uses.
4. **Take sqly's enforcement and its restraint.** Write the allowed edges in a `.go-arch-lint.yml`, or as archtest-style assertions in a `_test.go` to avoid a new tool, and check them in CI. Add an interface only where a test needs a failure that a real tmux, git or SQLite can't produce on demand, or where there is a second implementation. Otherwise pass the concrete type. This follows the Go wiki's rule, and it is the conclusion sqly reached after trying it the other way.

## Open questions

- **Where does wisp's domain package live?** wtf's layout needs the root package to be the domain, which means moving `main.go` to `cmd/wisp/`. The alternative is a named leaf package, such as `workspace`, that plays the same role.
- **Should application services and the domain share a package?** wtf merges its application logic into the SQLite adapter, and wild-workouts gives it its own package. wisp's remove and restore flows cross tmux, git and SQLite. That argues for a separate package, so they can be tested with fake ports.
