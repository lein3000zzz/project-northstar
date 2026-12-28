package cli

import "runtime/debug"

// version is set at link time for release builds.
var version string

// buildVersion prefers the linked version, then the module version recorded by
// go install.
func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
