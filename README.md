# project-northstar

`northstar` starts a project in a chosen architecture and keeps it there. It
generates a small working service, the rules that describe its layers, and the
checks that fail when a rule is broken.

> Early development. Nothing is released yet.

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
