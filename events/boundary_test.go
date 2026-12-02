package events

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

// excludedNested does not list this module itself (github.com/rossoctl/accountant/events): the
// caller skips this module's own packages before it ever calls isAllowed.
var excludedNested = []string{
	rootModule + "/metrics",
	rootModule + "/host",
}

// otelAPIModule is the module docs/events/events.md §3 names for the three allowed packages (otel,
// otel/log, otel/attribute): one Go module with many packages (codes, baggage, propagation,
// semconv, the noop and embedded helpers of each API). otelExcluded lists the subtrees of that
// module this module may still not import: the SDK and the exporters, which build on the API but
// are not it.
const otelAPIModule = "go.opentelemetry.io/otel"

var otelExcluded = []string{
	otelAPIModule + "/sdk",
	otelAPIModule + "/exporters",
	otelAPIModule + "/bridge",
}

// allowedExternal are the other third-party packages this module may depend on, named exactly (not
// by owner prefix): small dependencies of the OTel API itself (a logr shim, a hash function), and
// the OTel auto-instrumentation SDK shim that otelAPIModule depends on for its own span context,
// which is not the Logs/Trace SDK docs/events/events.md §3 excludes. A host is not in this list:
// this module may never import one, the same rule the root module's own
// TestImportsStandardLibraryOnly pins, and the root module's TestNoHostNamesInGoFiles already
// scans this module's Go files too, since it walks the whole repository, not only the root
// module's packages.
var allowedExternal = []string{
	"go.opentelemetry.io/auto/sdk",
	"github.com/go-logr/logr",
	"github.com/go-logr/stdr",
	"github.com/cespare/xxhash/v2",
}

const module = "github.com/rossoctl/accountant/events"

// allowedDirectOTel is the exact set of OTel packages this module's own files (including tests)
// may import directly: the three docs/events/events.md §3 names (otel, otel/log, otel/attribute),
// and otel/log/embedded, which a test-only log.Logger double must embed to implement the
// interface. isAllowed and TestImportsOnlyStdlibAccountantAndOTelAPI check the transitive closure,
// so the OTel API's own internal dependencies (codes, baggage, propagation, semconv, ...) pass;
// that check alone would also let a new direct import of another API package (otel/metric,
// otel/trace, otel/baggage) through, since those sit under the same allowed prefix. This list is
// narrower on purpose, so TestDirectImports catches that case.
var allowedDirectOTel = []string{
	otelAPIModule,
	otelAPIModule + "/log",
	otelAPIModule + "/log/embedded",
	otelAPIModule + "/attribute",
}

// TestImportsOnlyStdlibAccountantAndOTelAPI pins this module's one dependency rule
// (docs/events/events.md §3): every package it imports, directly or through another package, is the
// standard library, this module's own packages, the root accountant module (not its other nested
// modules), or one of allowedExternal.
func TestImportsOnlyStdlibAccountantAndOTelAPI(t *testing.T) {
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
		t.Errorf("imports %q: this module may depend only on the standard library, the accountant root module, and the OpenTelemetry API (never the SDK)", pkg)
	}
}

// TestDirectImports pins which packages this module's own files (including tests) may name in an
// import line, directly, not through another package: the standard library, the root accountant
// module (not a sibling nested module), and allowedDirectOTel. TestImportsOnlyStdlibAccountantAndOTelAPI
// checks the transitive closure, which allows the whole OTel API module (so a direct import of an
// unlisted API package such as otel/metric or otel/trace would otherwise pass) and allowedExternal
// (so a direct import of a package that is meant to be only a transitive OTel dependency, such as
// github.com/go-logr/logr, would otherwise pass too). This test fails both cases: a package in
// allowedExternal is a dependency of the OTel API, never something this module's own files import.
func TestDirectImports(t *testing.T) {
	out, err := exec.Command("go", "list", "-test", "-f",
		"{{range .Imports}}{{.}}\n{{end}}{{range .TestImports}}{{.}}\n{{end}}", "./...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, raw := range strings.Fields(string(out)) {
		pkg := strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]") // go list -test wraps the test binary's own import in brackets
		if strings.HasSuffix(pkg, ".test") {
			continue // the synthetic test-binary package, not a real import
		}
		if !strings.Contains(pkg, ".") {
			continue // standard library package: its import path has no domain
		}
		if pkg == rootModule || strings.HasPrefix(pkg, rootModule+"/") {
			nested := false
			for _, excluded := range excludedNested {
				if pkg == excluded || strings.HasPrefix(pkg, excluded+"/") {
					nested = true
					break
				}
			}
			if !nested {
				continue
			}
		}
		allowed := false
		for _, a := range allowedDirectOTel {
			if pkg == a {
				allowed = true
				break
			}
		}
		if !allowed {
			t.Errorf("imports %q directly: this module's own code may import directly only the standard library, the accountant root module, and %v", pkg, allowedDirectOTel)
		}
	}
}

// isAllowed reports whether pkg is the accountant root module (exactly, or one of its own packages,
// but not one of its other nested modules), the OTel API module (exactly, or one of its own
// packages, but not the SDK or the exporters), or one of allowedExternal (exactly, or one of its
// own subpackages).
func isAllowed(pkg string) bool {
	if pkg == rootModule || strings.HasPrefix(pkg, rootModule+"/") {
		for _, excluded := range excludedNested {
			if pkg == excluded || strings.HasPrefix(pkg, excluded+"/") {
				return false
			}
		}
		return true
	}
	if pkg == otelAPIModule || strings.HasPrefix(pkg, otelAPIModule+"/") {
		for _, excluded := range otelExcluded {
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

// TestIsAllowed pins the cases that a plain prefix match would get wrong: another nested module
// under the root module's own import path, and the OTel SDK, which sits under the same
// go.opentelemetry.io/otel prefix as the allowed API packages but must never be allowed here.
func TestIsAllowed(t *testing.T) {
	for _, c := range []struct {
		pkg  string
		want bool
	}{
		{"github.com/rossoctl/accountant", true},
		{"github.com/rossoctl/accountant/internal/engine", true},
		{"github.com/rossoctl/accountant/test/cases", true},
		{"github.com/rossoctl/accountant/metrics", false},
		{"github.com/rossoctl/accountant/metrics/attrs", false},
		{"github.com/rossoctl/accountant/host", false},
		{"go.opentelemetry.io/otel", true},
		{"go.opentelemetry.io/otel/attribute", true},
		{"go.opentelemetry.io/otel/log", true},
		{"go.opentelemetry.io/otel/sdk", false},
		{"go.opentelemetry.io/otel/sdk/log", false},
		{"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp", false},
		{"github.com/rossoctl/context-guru", false},
		{"github.com/rossoctl/cortex/core/accounting", false},
	} {
		if got := isAllowed(c.pkg); got != c.want {
			t.Errorf("isAllowed(%q) = %v, want %v", c.pkg, got, c.want)
		}
	}
}
