# How large Go CLIs are layered, and what that means for wisp

Date: 2026-12-09. Read the source of six Go CLIs at the commits linked below, and the `wisp` CLI at `~/.wisp/tasks/wisp/ws`.

## Question

How are large, well-tested open-source Go CLIs layered? Is there a clean structure built on dependency injection behind them, and would it fit wisp?

Here "dependency injection" means a command is handed what it needs (streams, clients, config) instead of reaching for it itself (`os.Stdout`, `os.Getenv`, opening a file).

## Method

Shallow clones of each repo, read as data and never built or run. Every link is pinned to the commit read:

| Project | Commit |
|---|---|
| cli/cli (GitHub CLI, `gh`) | [`ba1007a`](https://github.com/cli/cli/tree/ba1007a6a81227d9f4b7980fa89f5978ee1e9414) |
| kubernetes/kubectl | [`9c3ad25`](https://github.com/kubernetes/kubectl/tree/9c3ad25b9bb3fd8dd67b5a53640e513264efd660) |
| docker/cli | [`5e7b585`](https://github.com/docker/cli/tree/5e7b585d539ef4051491c48628f5f02a659209b5) |
| hashicorp/terraform | [`ff79b3b`](https://github.com/hashicorp/terraform/tree/ff79b3b490ca06ec4acc0003212f46a0e89c9008) |
| goreleaser/goreleaser | [`ec54e07`](https://github.com/goreleaser/goreleaser/tree/ec54e07d5b17cba651e9799d9f150609885d47ca) |
| gohugoio/hugo | [`1a97294`](https://github.com/gohugoio/hugo/tree/1a97294e017f0924cd2e31b66d9bd7d78e4e4edd) |

Also read: the kubectl conventions doc in kubernetes/community, two docker/cli pull requests and one terraform issue. For wisp, read `main.go`, the `command` package, several domain packages, and ran `go list` for the import graph. Nothing in wisp was changed.

## Answer

**The belief is half right.** There is a common shape, but it's smaller and messier than "a clean DI structure".

What is common:

- `main` builds the real things once: the I/O streams, a config loader, and functions that make API clients. It puts them in one value and passes that value to every command's constructor. gh and kubectl call this value the **Factory**. Docker calls it `command.Cli`, terraform `command.Meta`, goreleaser `context.Context`.
- Output goes through a small struct holding stdin, stdout and stderr, never straight to `os.Stdout`. Tests swap in buffers.
- In gh and kubectl, each command has an **Options struct** holding its parsed flags and only the dependencies it uses. The cobra code fills it in, then calls a run function that takes only the Options. Tests call the run function directly with fakes.

What isn't true:

- **No DI framework.** None of the six imports google/wire, uber-go/fx or dig. wire shows up in hugo's and goreleaser's `go.mod` only as an indirect dependency (both use gocloud.dev, which uses wire). Every project wires its dependencies by hand in one constructor.
- **The layers aren't clean.** In gh and docker, the business logic lives in the command's run function, next to the flag parsing. A separate domain layer exists only where the product has a large engine: terraform's core and backends, kubectl's `pkg/drain`, goreleaser's pipes, hugo's site builder.
- **Every project keeps globals as test seams.** Examples: a package variable in gh that tests replace to stub `exec.Command`, a swappable exit handler in kubectl, a `Ui` global and a test-only field in terraform, and a global logger in goreleaser.
- **The shared value grows, and projects later trim it.** Docker deprecated methods on `command.Cli` because they pulled extra packages into every plugin. kubectl's guide now says to take the narrowest interface. Terraform has carried two output systems side by side for years and has an open issue to finish moving to one. A gh comment says one of its injected functions "is indirection" in practice.

**Why they inject:** their main dependency is a remote API (GitHub, the Kubernetes API server, the Docker daemon) that a unit test can't run. Fakes stand in for the network. Where the dependency is local, such as git or files, goreleaser and terraform run it for real in a temporary folder. Hugo tests most commands with script files instead.

**For wisp:** its dependencies are local: tmux, git, a SQLite file, and environment variables. Its tests already isolate all four through environment variables, with a fake HOME, its own state folder and a private tmux server. That is the goreleaser and terraform approach, and it fits. A Factory would mostly add indirection. Two smaller pieces of the gh pattern would pay off, and wisp already uses both in places: a run function that writes to an `io.Writer` and returns an error, and exiting only at the very top. See [What this means for wisp](#what-this-means-for-wisp).

## GitHub CLI (cli/cli)

**Layers.** [`cmd/gh/main.go`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/cmd/gh/main.go) calls `ghcmd.Main`. That builds the I/O streams with [`iostreams.System()`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/internal/ghcmd/cmd.go#L67) and the Factory with [`factory.New(...)`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/internal/ghcmd/cmd.go#L143), then [`root.NewCmdRoot`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmd/root/root.go#L65). Commands live at `pkg/cmd/<command>/<subcommand>/`. The infrastructure packages are `api/` (GitHub HTTP), `git/` and `pkg/iostreams`. The [project layout doc](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/docs/project-layout.md#L11-L16) marks `context/`, `test/` and `utils/` as deprecated. The same doc [says](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/docs/project-layout.md#L66-L69) logic for one command stays in that command's package, not in `api` or `utils`. No checked file in `api/` or `git/` imports `pkg/cmd`.

**How dependencies arrive.** [`cmdutil.Factory`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmdutil/factory.go#L17-L52) is a plain struct. Some fields are values (`IOStreams`, `GitClient`, `Prompter`). Most are functions that make a dependency when called: `HttpClient func() (*http.Client, error)`, `BaseRepo`, `Config`, `Remotes`. So the expensive parts are lazy. [`factory.New`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmd/factory/default.go#L29-L56) wires them by hand, with comments on the order ("Depends on Config, and GitClient").

Each command copies what it uses into its own Options struct. [`CloseOptions`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmd/issue/close/close.go#L18-L27) holds `HttpClient`, `IO`, `BaseRepo` and the flags. [`NewCmdClose(f, runF)`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmd/issue/close/close.go#L29) takes the Factory and a `runF`: a function tests pass to receive the filled-in Options instead of running the command. In production `runF` is nil, and [`RunE` calls `closeRun(opts)`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmd/issue/close/close.go#L77-L80). The [command development guide](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/docs/command-development.md#L14-L22) makes this the rule: "Options hold flags and dependencies", and the "Run function owns business logic".

**I/O.** [`IOStreams`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/iostreams/iostreams.go#L52) holds `In`, `Out` and `ErrOut`. It also answers TTY questions (`IsStdoutTTY`, `CanPrompt`) and handles color, the pager and the progress spinner. [`iostreams.Test()`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/iostreams/iostreams.go#L586-L605) returns one backed by buffers, with every TTY flag off.

**Tests.** Each command has two kinds of test. [`TestNewCmdClose`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmd/issue/close/close_test.go#L18) parses flags through `runF` and checks the Options it receives. [`TestCloseRun`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmd/issue/close/close_test.go#L113) registers expected GraphQL calls on an `httpmock.Registry`. It [sets `opts.HttpClient` to a client using that registry, sets `opts.IO` from `iostreams.Test()`, calls `closeRun(opts)`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmd/issue/close/close_test.go#L373-L398), and compares stderr exactly. The [testing guide](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/docs/testing.md#L43-L58) lists which seam to use for which change. Separate [acceptance tests](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/acceptance/acceptance_test.go#L227) run script files against a real GitHub host and need explicit credentials.

Shelling out to git isn't injected. Tests replace a package variable, [`run.PrepareCmd`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/internal/run/run.go#L22-L26), through [`run.Stub()`](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/internal/run/stub.go#L22).

**Thin command layer?** No. `closeRun` holds the command's logic: validation, lookups and the mutation. The cobra part is thin; the command package is not.

**Regrets.** A comment on `Factory.Config` says ["It would be nice if Config were just loaded once at startup"](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmdutil/factory.go#L31-L37). It was made lazy so `gh version` works without a config, but the root command loads it anyway. The `BaseRepoFunc` comment says that although it ["looks like the function might be configurable, in practice ... the injection is indirection"](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/pkg/cmd/factory/default.go#L59-L61). The guide warns that copying `f.BaseRepo` too early [skips the `-R` override](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/docs/command-development.md#L30-L33). That is a bug class created by the lazy functions themselves.

## kubectl (kubernetes/kubectl)

**Layers.** [`NewDefaultKubectlCommand`](https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/cmd/cmd.go#L97) builds `IOStreams{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr}`. The Factory is built [in one place](https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/cmd/cmd.go#L238). Commands live in `pkg/cmd/<name>`. Reusable logic lives beside them in library packages, such as [`pkg/drain.Helper`](https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/drain/drain.go#L52), which [the drain command wraps](https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/cmd/drain/drain.go#L155). Most of the infrastructure is in k8s.io/client-go and k8s.io/cli-runtime.

**How dependencies arrive.** [`cmdutil.Factory`](https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/cmd/util/factory.go#L41-L72) is an interface. Its methods make clients when called: `DynamicClient()`, `KubernetesClientSet()`, `NewBuilder()`. For example, [`KubernetesClientSet` builds a new client from the REST config](https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/cmd/util/factory_client_access.go#L84-L90). Unlike gh's Factory, it doesn't carry the streams. Those are passed as a second argument: `NewCmdScale(f cmdutil.Factory, ioStreams genericiooptions.IOStreams)`. The [conventions doc](https://github.com/kubernetes/community/blob/3bde43b1f9507347b8506588d90a3ca5eb40164a/contributors/devel/sig-cli/kubectl-conventions.md#L356-L358) says: "Commands should depend on the narrowest interface that works".

**The Options pattern, and its change.** Most commands have an Options struct with `Complete` (fill in from flags and the Factory), `Validate` and `Run`. The [conventions doc](https://github.com/kubernetes/community/blob/3bde43b1f9507347b8506588d90a3ca5eb40164a/contributors/devel/sig-cli/kubectl-conventions.md#L493-L497) now calls that the old way, because it "tightly couples commands to the `cobra` library". New commands add a separate Flags struct whose [`ToOptions` turns flags into Options](https://github.com/kubernetes/community/blob/3bde43b1f9507347b8506588d90a3ca5eb40164a/contributors/devel/sig-cli/kubectl-conventions.md#L368-L391). [`scale`](https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/cmd/scale/scale.go#L191-L207) has moved. At this commit, 17 command files have a `ToOptions` and 59 still have `Complete`.

**I/O.** [`genericiooptions.IOStreams`](https://github.com/kubernetes/cli-runtime/blob/8c79e18f7e29f97e41876b7a1db55e9527a689f1/pkg/genericiooptions/io_options.go#L26-L46) is just `In`, `Out` and `ErrOut`, plus `NewTestIOStreams()`. TTY and color are handled elsewhere, per command. The doc says ["Commands never write to `os.Stdout`/`os.Stderr` directly"](https://github.com/kubernetes/community/blob/3bde43b1f9507347b8506588d90a3ca5eb40164a/contributors/devel/sig-cli/kubectl-conventions.md#L366-L367).

**Tests.** [`TestAnnotateResourceVersion`](https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/cmd/annotate/annotate_test.go#L603-L666) builds a [`cmdtesting.TestFactory`](https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/cmd/testing/fake.go#L408-L427) whose REST client is a fake HTTP round-tripper. It fills `AnnotateOptions` by hand and calls `o.RunAnnotate()` directly.

**Regret: exiting from inside commands.** Commands end with [`cmdutil.CheckErr`](https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/cmd/util/helpers.go#L120), which calls `os.Exit` through a package variable, [`fatalErrHandler`](https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/cmd/util/helpers.go#L77-L90). Tests that go through cobra swap it with `BehaviorOnFatal`, which test files call 56 times. The Complete to `ToOptions` move above is the other refactor.

## Docker CLI (docker/cli)

**Layers.** `cmd/docker` builds the CLI with [`command.NewDockerCli(...)`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cmd/docker/docker.go#L92). Commands live in `cli/command/<area>/`. The real domain is the Docker daemon, in another repo. This CLI is mostly a client: it parses flags, calls the API and formats the result.

**How dependencies arrive.** Every command constructor takes one interface, [`command.Cli`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/cli.go#L42-L54). It offers `Client()`, the streams, the config file, the context store and server info. The concrete [`DockerCli`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/cli.go#L60-L85) creates the API client lazily, with `sync.Once` in [`initialize`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/cli.go#L545). If that fails, [`Client()` prints an error and calls `os.Exit(1)`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/cli.go#L98-L104). Docker has no Options-plus-`runF` pattern. [`newStopCommand(dockerCLI)`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/container/stop.go#L24) fills a private `stopOptions` and calls [`runStop(ctx, dockerCLI, &opts)`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/container/stop.go#L59).

**I/O.** The [`Streams`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/cli.go#L35-L39) interface returns `*streams.In` and `*streams.Out`, which wrap a writer and remember whether it [is a terminal](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/streams/out.go#L45).

**Tests.** [`test.NewFakeCli(apiClient)`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/internal/test/cli.go#L19-L56) implements `command.Cli` with buffers and a fake API client. Each command package has its own `fakeClient` struct of function fields. [`TestStop`](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/container/stop_test.go#L17-L85) builds the cobra command with the FakeCli, sets the args and calls `cmd.Execute()` in-process. So docker tests through cobra, not through the run function. About 90 assertions in `cli/command` compare output with golden files, which are stored copies of the expected output. [TESTING.md](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/TESTING.md#L35-L50) asks for one end-to-end test per command against a real daemon. Everything else is a unit test.

**Regrets.** [PR #1124](https://github.com/docker/cli/pull/1124) (2018) moved commands from the concrete `*DockerCli` to the `command.Cli` interface "to make it even easier to test". [PR #5889](https://github.com/docker/cli/pull/5889) (2025) later deprecated `Cli.ManifestStore` and `Cli.RegistryClient`. Its description says they were shallow wrappers that made "various dependencies becom[e] a dependency of the 'command' package", and so of every CLI plugin. The fix was to build those clients in the packages that need them. A comment on `DockerCli.baseCtx` says it ["may be replaced by explicitly passing a context"](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/cli.go#L79-L81).

## Terraform (hashicorp/terraform)

A different shape. There's no Factory; instead, one large shared struct is embedded in every command.

**Layers.** The root package's [`commands.go`](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/commands.go#L88-L127) fills one [`command.Meta`](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/command/meta.go#L49) value and copies it into each command, for example `&command.ApplyCommand{Meta: meta}`. Each command type [embeds `Meta`](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/command/apply.go#L20-L21). The [architecture doc](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/docs/architecture.md#L23-L45) explains the split: a command parses its input into a `backendrun.Operation`, and a backend and the core in `internal/terraform` carry it out. This is the clearest command-versus-domain boundary of the six. The CLI uses hashicorp/cli, not cobra.

**How dependencies arrive.** `Meta` holds the working directory, the streams, a View and a `cli.Ui` for output, service discovery, the provider source, a browser launcher, the shutdown channel and many flag values. The `meta*.go` files total about 12,500 lines. `Ui` is set in `main` as the [package global `Ui`](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/commands.go#L54). Tests inject through an unexported field on the production struct, [`testingOverrides`](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/command/meta.go#L298-L306), which supplies fake providers and input.

**I/O.** [`terminal.Streams`](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/terminal/streams.go#L38-L42) holds Stdout, Stderr and Stdin, each knowing whether it's a terminal. [`StreamsForTesting`](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/terminal/testing.go#L36) captures them.

**Tests.** [`TestApply`](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/command/apply_test.go#L40-L76) copies a fixture folder into `t.TempDir()`, `chdir`s into it, builds `ApplyCommand{Meta: Meta{testingOverrides: ..., View: view}}` and calls `c.Run(args)` with real arguments. It then reads the real state file from disk. There are no fakes for the filesystem. An e2e layer [builds the binary](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/e2e/e2e.go#L256) and runs it.

**Regrets.** `Meta` holds two output systems. [A comment](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/command/meta.go#L78-L88) says "We are slowly migrating Terraform operations away from using `cli.Ui` and towards using `views.View`". [Issue #37439](https://github.com/hashicorp/terraform/issues/37439), still open, tracks it command by command. It says a command can use "a mixture of the two, due to both being accessible in a command's Meta", and that this "makes it harder to onboard to the codebase". That is the cost of one shared struct that every command reaches into.

## GoReleaser (goreleaser/goreleaser)

A different shape: a fixed list of pipeline steps, each passed one context struct.

**Layers.** [`main`](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/main.go#L22) calls [`cmd.Execute(version, os.Exit, args)`](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/cmd/root.go#L29). The exit function is passed in, so tests can replace it. [`releaseProject`](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/cmd/release.go#L99-L128) loads config, builds a context and [runs each step in the package-level `pipeline.Pipeline` list](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/cmd/release.go#L114). The steps, called pipes, live in `internal/pipe/*` and hold all the domain logic. The command layer is thin.

**How dependencies arrive.** Through one mutable [`context.Context` struct](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/pkg/context/context.go#L80-L115). It embeds Go's `context.Context` and holds the config, env, git info, artifacts, token and flags. It carries data, not services. A pipe builds its own client from it: [`client.New(ctx)`](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/internal/client/client.go#L123) picks GitHub, GitLab or Gitea from `ctx.TokenType`. The seam is a plain function split. The public [`Publish(ctx)`](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/internal/pipe/release/release.go#L101-L107) builds the real client and calls the private [`doPublish(ctx, client)`](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/internal/pipe/release/release.go#L134).

**I/O.** Not abstracted. Output goes through a package-level logger, [caarlos0/log](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/go.mod#L24), called as [`log.Infof(...)`](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/cmd/release.go#L101).

**Tests.** Pipe tests pass a [`client.Mock`](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/internal/pipe/release/release_test.go#L236-L240) to `doPublish`. Command tests run for real: [`setup(t)`](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/cmd/util_test.go#L37-L50) makes a temporary folder with a config, a `main.go`, a git repo and tags. [`TestReleaseAutoSnapshot`](https://github.com/goreleaser/goreleaser/blob/ec54e07d5b17cba651e9799d9f150609885d47ca/cmd/release_test.go#L15-L23) then runs `newReleaseCmd()` with args and checks that `dist/` holds the expected files.

## Hugo (gohugoio/hugo), briefly

Hugo is included for its testing approach. [`rootCommand`](https://github.com/gohugoio/hugo/blob/1a97294e017f0924cd2e31b66d9bd7d78e4e4edd/commands/commandeer.go#L105-L110) holds `StdOut` and `StdErr`, [set to `os.Stdout`](https://github.com/gohugoio/hugo/blob/1a97294e017f0924cd2e31b66d9bd7d78e4e4edd/commands/commandeer.go#L450-L453) or `io.Discard` in `PreRun`. The site builder takes a hand-written dependency struct, [`deps.Deps`](https://github.com/gohugoio/hugo/blob/1a97294e017f0924cd2e31b66d9bd7d78e4e4edd/deps/deps.go#L57), with about two dozen fields (filesystem, logger, config, template store and others). It's a container written by hand, with no framework. Commands are tested mostly by script files: [`TestCommands`](https://github.com/gohugoio/hugo/blob/1a97294e017f0924cd2e31b66d9bd7d78e4e4edd/main_test.go#L43-L48) runs every file in `testscripts/commands`. [`TestMain`](https://github.com/gohugoio/hugo/blob/1a97294e017f0924cd2e31b66d9bd7d78e4e4edd/main_test.go#L73-L77) registers `hugo` as a program the scripts can run, using rogpeppe/go-internal's testscript. A script such as [`hugo__noconfig.txt`](https://github.com/gohugoio/hugo/blob/1a97294e017f0924cd2e31b66d9bd7d78e4e4edd/testscripts/commands/hugo__noconfig.txt) runs `hugo` on files written inline and greps the output. That is black-box testing like wisp's sandbox, without building a separate binary.

## Comparison

| | gh | kubectl | docker | terraform | goreleaser | hugo |
|---|---|---|---|---|---|---|
| How a command gets dependencies | Factory struct → per-command Options | Factory interface + IOStreams → Options | `command.Cli` interface | Embedded `Meta` struct | One context struct; pipes build their own clients | `rootCommand` fields; `deps.Deps` for the builder |
| Lazy? | Yes, function fields | Yes, methods make clients | Yes, `sync.Once` | Mostly set up front | Built inside each pipe | Lazy caches |
| I/O | `IOStreams` with TTY, color, pager | Three plain streams | `Streams` interface, TTY-aware | `terminal.Streams` plus two output systems | Global logger | Two writers on the root command |
| Main command test | Call `xRun(opts)` with httpmock and test streams | Call `o.Run()` with a fake Factory | `cmd.Execute()` with FakeCli; golden files | `Command.Run(args)` on real fixtures in a temp dir | Run the command on a real git repo in a temp dir | Script files |
| Where logic lives | Run function in the command package | Command package plus libraries (`pkg/drain`) | Run function (the domain is the daemon) | Backends and core, not commands | Pipes | `hugolib` |
| Globals used as test seams | `run.PrepareCmd` | `fatalErrHandler` | `Client()` exits | `Ui` global, `testingOverrides` | Logger, pipeline list | — |
| DI framework | None | None | None | None | None (wire indirect) | None (wire indirect) |
| Refactored away from | Lazy Config; deprecated packages | `Complete` tied to cobra | Wide `Cli` interface | `cli.Ui` | — | — |

## What this means for wisp

### How wisp works today

**Entry and dispatch.** `main.go` takes `-v` out of the args and calls `log.Init`. It switches on the first argument and calls one of 30 `command.RunX(args []string)` functions. There's no cobra; flags are parsed by hand with `takeFlag`. No `RunX` returns an error. They stop with `fatal` (`command/helpers.go:9`), which prints, calls the optional `onFatal` hook and calls `os.Exit(1)`. The non-test files of `command/` contain 168 `fatal` or `os.Exit` calls.

**Dependencies are opened per command, and configuration comes from the environment.** There's no Factory or shared struct. Each command opens what it needs:

- the store, with `openStore()` (`command/store.go:19`): 21 call sites. It finds its path from `XDG_STATE_HOME` or `HOME` (`store/store.go:29-39`).
- config, with `loadConfig()` (`command/setup.go:299`): 19 call sites. It reads `~/.config/wisp/config.toml` (`config/config.go:105`).
- tmux, through package functions (`tmux.SessionExists`, `tmux.Output`): 136 calls from `command/`. The private server comes from `WISP_TMUX_SOCKET` (`tmux/tmux.go:60`).
- git, partly through `worktree/` and partly with `exec.Command("git", …)` in `command/`: 13 calls.
- who is acting, from `CLAUDECODE` and `TMUX_PANE` (`command/actor.go:16`, `:28`).

Below `command/`, wisp already passes dependencies as parameters. Domain functions take a `*store.Store` argument. `task.Import` and `task.Adopt` take functions for the checks that touch git, such as `worktreeExists func(string) bool` and `repoOf func(string) string` (`task/import.go:50`, `:145`). That is constructor injection without the name.

**Output.** Most commands write straight to `os.Stdout` (94 `fmt.Print`/`os.Stdout` uses) and `os.Stderr` (63). Six functions take an `io.Writer` or `io.Reader` instead: `hookRouter`, `printTable`, `printCandidates`, `askEach`, `purgeAll` and `applyTitle`.

**Tests.** Of the 200 test functions in `command/`, about 110 build the real binary once (`builtWisp`, `command/sandbox_test.go:38`) and run it in a sandbox (`newSandbox`, `:71`). The sandbox is a fake `HOME`, its own `XDG_STATE_HOME`, a private tmux server through `WISP_TMUX_SOCKET`, and a private git config. `asAgent` (`command/agent_e2e_test.go:18`) runs the binary with `CLAUDECODE=1` and an optional `TMUX_PANE`. These tests check behaviour through the CLI and then read the database or tmux directly. The other ~90 test unexported helpers directly.

The hook router already uses the gh pattern: `RunHookRouter` only calls `os.Exit(hookRouter(args, os.Stdin, os.Stdout, os.Stderr))`, and `hookRouter` takes streams and returns an exit code (`command/hook_router.go:28-52`). `TestARouterErrorLetsTheCallThroughAndIsLogged` (`command/hook_router_test.go:141`) calls it with buffers. It replaces two package function variables, `lookupHookTask` and `hookSettings`, the way gh replaces `run.PrepareCmd`. `wsPaneOf` in `command/actor.go:50` is the same kind of seam. `go test -short ./command/` skips the sandbox tests and passes in about 1.2 s.

**Import graph** (`go list`, wisp packages and third-party only):

```
main      → command, log
command   → claude config event hook log notify pick restore session setup skill status store task taskhook tmux worktree, bubbletea
pick      → status store task tmux worktree, bubbletea lipgloss ansi
task      → event restore store
setup     → hook store task
session   → restore store
event, status → store
claude    → status
store     → modernc.org/sqlite
config    → BurntSushi/toml
hook log notify restore skill taskhook tmux worktree → (no wisp packages)
```

It has no cycles, and nothing imports `command`. `store` is the base that the domain packages build on, while `tmux`, `worktree`, `config`, `hook` and `taskhook` import no wisp packages at all. Two places cross the layers. The picker (`pick`) calls `tmux` and `worktree` directly. Three `command/` files run SQL themselves (`actor.go:41`, `rename.go:189`, `target.go:185`) instead of asking `store` or `task`.

### Which pattern fits

The studied projects inject dependencies so that unit tests can replace a remote API. wisp has no remote API. Its dependencies are tmux, git, a SQLite file and the environment, and its sandbox already runs all four for real in isolation. goreleaser (real git in a temp folder), terraform (real fixtures in a temp folder) and hugo (scripts) made the same choice for the same reason. The review on 2026-12-07 proved several bugs with a private tmux server. A fake tmux would have hidden them, because the bugs were in how tmux really behaves.

So:

1. **Don't add a Factory, a `command.Cli`-style interface, or a DI framework.** It would mean an interface over the `tmux` package (136 calls) and over git, plus fakes that copy tmux's behaviour. That is a large change, and the fakes could drift from real tmux. The sandbox would still be needed to catch those differences. Docker's and terraform's histories show the shared value then grows and has to be trimmed. No studied project uses a framework.

2. **Do use the gh run-function split where a command's output or decisions are worth testing without tmux.** wisp already does this in `hook_router.go` and `prune.go`. Keep `RunX(args)` as the only place that exits. Move the work into `runX(…, out io.Writer) error`, passing the store and config as arguments. Good candidates are the commands that read the store and print: `list --json`, `info`, `explain`, `about`, and the planning half of `migrate` and `prune`. These tests would be fast and wouldn't need a sandbox.

3. **Return errors from inner functions and call `fatal` only in `RunX`.** kubectl shows the cost of exiting deep inside commands: test files swap `fatalErrHandler` 56 times. wisp hasn't paid that cost yet, because its tests that hit `fatal` run in a separate process. It will once item 2 brings more in-process tests. Make this change one command at a time, when you next work on that command. Don't do it as a sweep across all 168 sites.

4. **Move the three SQL queries out of `command/`** into `store` or `task`, so `command/` reaches the database only through domain functions. This is small and keeps the layering honest. It's optional.

### What this wouldn't buy

- It wouldn't remove or speed up the sandbox tests. Lifecycle, restore and status behaviour depends on real tmux and git, and those tests are where real bugs were found.
- It wouldn't make the layering much cleaner. `command/` is already the only package that imports nearly everything, and the domain packages already take their dependencies as parameters.
- It wouldn't help agents or new readers much. wisp's dispatch is one `switch` in `main.go`, and each command opens its own store. That is easier to follow than a Factory whose lazy functions can be captured too early, the bug gh's guide warns about.

### Recommendation

Keep wisp's current structure: commands open their own dependencies, the environment configures them, and black-box sandbox tests check behaviour. It fits a tool of this size, about 7,400 lines in `command/` and 17,000 in all, whose dependencies are local. Adopt only items 2 and 3 above, a command at a time, where a fast in-process test would catch something the sandbox tests don't. That is how `hook_router.go` already works.

Revisit this if one of these happens:

- the sandbox suite gets slow or flaky enough that people skip it;
- wisp gains a network dependency, such as a Linear or GitHub API. A gh-style Factory with lazy client functions and an HTTP mock is the proven pattern for that.
