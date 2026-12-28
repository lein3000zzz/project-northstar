package guard

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

// rustFiles returns nothing: in Rust the crates state their dependencies and the
// compiler enforces them, so there is no linter to configure.
func rustFiles(m *manifest.Manifest) (map[string][]byte, error) {
	var errs []error
	for _, name := range m.LayerNames() {
		layer := m.Layers[name]
		for _, crate := range slices.Concat(layer.External, layer.TestExternal) {
			if crate != manifest.Any && !crateName.MatchString(crate) {
				errs = append(errs, fmt.Errorf("layers.%s: %q is not the name of a crate", name, crate))
			}
		}
	}
	for _, entry := range slices.Sorted(maps.Keys(m.Confine)) {
		if name := strings.TrimSuffix(entry, manifest.Exact); name == "std" || (!crateName.MatchString(name) && !stdPath.MatchString(name)) {
			errs = append(errs, fmt.Errorf("confine: %q is neither a crate nor a path such as std::fs", entry))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", manifest.FileName, err)
	}
	return map[string][]byte{}, nil
}

var (
	crateName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
	stdPath   = regexp.MustCompile(`^std(::[A-Za-z_][A-Za-z0-9_]*)+$`)
)
