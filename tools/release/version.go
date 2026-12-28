package main

import (
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/mod/semver"
)

const firstVersion = "v0.1.0"

var (
	header   = regexp.MustCompile(`^([a-z]+)(\([^)]*\))?(!)?: .+`)
	breaking = regexp.MustCompile(`(?m)^BREAKING[ -]CHANGE: `)
	release  = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
)

type bump int

const (
	none bump = iota
	patch
	minor
	major
)

// nextVersion returns the version that follows last, or "" if nothing in the
// commits is worth a release. Commits are full messages separated by NUL.
func nextVersion(last, commits string) (string, error) {
	if last == "" {
		return firstVersion, nil
	}
	if !release.MatchString(last) {
		return "", fmt.Errorf("%q is not a release version", last)
	}
	size := none
	for message := range strings.SplitSeq(commits, "\x00") {
		size = max(size, bumpFor(strings.TrimSpace(message)))
	}
	if size == major && semver.Major(last) == "v0" {
		size = minor // Before 1.0, anything may change in a minor version.
	}

	var x, y, z int
	if _, err := fmt.Sscanf(last, "v%d.%d.%d", &x, &y, &z); err != nil {
		return "", err
	}
	switch size {
	case major:
		x, y, z = x+1, 0, 0
	case minor:
		y, z = y+1, 0
	case patch:
		z++
	default:
		return "", nil
	}
	return fmt.Sprintf("v%d.%d.%d", x, y, z), nil
}

func bumpFor(message string) bump {
	match := header.FindStringSubmatch(message)
	switch {
	case match == nil:
		return none
	case match[3] == "!" || breaking.MatchString(message):
		return major
	case match[1] == "feat":
		return minor
	case match[1] == "fix", match[1] == "perf", match[1] == "revert":
		return patch
	default:
		return none
	}
}
