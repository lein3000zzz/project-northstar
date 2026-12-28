// Package node knows the names that Node.js and npm give to packages.
package node

import (
	"regexp"
	"slices"
	"strings"
)

const prefix = "node:"

// builtins lists Node's own modules. Anything else, such as "events/x", is an
// npm package, even if it starts like one of them.
var builtins = strings.Fields(`
	assert assert/strict async_hooks buffer child_process cluster console
	constants crypto dgram diagnostics_channel dns dns/promises domain events fs
	fs/promises http http2 https inspector inspector/promises module net os path
	path/posix path/win32 perf_hooks process punycode querystring quic readline
	readline/promises repl sea sqlite stream stream/consumers stream/promises
	stream/web string_decoder sys test test/reporters timers timers/promises tls
	trace_events tty url util util/types v8 vm wasi worker_threads zlib`)

// onlyPrefixed lists the ones that are npm packages without the prefix.
var onlyPrefixed = []string{"quic", "sea", "sqlite", "test", "test/reporters"}

// Builtin returns the full name of a module that is part of Node, such as
// "node:fs/promises" for "fs/promises".
func Builtin(specifier string) (name string, ok bool) {
	bare, prefixed := strings.CutPrefix(specifier, prefix)
	if !slices.Contains(builtins, bare) || (!prefixed && slices.Contains(onlyPrefixed, bare)) {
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
