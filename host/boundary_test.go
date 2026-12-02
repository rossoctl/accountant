package host

import (
	"os/exec"
	"strings"
	"testing"
)

// rootModule is the accountant root module's own import path. Its packages (internal/engine,
// test/cases, ...) sit under this prefix, but so do the OTHER nested modules beside this one --
// each with its own go.mod, so a plain prefix match would wrongly allow them too. excludedNested
// lists those, so the root-module check below can allow the prefix and then reject them by name.
const rootModule = "github.com/rossoctl/accountant"

// excludedNested does not list this module itself (github.com/rossoctl/accountant/host): the
// caller skips this module's own packages before it ever calls isAllowed.
var excludedNested = []string{
	rootModule + "/metrics",
	rootModule + "/events",
}

// allowedExternal are the only third-party packages this module may ever depend on, named exactly
// (not by owner prefix): gjson and sjson, to parse a provider's wire bodies, which is why this
// module is not in the stdlib-only root module (R3 is a root-module rule; this test is this
// module's own version of it), plus their own small dependencies. A host is not in this list:
// this module may never import one, the same rule the root module's own
// TestImportsStandardLibraryOnly pins, and the root module's TestNoHostNamesInGoFiles already
// scans this module's Go files too, since it walks the whole repository, not only the root
// module's packages.
var allowedExternal = []string{
	"github.com/tidwall/gjson",
	"github.com/tidwall/sjson",
	"github.com/tidwall/match",
	"github.com/tidwall/pretty",
}

const module = "github.com/rossoctl/accountant/host"

// TestImportsOnlyStdlibAccountantAndJSON pins this module's one dependency rule: every package it imports,
// directly or through another package, is the standard library, this module's own packages, the root
// accountant module (not its other nested modules), or one of allowedExternal (gjson/sjson and their own
// small dependencies).
func TestImportsOnlyStdlibAccountantAndJSON(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-test", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "./...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, pkg := range strings.Fields(string(out)) {
		clean := strings.TrimPrefix(pkg, "[") // go list -test wraps a test-only variant in brackets
		if clean == module || clean == module+"_test" || strings.HasPrefix(clean, module+".") || strings.HasPrefix(clean, module+"/") {
			continue // this module's own packages and test variants
		}
		if isAllowed(clean) {
			continue
		}
		t.Errorf("imports %q: this module may depend only on the standard library, the accountant root module, and gjson/sjson", pkg)
	}
}

// isAllowed reports whether pkg is the accountant root module (exactly, or one of its own packages,
// but not one of its other nested modules), or one of allowedExternal (exactly, or one of its own
// subpackages).
func isAllowed(pkg string) bool {
	if pkg == rootModule || strings.HasPrefix(pkg, rootModule+"/") {
		for _, excluded := range excludedNested {
			if pkg == excluded || strings.HasPrefix(pkg, excluded+"/") {
				return false
			}
		}
		return true
	}
	for _, allowed := range allowedExternal {
		if pkg == allowed || strings.HasPrefix(pkg, allowed+"/") {
			return true
		}
	}
	return false
}

// TestIsAllowed pins the two cases round 1 of review found a plain prefix match let through:
// another nested module under the root module's own import path, and an unlisted repo under the
// same owner as the allowed external packages.
func TestIsAllowed(t *testing.T) {
	for _, c := range []struct {
		pkg  string
		want bool
	}{
		{"github.com/rossoctl/accountant", true},
		{"github.com/rossoctl/accountant/internal/engine", true},
		{"github.com/rossoctl/accountant/test/cases", true},
		{"github.com/rossoctl/accountant/metrics", false},       // a different nested module, not the root
		{"github.com/rossoctl/accountant/metrics/attrs", false}, // its subpackage too
		{"github.com/rossoctl/accountant/events", false},        // same, for the events nested module
		{"github.com/rossoctl/accountant/events/attrs", false},  // its subpackage too
		{"github.com/tidwall/gjson", true},
		{"github.com/tidwall/sjson", true},
		{"github.com/tidwall/match", true},
		{"github.com/tidwall/pretty", true},
		{"github.com/tidwall/buntdb", false}, // same owner, not an allowed repo
		{"github.com/tidwall/redcon", false},
		{"github.com/rossoctl/context-guru", false},
		{"github.com/rossoctl/cortex/core/accounting", false},
	} {
		if got := isAllowed(c.pkg); got != c.want {
			t.Errorf("isAllowed(%q) = %v, want %v", c.pkg, got, c.want)
		}
	}
}
