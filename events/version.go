package events

import "runtime/debug"

// accountantVersion gives producer.accountant.version (docs/events/events.md §6.1): the version of
// github.com/rossoctl/accountant this binary was built with, read from the build info. Empty when the
// binary has no build info (for example a test binary built with -gcflags, or a build with no module
// mode), which the caller treats as absent.
//
// Under this repo's pinned Go version (1.26.x, go.mod), info.Deps is empty for a test binary of a
// library package such as this one, so accountantVersion always returns "" inside this module's own
// `go test` run; it is non-empty in a real host binary, built with `go build`, which this function
// cannot tell apart from the test case at this call site. Do not add a test that asserts a non-empty
// result here; the real behavior is covered by the accountant/host integration once one exists.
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
