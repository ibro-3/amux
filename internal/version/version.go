// Package version reports the amux build version.
package version

import "runtime/debug"

// String returns the module version embedded by the Go toolchain,
// falling back to "dev" for local builds.
func String() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return info.Main.Version
}
