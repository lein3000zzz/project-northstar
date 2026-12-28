.DEFAULT_GOAL := build

.PHONY: build test lint fmt

build:
	go build -trimpath -o bin/northstar ./cmd/northstar

test:
	go test -race ./...

lint:
	golangci-lint run

fmt:
	golangci-lint fmt
