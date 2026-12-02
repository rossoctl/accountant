package events

import "runtime/debug"

// accountantVersion gives producer.accountant.version (docs/events/events.md §6.1): the version of
// github.com/rossoctl/accountant this binary was built with, read from the build info. Empty when the
// binary has no build info (for example a test binary built with -gcflags, or a build with no module
// mode), which the caller treats as absent.
func accountantVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, dep := range info.Deps {
		if dep.Path == "github.com/rossoctl/accountant" {
			return dep.Version
		}
	}
	return ""
}
