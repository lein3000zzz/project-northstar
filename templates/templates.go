// Package templates embeds the template bundle released with this version.
package templates

import "embed"

// FS is the embedded bundle.
//
//go:embed bundle.yaml all:go all:rust all:typescript
var FS embed.FS
