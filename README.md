# project-northstar

`northstar` starts a project in a chosen architecture and keeps it there. It
generates a small working service, the rules that describe its layers, and the
checks that fail when a rule is broken.

## Install

Download a binary from the
[releases page](https://github.com/lein3000zzz/project-northstar/releases), or
with Go 1.27 or newer:

```sh
go install github.com/lein3000zzz/project-northstar/cmd/northstar@latest
```

## Use

```sh
northstar init orders --lang go --arch hexagonal --module github.com/you/orders
cd orders
northstar check   # does the code still follow the architecture?
```

Leave out the language, architecture, or module path in a terminal and `init`
asks for them. In scripts, everything is a flag, and `--json` and `--dry-run`
help with automation. Set `ACCESSIBLE=1` for plain questions that work with
screen readers.

### Templates

`init` uses the newest published templates that your version understands, so new
projects improve without an update. If they cannot be reached it says so and uses
the ones built into the binary. Downloads are verified against a checksum, and
templates can only produce files: they cannot run anything.

- `--offline` uses the built-in templates and never touches the network.
- `--template-version 0.2.0` uses exactly that version, or fails. A project's
  version is recorded in its `northstar.yaml`.

### Languages

| | Go | TypeScript | Rust |
|---|---|---|---|
| Needs | Go 1.27 | Node.js 22.18, without a build step | Rust 1.89 |
| HTTP | fasthttp or net/http (`--http`) | Fastify | axum |
| Style | golangci-lint | Biome | rustfmt, Clippy |
| Layers without `northstar check` | go-arch-lint, depguard | dependency-cruiser | one crate per layer, so the compiler |

### Rules

The rules live in the project's `northstar.yaml`. After changing them, run
`northstar sync` to update the linter configuration generated from them.

| `--guard` | What you get |
|---|---|
| `none` | The project only |
| `lint` | Import rules checked by existing linters, in `make lint` and CI |
| `full` (default) | The same, plus `northstar check`, which also catches adapters that import each other, imports hidden from the linters, and changes to the generated configuration |

Every Go file must belong to a layer, tests included, so directories you add
yourself need one too. For example, to add end-to-end tests:

```yaml
layers:
  test:
    path: test
    may_import: ["*"]
    external: ["*"]
```

In TypeScript projects, settings such as `vitest.config.ts` may stay in the root.
Directories that tools look for there, such as `__mocks__` or `scripts`, need a
layer like any other.

`northstar.yaml` is the source of truth, so `check` cannot tell whether a change
to it was intended. Review those changes like you would review code.

`northstar check` exits with 0 if the architecture is intact, 1 if it is broken,
and 2 if it could not be checked. Add `--json` for machine-readable output. Any
command exits with 130 when it is cancelled, and with 143 after SIGTERM.

## Architectures

| | Go | TypeScript | Rust |
|---|---|---|---|
| Hexagonal | yes | yes | yes |
| Vertical slice | planned | planned | planned |
| Modular monolith | planned | planned | planned |
| Event-driven | planned | planned | planned |

## Development

You need Go 1.27 or newer, Node.js and Rust for `make e2e`, and
[golangci-lint](https://golangci-lint.run/docs/welcome/install/) v2.

```sh
make build   # bin/northstar
make test
make lint
make e2e     # generates every kind of project and runs its own checks
```

After changing a template, run `go test ./internal/scaffold -update` and review
the snapshot diff.

Branch from `dev` and open the pull request against `dev`. Titles follow
[Conventional Commits](https://www.conventionalcommits.org/). If you change a
template, raise the version in `templates/bundle.yaml` unless that version is
still unpublished.

Merging `dev` into `main` publishes a release. The version follows from the
commits: `feat` raises the minor version and `fix`, `perf`, and `revert` the
patch version. A breaking change (`!`) raises the major version, or the minor one
before 1.0. Anything else alone releases nothing.

## License

[MIT](LICENSE)
