// Package node knows the names that Node.js and npm give to packages.
package node

import (
	"regexp"
	"slices"
	"strings"
)

const prefix = "node:"

// builtins lists Node's own modules, without those below them.
var builtins = strings.Fields(`
	assert async_hooks buffer child_process cluster console constants crypto
	dgram diagnostics_channel dns domain events fs http http2 https inspector
	module net os path perf_hooks process punycode querystring quic readline repl
	sea sqlite stream string_decoder sys test timers tls trace_events tty url util
	v8 vm wasi worker_threads zlib`)

// onlyPrefixed lists the ones that npm packages of the same name could be.
var onlyPrefixed = []string{"quic", "sea", "sqlite", "test"}

// Builtin returns the full name of a module that is part of Node, such as
// "node:fs/promises" for "fs/promises".
func Builtin(specifier string) (name string, ok bool) {
	bare, prefixed := strings.CutPrefix(specifier, prefix)
	first, _, _ := strings.Cut(bare, "/")
	if !slices.Contains(builtins, first) || (!prefixed && slices.Contains(onlyPrefixed, first)) {
		return "", false
	}
	return prefix + bare, true
}

var packagePath = regexp.MustCompile(`^(@[a-z0-9~-][a-z0-9._~-]*/)?[a-z0-9~-][a-z0-9._~-]*(/[A-Za-z0-9_~-][A-Za-z0-9._~-]*)*$`)

// IsPackagePath reports whether name is an npm package, or a path below one.
func IsPackagePath(name string) bool { return packagePath.MatchString(name) }

// PackageOf returns the package that a specifier such as "@a/b/c" belongs to.
func PackageOf(specifier string) string {
	parts := strings.SplitN(specifier, "/", 3)
	if strings.HasPrefix(specifier, "@") && len(parts) > 1 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}
