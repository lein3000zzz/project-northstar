.DEFAULT_GOAL := build

.PHONY: build test e2e lint fmt

build:
	go build -trimpath -o bin/northstar ./cmd/northstar

test:
	go test -race ./...

# Generates every kind of project and runs its own checks. Slow.
e2e:
	NORTHSTAR_E2E=1 go test ./test/e2e -count=1 -timeout 15m

lint:
	golangci-lint run

fmt:
	golangci-lint fmt
