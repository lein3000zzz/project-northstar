# project-northstar

`northstar` starts a project in a chosen architecture and keeps it there. It
generates a small working service, the rules that describe its layers, and the
checks that fail when a rule is broken.

> Early development. Nothing is released yet.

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
- `--template-version 0.1.0` uses exactly that version, or fails. A project's
  version is recorded in its `northstar.yaml`.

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

`northstar.yaml` is the source of truth, so `check` cannot tell whether a change
to it was intended. Review those changes like you would review code.

`northstar check` exits with 0 if the architecture is intact, 1 if it is broken,
and 2 if it could not be checked. Add `--json` for machine-readable output.

## Planned for v1

| | Go | TypeScript | Rust |
|---|---|---|---|
| Hexagonal | first | next | next |
| Vertical slice | planned | planned | planned |
| Modular monolith | planned | planned | planned |
| Event-driven | planned | planned | planned |

## Development

You need Go 1.27 or newer and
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
[Conventional Commits](https://www.conventionalcommits.org/).

## License

[MIT](LICENSE)
