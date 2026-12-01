package host

import (
	"os/exec"
	"strings"
	"testing"
)

// allowedModules are the only non-standard-library module prefixes this module may ever depend on. This
// module needs gjson/sjson to parse a provider's wire bodies, which is why it is not in the stdlib-only root
// module (R3 is a root-module rule; this test is this module's own version of it). A host is not in this
// list: this module may never import one, the same rule the root module's own
// TestImportsStandardLibraryOnly pins, and the root module's TestNoHostNamesInGoFiles already scans this
// module's Go files too, since it walks the whole repository, not only the root module's packages.
var allowedModules = []string{
	"github.com/rossoctl/accountant",
	"github.com/tidwall/",
}

const module = "github.com/rossoctl/accountant/host"

// TestImportsOnlyStdlibAccountantAndJSON pins this module's one dependency rule: every package it imports,
// directly or through another package, is the standard library, this module's own packages, the root
// accountant module, or tidwall's gjson/sjson (and their own small dependencies, match and pretty).
func TestImportsOnlyStdlibAccountantAndJSON(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-test", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "./...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, pkg := range strings.Fields(string(out)) {
		if pkg == module || pkg == module+"_test" || strings.HasPrefix(pkg, module+".") || strings.HasPrefix(pkg, module+"/") ||
			strings.HasPrefix(pkg, "["+module) {
			continue // this module's own packages and test variants
		}
		allowed := false
		for _, m := range allowedModules {
			if strings.HasPrefix(pkg, m) {
				allowed = true
				break
			}
		}
		if !allowed {
			t.Errorf("imports %q: this module may depend only on the standard library, accountant, and tidwall's gjson/sjson", pkg)
		}
	}
}
