# Composing one row from several domains in Go, without GraphQL

Date: 2026-12-10. Read two Go batch-loader libraries, gitea, kubernetes, docker CLI, mattermost, wild-workouts and wtf at the commits linked below, the Go standard library's registration APIs, and the authors' own write-ups on API composition, CQRS and backend-for-frontend. The goal is one way for wisp's picker, `wisp list` and `wisp info` (and later a JSON view for a phone or web page) to build the same task row, with each domain still owning its data and the facts it derives.

Companion notes: [DDD with ports and adapters in Go](2026-12-09-ddd-ports-adapters-in-go.md) (package layout and storage), [How large Go CLIs are layered](2026-12-09-go-cli-layering.md), and [A map of wisp as it is today](2026-12-09-wisp-domain-map.md), whose "The same fact read differently" section is the problem this note answers.

## Question

In a GraphQL backend this is the schema's job: the owning domain defines a type, higher domains add fields to it with field resolvers that batch their reads per request (DataLoader), and each UI component asks for the fields it needs with a Relay fragment. wisp is a Go CLI with one SQLite file, tmux and git, and no GraphQL. What are the real options in Go for building one row out of data from several domains, so that:

- each domain owns its data and its derived fields ("dormant" is computed in one place);
- imports only point downward: repo < task < session < agent < status < orchestration, with the apps (cli, hooks, picker) on top;
- three UIs, and later a JSON one, get the same answer?

## Terms

Each term is defined once here and used with this meaning below.

- **Row**: everything one UI shows for one task. For the picker: the task's name and outcome line, its worktrees with setup state, whether it is archived or dormant, and each agent's status, its place in the urgency order, and its conversation name.
- **Derived field**: a fact computed from stored facts, not stored itself. Dormant, archived (for a task with several worktrees), a task's status (the most urgent of its agents) and the urgency order are derived fields.
- **Batch read**: one call that loads one kind of data for many keys at once ("the agents of these 20 tasks") and returns a map by key. It replaces one query per row (the "N+1" pattern).
- **Batched loader** (DataLoader): a per-request object that collects single-key `Load(key)` calls made close together in time, runs one batch read for all of them, and caches the results for the rest of the request.
- **Composer**: code above all the domains a row needs. It calls each domain's batch reads, then builds the row. Chris Richardson calls this an *API composer*.
- **Read model** (or projection): a separate stored shape, built for one screen or query, kept up to date from the write side. CQRS ("command query responsibility segregation") is the pattern of reading from such a model instead of from the domain objects.
- **Registry**: a table in a lower package that higher packages add entries to at start-up (`sql.Register`, `image.RegisterFormat`). The lower package calls the entries without importing their packages.

## Method

Shallow clones, read as data and never built or run. Links are pinned to the commit read. Standard-library links are pinned to the `go1.27.3` tag.

| Project | Why it's here | Commit |
|---|---|---|
| [graph-gophers/dataloader](https://github.com/graph-gophers/dataloader/tree/89b89d9fdcb12f31f5786dbbbe07a9879daa9e28) | The original Go port of Facebook's DataLoader | `89b89d9` |
| [vikstrous/dataloadgen](https://github.com/vikstrous/dataloadgen/tree/e93635f4a7bed7f70feba8efe81dcea3238168b9) | The loader [gqlgen's docs](https://gqlgen.com/reference/dataloaders/) recommend | `e93635f` |
| [go-gitea/gitea](https://github.com/go-gitea/gitea/tree/c74541415676471a97a3d7dd366f7666ce3b4ba7) | `IssueList.LoadAttributes` and the `convert` package | `c745414` |
| [kubernetes/kubernetes](https://github.com/kubernetes/kubernetes/tree/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210) | Table printers and `TableConvertor` behind `kubectl get` | `b63bb47` |
| [kubernetes/enhancements](https://github.com/kubernetes/enhancements/tree/880183cf97e9b175f6c22e454085a88c54959165) | KEP-2334, server-side printing | `880183c` |
| [docker/cli](https://github.com/docker/cli/tree/5e7b585d539ef4051491c48628f5f02a659209b5) | `formatter` contexts for `docker ps` | `5e7b585` |
| [mattermost/mattermost](https://github.com/mattermost/mattermost/tree/fbc2e25ab9f592a0ffebde24069277434168ac3a) | `PreparePostListForClient` in the app layer | `fbc2e25` |
| [prometheus/client_golang](https://github.com/prometheus/client_golang/tree/ed651d34a6b2756e42804df42e3d42cb94ee3b14) | `Collector` registration | `ed651d3` |
| [cli/cli](https://github.com/cli/cli/tree/ba1007a6a81227d9f4b7980fa89f5978ee1e9414) | `--json` field lists | `ba1007a` |
| [ThreeDotsLabs/wild-workouts-go-ddd-example](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/tree/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791) | The query side of a Go DDD example | `8ecfcdf` |
| [benbjohnson/wtf](https://github.com/benbjohnson/wtf/tree/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63) | Reads that cross aggregates on SQLite | `05bc90c` |
| wisp (private, `yfarge/wisp`) | Today's code, for the inputs of dormant and ranking | `75b91fa` |

Pattern write-ups read: Chris Richardson's [API Composition](https://microservices.io/patterns/data/api-composition.html) and [CQRS](https://microservices.io/patterns/data/cqrs.html) pages, Martin Fowler's [CQRS](https://martinfowler.com/bliki/CQRS.html) (2011), Greg Young's [CQRS Documents](https://cqrs.wordpress.com/wp-content/uploads/2010/11/cqrs_documents.pdf) (2010), Vaughn Vernon's [Effective Aggregate Design, Part II](https://www.dddcommunity.org/wp-content/uploads/files/pdf_articles/Vernon_2011_2.pdf) (2011), Sam Newman's [Backends For Frontends](https://samnewman.io/patterns/architectural/bff/) and Phil Calçado's [The Back-end for Front-end Pattern](https://philcalcado.com/2015/09/18/the_back_end_for_front_end_pattern_bff.html) (2015), and SQLite's own [Many Small Queries Are Efficient In SQLite](https://www.sqlite.org/np1queryprob.html).

One small Go program was written and run in the scratchpad to check two struct-embedding pitfalls ([section 6](#6-struct-embedding)).

## Summary

**There is no Go equivalent of "a higher domain adds a field to a lower type".** Go types are closed: only the package that declares a type can add methods to it, and a lower package can't hold a field of a higher package's type without importing it. Every Go codebase read solves the same problem the other way round. **The row type is declared at the top, by the code that composes it, and the domains below each offer batch reads and pure functions for their derived fields.**

The options, and who uses them:

1. **Batched loaders** (graph-gophers/dataloader, dataloadgen). They only help when many goroutines call `Load` at the same time, as GraphQL resolvers do. Both wait 16 ms by default before running a batch. Sequential code gets one batch per key, each after a 16 ms wait. In a CLI, `LoadAll` is just a batch read with extra machinery.
2. **List loaders on the model** (gitea's `IssueList.LoadAttributes`). The higher model, `Issue`, has empty slots for lower ones (`Repo`, `Poster`) and fills them for a whole list in a few queries. This only respects layering because issues sit above repos and users. For wisp the slots would point up (a task holding statuses), so the shape can't be copied as is. The batch reads behind it can.
3. **A registry the higher packages register into** (kubernetes table handlers, `database/sql`, `image`, prometheus). This is the closest thing to a field resolver. But kubernetes, the one real case of registered row printers, puts every registration for every built-in type in one package that imports all of them. The registry decouples the generic table code, not the domains. Docker gets the same "one row, many output formats" result with a plain struct whose methods are the columns.
4. **A composer** (API composition in one process). This is gitea's `services/convert`, mattermost's `app.PreparePostListForClient`, docker's `ContainerContext`, and kubernetes's server-side `Table`, which exists so that "kubectl and other web interfaces" print the same columns. One package above the domains builds one typed row. The domains own the rules it calls.
5. **A CQRS read model**. Only wild-workouts separates reads in Go. It keeps one database and computes derived fields by calling domain methods while it maps rows. Nobody read builds a projection table for a list view. Fowler: "for most systems CQRS adds risky complexity."
6. **SQL views or joins across domain tables**. gitea does this inside its model layer (the issues package queries the `project` and `label` tables directly). It is fast, but it ties the query to other domains' schemas. For wisp it can't produce the whole row anyway, because dormant needs tmux and git.
7. **Struct embedding** (`struct{ agent.Agent; status.Current }`). Fine inside one package. It is risky for a row that becomes JSON: two fields with the same name at the same depth both vanish from the output with no error, and an embedded type's `MarshalJSON` takes over the whole struct. Both were checked by running code.

**Recommendation for wisp: a composer in `orchestration`, fed by per-domain batch reads, with derived rules as pure functions in their owning domains.** One `orchestration.Item` type, with explicit JSON tags, is what the picker, `list`, `info` and any future JSON view consume. `task.Dormant` stays in `task`, but it takes `live` as an argument, because liveness belongs to the session domain above it. `status.Rank` and `status.MostUrgent` stay in `status`, and the copy of `rank` in `pick/data.go` goes away. The composer is split into an I/O half (`load`) and a pure half (`Assemble`), so most tests are table tests with no SQLite or tmux.

**Main trade-off:** the composer is one place that knows every domain's read shape. Adding a column means changing the owning domain and the composer, where GraphQL would let the domain add the field alone. With five domains, three apps and one team, that central place is also what stops the apps from disagreeing.

## 1. Batched loaders

**What they are.** A loader is created per request. Code calls `loader.Load(ctx, key)` from many places, often from different goroutines. The loader holds new keys for a short window, then calls your batch function once with all of them, and hands each caller its value. Results are cached for the loader's lifetime.

**graph-gophers/dataloader.** [`NewBatchedLoader`](https://github.com/graph-gophers/dataloader/blob/89b89d9fdcb12f31f5786dbbbe07a9879daa9e28/dataloader.go#L201-L222) sets `wait: 16 * time.Millisecond` and an in-memory cache by default. [`Load`](https://github.com/graph-gophers/dataloader/blob/89b89d9fdcb12f31f5786dbbbe07a9879daa9e28/dataloader.go#L228-L300) checks the cache, starts a batcher goroutine and a sleeper goroutine if none is running, queues the key, and returns a *thunk*: a function that blocks until the batch has run. The [README](https://github.com/graph-gophers/dataloader/blob/89b89d9fdcb12f31f5786dbbbe07a9879daa9e28/README.md#L48-L51) says its cache is "intended only to be used for short lived DataLoaders (i.e. DataLoaders that only exist for the life of an http request)".

**vikstrous/dataloadgen.** Same model, generic, faster, and it can return a map from the batch function (`NewMappedLoader`). Its [README](https://github.com/vikstrous/dataloadgen/blob/e93635f4a7bed7f70feba8efe81dcea3238168b9/README.md#L7-L13) describes the intended use in GraphQL terms: "A Loader object is created per graphql request. Each of many concurrently executing graphql resolver functions call `Load()`… Each call to `Load()` with a new key is delayed slightly". The delay is literal. [`startBatch`](https://github.com/vikstrous/dataloadgen/blob/e93635f4a7bed7f70feba8efe81dcea3238168b9/dataloadgen.go#L329-L347) starts a goroutine that runs `time.Sleep(l.wait)` (16 ms by default, [line 51](https://github.com/vikstrous/dataloadgen/blob/e93635f4a7bed7f70feba8efe81dcea3238168b9/dataloadgen.go#L49-L51)) before it fetches. [`Load`](https://github.com/vikstrous/dataloadgen/blob/e93635f4a7bed7f70feba8efe81dcea3238168b9/dataloadgen.go#L164-L166) is `LoadThunk(ctx, key)()`, so it blocks right away. gqlgen's [dataloader guide](https://gqlgen.com/reference/dataloaders/) uses this library and builds new loaders in an HTTP middleware for each request.

**Outside GraphQL, in a CLI.** Batching only happens when several `Load` calls land inside one window before anyone waits. GraphQL executors make that happen: they resolve sibling fields on many goroutines. A Go CLI that builds rows in a `for` loop calls `Load`, waits, then calls `Load` again. Each key becomes its own batch, and each batch costs a 16 ms sleep. With 40 agents that is 640 ms per picker refresh, worse than plain queries. To get batching you either start a goroutine per row (and then wait for all of them), or collect the keys yourself and call [`LoadAll`](https://github.com/vikstrous/dataloadgen/blob/e93635f4a7bed7f70feba8efe81dcea3238168b9/dataloadgen.go#L250). Collecting the keys yourself is a batch read. The loader then only adds its per-command cache, which a command that builds its rows once doesn't need.

**What to keep.** The batch function's signature is the useful part: `func(ctx, keys []K) (map[K]V, error)`. Give each domain batch reads shaped like that, and call them directly.

## 2. gitea: list loaders on the model

**The pattern.** [`IssueList`](https://github.com/go-gitea/gitea/blob/c74541415676471a97a3d7dd366f7666ce3b4ba7/models/issues/issue_list.go#L20) is `[]*Issue`. The `Issue` struct has fields for related objects that the ORM ignores (`xorm:"-"`): `Repo *repo_model.Repository`, `Poster *user_model.User`, `Labels`, `Milestone`, `Projects`, `Assignees` and more, plus `isLabelsLoaded`-style flags ([issue.go L60-L103](https://github.com/go-gitea/gitea/blob/c74541415676471a97a3d7dd366f7666ce3b4ba7/models/issues/issue.go#L60-L103)). Each `Load*` method on the list gathers IDs, runs one chunked `IN (...)` query, and fills the fields. [`LoadAttributes`](https://github.com/go-gitea/gitea/blob/c74541415676471a97a3d7dd366f7666ce3b4ba7/models/issues/issue_list.go#L414-L449) calls eight of them in a row. A page of issues costs about eight queries, not eight per issue. The router calls it once per page ([issue_list.go L582](https://github.com/go-gitea/gitea/blob/c74541415676471a97a3d7dd366f7666ce3b4ba7/routers/web/repo/issue_list.go#L582)).

**Who owns which load.** The loads live in the higher package, `models/issues`, which imports `models/repo`, `models/user` and `models/project`. That points downward: issues belong to repos and are written by users. The loads differ in how much they respect the lower package's ownership:

- [`LoadPosters`](https://github.com/go-gitea/gitea/blob/c74541415676471a97a3d7dd366f7666ce3b4ba7/models/issues/issue_list.go#L70-L90) calls `user_model.GetUsersMapByIDs`, a batch read owned by the user package. The user package keeps its table to itself.
- [`LoadRepositories`](https://github.com/go-gitea/gitea/blob/c74541415676471a97a3d7dd366f7666ce3b4ba7/models/issues/issue_list.go#L36-L68) queries the repository table itself, scanning into `repo_model.Repository`.
- [`LoadProjects`](https://github.com/go-gitea/gitea/blob/c74541415676471a97a3d7dd366f7666ce3b4ba7/models/issues/issue_list.go#L166-L197) joins the `project` and `project_issue` tables directly.

So gitea uses both styles, and only the first keeps a table's SQL inside its owner.

**The view layer.** [`services/convert`](https://github.com/go-gitea/gitea/blob/c74541415676471a97a3d7dd366f7666ce3b4ba7/services/convert/issue.go#L28-L48) turns a model into the API type. `ToAPIIssue`'s comment says it "assumes some fields assigned with values: Required - Poster, Labels". It also calls `issue.LoadPoster`, `LoadRepo` and others itself. Those are no-ops when the field is already set ([`LoadPoster`](https://github.com/go-gitea/gitea/blob/c74541415676471a97a3d7dd366f7666ce3b4ba7/models/issues/issue.go#L207-L213)), and a single query per issue when it isn't. Forgetting `LoadAttributes` doesn't break anything, it just goes quietly N+1. On a load error, `toIssue` returns an empty `&api.Issue{}`.

**For wisp.** The slots only work because the model holding them is the higher one. wisp's row needs status and agent data on a task, and both sit above task. A `task.Task` with a `Statuses` field would have to import `status`, which reverses the layers. What does carry over: batch reads that return maps (`GetUsersMapByIDs`), a separate convert step that builds the output type, and "loaded" flags, so a field that wasn't loaded reads as unknown, not as zero.

## 3. Registries and extension points

The question here is whether a higher package can add a column or field to a lower type without the lower type importing it. Go has several well-known registries.

**Standard library.** [`database/sql.Register`](https://github.com/golang/go/blob/go1.27.3/src/database/sql/sql.go#L54-L65) puts a driver in a package-level map and panics on a duplicate name. [`image.RegisterFormat`](https://github.com/golang/go/blob/go1.27.3/src/image/format.go#L37-L42) appends a decoder, and `image/png` calls it from [`init`](https://github.com/golang/go/blob/go1.27.3/src/image/png/reader.go#L1052-L1054), so a blank import `_ "image/png"` is what turns PNG support on. prometheus's [`Registerer`](https://github.com/prometheus/client_golang/blob/ed651d34a6b2756e42804df42e3d42cb94ee3b14/prometheus/registry.go#L156) takes any [`Collector`](https://github.com/prometheus/client_golang/blob/ed651d34a6b2756e42804df42e3d42cb94ee3b14/prometheus/collector.go#L27), and `Gather` asks every collector for its metrics. In all three, the lower package defines an interface or a function type. Higher packages supply implementations, and the lower package calls them through the registry. That is exactly the direction a field resolver needs.

**kubernetes table printers.** This is the one real case of rows built through a registry. [`PrintHandler.TableHandler(columns, printFunc)`](https://github.com/kubernetes/kubernetes/blob/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210/pkg/printers/tablegenerator.go#L41-L43) registers a print function for one Go type. [`TableHandler`](https://github.com/kubernetes/kubernetes/blob/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210/pkg/printers/tablegenerator.go#L125-L153) checks the function's signature with reflection, keys it by the type of its first argument, and rejects a second handler for the same type. [`GenerateTable`](https://github.com/kubernetes/kubernetes/blob/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210/pkg/printers/tablegenerator.go#L78-L84) looks up the object's type and calls the handler through `reflect.Value.Call`. The API server exposes this through [`rest.TableConvertor`](https://github.com/kubernetes/kubernetes/blob/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210/staging/src/k8s.io/apiserver/pkg/registry/rest/rest.go#L164-L166), and each resource's storage plugs a generator into it ([pod storage, line 96](https://github.com/kubernetes/kubernetes/blob/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210/pkg/registry/core/pod/storage/storage.go#L96)).

Two details matter for wisp:

- **Registrations are central, not spread out.** Every built-in handler is registered in one function, [`AddHandlers`](https://github.com/kubernetes/kubernetes/blob/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210/pkg/printers/internalversion/printers.go#L604-L607), in a 3,800-line file that imports every API group from `admissionregistration` to `storage` ([lines 61-80](https://github.com/kubernetes/kubernetes/blob/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210/pkg/printers/internalversion/printers.go#L61-L80)). The registry keeps the generic table code apart from the types. In practice it does not let each domain contribute its own columns. One handler per type, enforced at registration, rules out "several packages add columns to the same type".
- **The derived display fields live in the printer.** [`printPod`](https://github.com/kubernetes/kubernetes/blob/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210/pkg/printers/internalversion/printers.go#L959-L978) works out the STATUS column's reason from the phase, conditions and container states. kubernetes moved this to the server so that every client shows the same thing. [KEP-2334](https://github.com/kubernetes/enhancements/blob/880183cf97e9b175f6c22e454085a88c54959165/keps/sig-api-machinery/2334-graduate-server-side-get-and-partial-objects-to-GA/README.md#L23-L27) says server-side printing is "in wide use as part of `kubectl` and other web interfaces", and that going GA would let them "remove the legacy printers". That is wisp's problem at a larger scale: one table definition instead of one per client.

**docker CLI: a row type whose methods are the columns.** Docker reaches the same "one definition, many outputs" result without a registry. [`ContainerContext`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/formatter/container.go#L95-L106) wraps one `container.Summary` and has one method per column (`ID`, `Names`, `RunningFor`, `Ports`, `Status`, `Size`, …). The same methods feed the default table format ([line 23](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/formatter/container.go#L23), a Go template), user `--format` templates, and JSON. [`MarshalJSON`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/formatter/reflect.go#L16-L70) calls every exported method that takes no arguments and returns one value, and uses its name as the key. Docker also has a small version of "the UI declares what it needs". Before listing, [`list.go`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/container/list.go#L90-L111) runs the user's template once against an empty context. The [`Size` method](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/formatter/container.go#L275-L282) records that it was called in `FieldsUsed`, and if it was, the CLI asks the daemon for sizes, which are slow to compute.

**gh CLI: field lists.** `gh` declares which fields each command can export ([`AddJSONFlags`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmdutil/json_flags.go#L26-L33)), and each type returns only the requested ones ([`PullRequest.ExportData(fields)`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/api/export_pr.go#L123)). The field list mostly decides what gh asks GitHub's GraphQL API for, so this is GraphQL underneath.

**For wisp.** A registry such as `task.RegisterField("status", func([]task.ID) map[task.ID]any)` would let `status` add to the task row without `task` importing `status`. The costs:

- the values come back as `any`, so the picker's sort and colours lose type checking;
- registration happens in `init` or at wiring time, so "which fields exist" is only known at run time;
- ordering and sorting need the status values typed anyway.

wisp has five domains, all known at compile time, and no plug-ins. kubernetes has hundreds of types, and it still registers them all in one place. The registry solves a problem wisp doesn't have. Docker's lesson is the one to take: one row type, with each column computed once, feeding text, template and JSON output.

## 4. Composition patterns, from their authors

**API composition** (Chris Richardson, [microservices.io](https://microservices.io/patterns/data/api-composition.html)). A query is answered by "an API Composer, which invoking the services that own the data and performs an in-memory join of the results". Each owner keeps its data and its API, and only the composer knows the combined shape. Richardson lists one drawback: "Some queries would result in inefficient, in-memory joins of large datasets." *Fits* when owners must stay separate and the joined set is small. *Costs* a central composer that changes whenever a field is added. For wisp it joins about 20 tasks and 40 agents in memory, which costs nothing.

**Backend for frontend** (Sam Newman, [samnewman.io](https://samnewman.io/patterns/architectural/bff/); Phil Calçado, [2015](https://philcalcado.com/2015/09/18/the_back_end_for_front_end_pattern_bff.html)). An API composer built for one user interface and owned with it. Newman: "one experience, one BFF". At SoundCloud, Calçado says, the BFF ended up holding "much of the Presentation Model". He also records the cost: "a lot of duplicated code across all BFFs fetching and merging data". He read that duplication as a missing domain concept and moved it into a shared `UserProfileService`. Newman warns against the opposite extreme, a general-purpose aggregating API, which "has proven time and again to lead to highly bloated code". *Fits* when UIs differ a lot. *Costs* duplicated composition. wisp's three UIs show the same row in different layouts. That is the case where Calçado pulled the shared part down into one place, and the per-UI part is only formatting.

**CQRS and read models** (Fowler, [2011](https://martinfowler.com/bliki/CQRS.html); Richardson, [microservices.io](https://microservices.io/patterns/data/cqrs.html); Greg Young, [CQRS Documents](https://cqrs.wordpress.com/wp-content/uploads/2010/11/cqrs_documents.pdf)). Use a different model to read than to write. Richardson's version is "a view database, which is a read-only 'replica' that is designed specifically to support that query", with the drawbacks "Increased complexity", "Potential code duplication" and "Replication lag/eventually consistent views". Fowler: "for most systems CQRS adds risky complexity" and it "should only be used on specific portions of a system". Young's "Query Side" goes further: "The domain has been bypassed. There is now a new concept called a 'Thin Read Layer'. This layer reads directly from the database and projects DTOs." He lists "Loading of multiple aggregate roots to build a DTO" as a smell the thin read layer removes. *Fits* when reads and writes have very different shapes or loads. *Costs* a second model to keep in step. For wisp, bypassing the domain is the opposite of the goal: derived fields would be recomputed in the read layer. That is how `list` and the picker came to disagree about dormant.

**Reference by identity** (Vaughn Vernon, [Effective Aggregate Design, Part II](https://www.dddcommunity.org/wp-content/uploads/files/pdf_articles/Vernon_2011_2.pdf)). Aggregates point to each other by ID, not by object reference. Vernon names the cost for UIs directly: "Limiting a model to using reference only by identity could make it more difficult to serve clients that assemble and render user interface views. You may have to use multiple repositories in a single use case to populate views. If query overhead causes performance issues, it may be worth considering the use of CQRS." So the DDD answer is to use several repositories first, and CQRS only if that is slow. A composer calling several domains' batch reads is the first half of that.

**What the Go examples do.**

- **wild-workouts** has a query side, but no separate store or projection. [`TrainingsForUserReadModel`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/app/query/trainings_for_user.go#L37-L39) returns a flat [`query.Training`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/app/query/types.go). The adapter builds it by loading the domain object and calling its methods, including the derived field: [`CanBeCancelled: tr.CanBeCanceledForFree()`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/adapters/trainings_firestore_repository.go#L249-L256). The rule stays in the domain ([`cancel.go` L12](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/domain/training/cancel.go#L12)), and the read path only calls it. For data owned by another service (the user's name), wild-workouts copies it into the training when the training is created ([`NewTraining`](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example/blob/8ecfcdf05b1462c4757bd2dcac9086c78e9f7791/internal/trainings/domain/training/training.go#L25-L42)), so the read never crosses services.
- **wtf** loads related aggregates inside its SQLite package. [`FindDials`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/sqlite/dial.go#L52-L73) loads the dials, then calls [`attachDialAssociations`](https://github.com/benbjohnson/wtf/blob/05bc90c940d5f9e2490fc93cf467d9e8aa48ad63/sqlite/dial.go#L667-L673) once per dial to fetch its owner, with the comment "This should be batched up if using a remote database server." On local SQLite, Johnson accepts N+1 on purpose. SQLite's own page agrees: "with SQLite, 200 or more SQL statement per webpage is not a problem", because "Queries do not involve message round-trips, only a function call" ([np1queryprob](https://www.sqlite.org/np1queryprob.html)).

**mattermost: the app layer fills a lower model's slots.** [`PreparePostListForClient`](https://github.com/mattermost/mattermost/blob/fbc2e25ab9f592a0ffebde24069277434168ac3a/server/channels/app/post_metadata.go#L133-L180) copies each post and fills `post.Metadata`: emojis and reactions per post, files, and then priority and acknowledgements for the whole list in one call each (`GetPriorityForPostList`, `GetAcknowledgementsForPostList`). [`PostMetadata`](https://github.com/mattermost/mattermost/blob/fbc2e25ab9f592a0ffebde24069277434168ac3a/server/public/model/post_metadata.go#L11-L51) lives in the shared `model` package and has a field for every enrichment. The app layer is the composer, and the shared `model` package is the price: one package at the bottom that knows every shape. (The companion note covers why that works for mattermost, whose `model` is its public API.)

## 5. SQL views and joins

**What it would look like.** One query, or a `CREATE VIEW task_rows`, joining `tasks`, `worktrees`, `agents` and the status tables. One round trip gives one row per task and agent.

**Does it break ownership?** It ties the query to every joined domain's schema. Renaming a column in `status` then breaks a query in another package, and the compiler can't see it. gitea accepts this inside one model layer (`LoadProjects` joins `project` directly). Greg Young's thin read layer accepts it on purpose: "it is not necessarily a bad thing to be tied to a database vendor from the read layer". Neither has a downward layer rule like wisp's. A SQL view is worse than a query in Go, because it lives in the schema and no package owns it.

**Why it can't be wisp's main answer anyway.** The row's derived fields depend on things SQL can't see:

- dormant needs whether the tmux session is running and each worktree's last commit;
- setup state needs files on disk (staleness) and a tmux window check.

The SQL part of the row is the cheap part. A join would save a few in-process function calls, and the domain map's [I/O matrix](2026-12-09-wisp-domain-map.md) shows the real costs are `tmux list-windows` and `git log`.

**Where SQL joins are fine.** Inside one domain. `task` owns tasks, worktrees, numbers and setup state, so one query joining tasks and worktrees is that domain's business. Across domains, go through the owner's batch read.

## 6. Struct embedding

**What it is.** `type AgentItem struct { agent.Agent; Status status.Current }` declares a struct whose fields include all of `agent.Agent`'s fields and methods, *promoted* to the outer type ([Go spec, Struct types](https://github.com/golang/go/blob/go1.27.3/doc/go_spec.html#L1114-L1145)). It is a compact way to say "an agent plus its status" without copying fields.

**Idiomatic uses.** Adding behaviour around a type (crush's test fakes embed an interface, see the companion note), grouping fields, and small view structs used inside one package.

**Pitfalls, checked by running a program in the scratchpad.**

1. **Name collisions disappear without an error.** If `agent.Agent` and `status.Current` both have a `Name` field, `row.Name` is a compile error. That one is fine. But `encoding/json` resolves the same clash by dropping both: "Otherwise there are multiple fields, and all are ignored; no error occurs" ([encode.go L157-L176](https://github.com/golang/go/blob/go1.27.3/src/encoding/json/encode.go#L157-L176)). The test struct `struct{ Agent; Status }`, where both had `Name`, encoded as `{"ID":"a1","At":"…"}`, with no `Name` at all. A field added to a lower domain later can silently remove a key from wisp's `--json` output.
2. **An embedded `MarshalJSON` takes over.** Methods are promoted too. Embedding a type that implements `json.Marshaler` (here `time.Time`) makes the outer struct implement it as well. `struct{ time.Time; Label string }` encoded as `"2026-01-02T00:00:00Z"`, and `Label` was lost. The same goes for `String()` with `fmt`.
3. **The row's shape follows the domain's shape.** Every exported field of `agent.Agent` becomes part of the row and of the JSON, including fields added later for other reasons. That is the opposite of a fragment that names only what it needs.

**For wisp.** Don't embed domain types in the exported row, or in anything that becomes JSON. Copy the fields the row needs into named fields with JSON tags. Embedding is fine for private helper structs inside the composer.

## Evaluation for wisp

Today's facts, from wisp at `75b91fa`:

- `task.Dormant(now, after, live, activity, lastCommit)` is already a pure function in `task` (task/task.go:277). Its inputs come from three places: `live` from tmux (the session domain), `activity` from `worktrees.last_activity_at` (stamped by status changes and focus), and `lastCommit` from git. `list` passes a zero `lastCommit` (command/list.go:111), and the picker passes the real one (pick/data.go:114). The rule has one owner. The inputs don't.
- The urgency order exists twice: `status.rank` (status/status.go:106) and a copy in `pick/data.go:150`.
- `pick.Load` does its own SQL, one tmux call, and a cached `git log` per worktree. Setup badges have their own 3-second cache.

So the danger is less "the rule lives in two places" than "each app gathers the rule's inputs differently". Any option that lets an app skip an input (docker's `FieldsUsed`, gitea's selective `Load*`) has to make a skipped input show as "unknown", not as zero.

Performance budget: one refresh per second over about 20 tasks and 40 agents. Per the SQLite page, even 100 small queries is fine. The budget goes on one `tmux list-windows` and the `git log` calls, which need a cache whatever pattern is chosen.

| | Ad hoc per app (today) | Batched loader library | gitea-style slots on `task` | Registry of field providers | **Composer + domain batch reads** | CQRS projection table | Cross-domain SQL view | Embedded row type |
|---|---|---|---|---|---|---|---|---|
| One place computes dormant and gathers its inputs | No: three loaders, different inputs | Only if every app shares the resolvers | Rule yes; inputs come from above `task`, so no | Yes, inside the provider | **Yes: rule in `task`, inputs gathered once in the composer** | Yes, at write time, but tmux and git aren't events | No: SQL can't see tmux or git | Doesn't address it |
| Imports point downward | Yes, but `command` imports `pick` for git helpers | Yes | **No**: `task` would import `status` | Yes | **Yes**: composer in `orchestration` imports the domains | Yes | Hidden: the SQL ties packages together outside the compiler | Yes |
| Testability | Poor: I/O mixed into loaders | Needs goroutines and timing in tests | Needs a DB per test | Untyped values | **Pure `Assemble` table tests, plus one SQLite test per batch read** | Needs event replay | Needs a DB | Same as the choice it's used in |
| Amount of code | Three copies | Library + resolvers + wiring | Medium | Registry + providers + casts | **One composer, one batch read per domain** | Table, writers on every event, rebuild | One query, small | Small, but brittle |
| Performance at 20 tasks / 40 agents | Fine | 16 ms sleep per batch wave; worse if sequential | Fine | Fine | **Fine: about 5 SQLite queries + 1 tmux + cached git** | Fastest reads, slower writes | Fine | n/a |
| Serves 3 UIs + JSON | Each builds its own | Only with a resolver layer that acts like GraphQL | Partly | Yes, but untyped | **Yes: one `Item` with JSON tags** | Yes | Partly: derived fields still in Go | JSON pitfalls |
| Real Go users | wisp | gqlgen apps | gitea | kubernetes (centralized), stdlib | gitea `convert`, mattermost app, docker formatter, k8s server-side Table | none found in Go examples read | gitea (inside models) | common inside packages |

## Recommendation

**Use API composition in one process.** Put a composer in `orchestration` that is the only builder of the task row. Feed it from batch reads that each domain owns, and keep each derived rule as a pure function in its owning domain. All three apps, and any future JSON view, consume the same `orchestration.Item`.

The rules that make it work:

1. **Each domain offers batch reads keyed by lower IDs, returning maps.** `agent.ForTasks(ctx, []task.ID) (map[task.ID][]agent.Agent, error)`, and `status.ForAgents(ctx, []agent.ID)`. This is the useful half of DataLoader and of gitea's `GetUsersMapByIDs`, without the timing window. A higher domain extends a lower one by offering a read keyed by the lower one's ID. That is the Go form of a field resolver: `status.ForAgents` is "the status field on Agent", owned by `status`. It imports `agent` and nothing imports it back.
2. **Derived rules are pure functions in the owning domain, and they take every input as an argument.** `task.Dormant` keeps its home, because the glossary defines dormant on a workspace. It takes `live` as an argument, because liveness belongs to the session domain above it, and a lower package gets higher facts passed in as values. `task.Archived(worktrees)` becomes the one archived rule. `status.Rank`, `status.Less` and `status.MostUrgent` are exported, and the copy in `pick` is deleted. This is what wild-workouts does with `CanBeCanceledForFree`.
3. **The composer is split into I/O and assembly.** `Reader.load` makes the batch calls, one tmux call and the cached git calls, and returns plain `Facts`. `Assemble(Facts, now)` is pure: it calls the domain rules and builds `[]Item`. Most tests are table tests on `Assemble`. Each domain's batch read gets one test against SQLite in a temp folder.
4. **One row type, named fields, JSON tags, no embedding.** It carries the derived values, not the inputs. Apps format it and don't recompute anything. The picker renders it, `list` prints it or encodes it, `info` shows one. A phone or web view encodes the same struct. This is docker's `ContainerContext` lesson and kubernetes's server-side Table lesson in wisp's size.
5. **No partial loads that change a derived field.** If `list` wants to skip `git log` for speed, it gets the composer's commit cache, not a zero time. If an input really is missing, the field reads as unknown (`*bool` or a three-state value), not as false.
6. **Keep SQL joins inside one domain.** `task` can join tasks and worktrees. Nothing joins across domain tables.

Not recommended for now:

- a batched loader library, which adds a 16 ms wait for no gain without concurrent resolvers;
- a registry, which gives untyped fields for a fixed set of five domains;
- a projection table, which adds staleness and has no events for tmux or git;
- cross-domain SQL views;
- embedded domain types in the row.

If wisp later serves the phone view from a long-running process, the composer is already the API for it. Wrap `Reader.Items` in an HTTP handler, and add a cache in front of it if the refresh rate calls for one.

**Main trade-off.** The composer knows every domain's read shape. Adding "PR state" to the row means a batch read in its owning domain plus a few lines in `Assemble`, where GraphQL would let the domain add the field alone. kubernetes accepts the same trade in `printers/internalversion`. In return, wisp gets one place where the row is defined, a type checker on every field, and no way for two apps to gather dormant's inputs differently.

### Sketch

Signatures only. Package names follow the layer plan: `repo` < `task` < `session` < `agent` < `status` < `orchestration` < apps.

```go
// package task — owns tasks, worktrees, numbers, setup, and the rules
// for archived and dormant.
package task

type ID int64

type Task struct {
	ID      ID
	Name    string
	About   string // the outcome line
	Number  int
	Created time.Time
}

type Worktree struct {
	Repo         repo.Name
	Path         string
	Archived     bool
	Gone         bool
	LastActivity time.Time // stamped by status changes and focus
}

type SetupState int // ok, running, failed, stale

type Filter struct{ IncludeArchived bool }

// Batch reads. Tasks and worktrees may be one join: same domain.
func (s *Service) List(ctx context.Context, f Filter) ([]Task, error)
func (s *Service) Worktrees(ctx context.Context, ids []ID) (map[ID][]Worktree, error)
func (s *Service) Setup(ctx context.Context, ids []ID) (map[ID]map[repo.Name]SetupState, error)

// CommitTimes is the git port; the adapter caches for a few minutes.
type CommitTimes interface {
	LastCommit(path string) time.Time
}

// Rules. Pure. Every input is an argument.
func Archived(ws []Worktree) bool // every worktree archived

const DormantAfter = 30 * 24 * time.Hour

func Dormant(now time.Time, after time.Duration, live bool, activity, lastCommit time.Time) bool
```

```go
// package session — tmux sessions, panes, snapshots.
package session

// Live reports which tasks have a running session. One tmux list-windows.
func (s *Service) Live(ctx context.Context) (map[task.ID]bool, error)
```

```go
// package agent — agents and their conversations.
package agent

type ID string

type Agent struct {
	ID           ID
	Task         task.ID
	PaneID       string
	Conversation string // the conversation's name
}

func (s *Service) ForTasks(ctx context.Context, ids []task.ID) (map[task.ID][]Agent, error)
```

```go
// package status — status keyed to agent, history, notifications,
// and the urgency order.
package status

type Status int // NeedsYou, Done, Working, Idle, None

type Current struct {
	Status Status
	Since  time.Time
}

func (s *Service) ForAgents(ctx context.Context, ids []agent.ID) (map[agent.ID]Current, error)

func Rank(s Status) int              // the one urgency order
func Less(a, b Current) bool         // most urgent first; ties by Since
func MostUrgent(ss ...Status) Status // a session's status
```

```go
// package orchestration — cross-domain flows, including the one
// cross-domain read: the task row.
package orchestration

// Item is one task as every UI sees it. Derived values only; apps format,
// they don't recompute. Explicit JSON tags; no embedded domain types.
type Item struct {
	Name      string         `json:"name"`
	About     string         `json:"about"`
	Live      bool           `json:"live"`
	Archived  bool           `json:"archived"`
	Dormant   bool           `json:"dormant"`
	Status    status.Status  `json:"status"` // status.MostUrgent of Agents
	Active    time.Time      `json:"active"`
	Worktrees []WorktreeItem `json:"worktrees"`
	Agents    []AgentItem    `json:"agents"` // sorted by status.Less
}

type WorktreeItem struct {
	Repo  string          `json:"repo"`
	Path  string          `json:"path"`
	Setup task.SetupState `json:"setup"`
	Gone  bool            `json:"gone"`
}

type AgentItem struct {
	Conversation string        `json:"conversation"`
	Status       status.Status `json:"status"`
	Since        time.Time     `json:"since"`
}

// Facts is everything Assemble needs, loaded once.
type Facts struct {
	Tasks     []task.Task
	Worktrees map[task.ID][]task.Worktree
	Setup     map[task.ID]map[repo.Name]task.SetupState
	Live      map[task.ID]bool
	Commits   map[string]time.Time // by worktree path
	Agents    map[task.ID][]agent.Agent
	Statuses  map[agent.ID]status.Current
}

type Reader struct { /* *task.Service, *session.Service, *agent.Service,
	*status.Service, task.CommitTimes, now func() time.Time */ }

func NewReader(t *task.Service, s *session.Service, a *agent.Service,
	st *status.Service, c task.CommitTimes, now func() time.Time) *Reader

func (r *Reader) Items(ctx context.Context, f task.Filter) ([]Item, error) // picker, list
func (r *Reader) Item(ctx context.Context, name string) (Item, error)      // info

func (r *Reader) load(ctx context.Context, f task.Filter) (Facts, error) // I/O only

// Assemble is pure: calls task.Archived, task.Dormant, status.MostUrgent,
// status.Less; builds and sorts the items.
func Assemble(f Facts, now time.Time) []Item
```

```go
// apps — consume Item, never domain packages, for reads.
package picker

type Source interface {
	Items(ctx context.Context, f task.Filter) ([]orchestration.Item, error)
}

// package cli
func runList(ctx context.Context, r *orchestration.Reader, w io.Writer, asJSON bool) error
func runInfo(ctx context.Context, r *orchestration.Reader, w io.Writer, name string) error
```

How the picker row is built, each second:

1. The picker's `tea.Cmd` calls `Source.Items`.
2. `Reader.load` makes five SQLite batch reads (`task.List`, `Worktrees`, `Setup`, `agent.ForTasks`, `status.ForAgents`), one `session.Live`, and `CommitTimes.LastCommit` per worktree of a task that isn't live. The commit lookups are cached.
3. `Assemble` sets `Dormant` from `task.Dormant(now, task.DormantAfter, live, activity, commit)`, `Archived` from `task.Archived`, sorts each task's agents with `status.Less`, and sets `Status` from `status.MostUrgent`.
4. The picker renders `[]Item`. `wisp list --json` encodes the same slice.

Where the rules live: dormant and archived in `task`, ranking in `status`, conversation names in `agent`. Gathering their inputs happens once, in `orchestration`.

## Open questions

- **Does the row belong in `orchestration` or in its own package at that level?** `orchestration` is described as "cross-domain flows". If its write flows (remove, restore) grow large, moving the read into a sibling package keeps reads and writes apart, as wild-workouts does with `app/query`. The imports don't change either way.
- **Should `Dormant` move up to `session`?** It needs liveness, which `session` owns. Keeping it in `task` with `live` as an argument matches the glossary, which defines dormant on a workspace. Moving it would let it read liveness itself. Either works if only `Assemble` and `prune` call it.
- **Does `prune` use `Items` or its own path?** It passes its own age (`--older-than`) to `task.Dormant`. It can keep its own path as long as it uses the same rule and the same commit source.
