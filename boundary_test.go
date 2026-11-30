package accountant

import (
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const module = "github.com/rossoctl/accountant"

// TestImportsStandardLibraryOnly pins R3: the module must not import a host or any
// framework, so a third party can use it.
func TestImportsStandardLibraryOnly(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-test", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "./...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, pkg := range strings.Fields(string(out)) {
		if pkg == module || pkg == module+"_test" || strings.HasPrefix(pkg, module+".") || strings.HasPrefix(pkg, module+"/") ||
			strings.HasPrefix(pkg, "["+module) {
			continue // the module's own packages and test variants
		}
		t.Errorf("imports %q: the module may import only the standard library (R3)", pkg)
	}
}

// hostNames lists the host names that a Go file must not contain. CLAUDE.md: "Do not add host code, host
// names or host paths to Go files." A non-test file may not name a host anywhere. A test file may name a host
// in a string literal, because operator names are test data (R17), but not in a comment.
var hostNames = []string{"context-guru", "cortex", "bifrost"}

// hostPaths lists the path prefixes of host code. A comment in any Go file must not point at one. Names alone
// do not catch a path to a host file, so the paths have their own list.
var hostPaths = []string{"proxy", "proxyapp", "dash", "apply", "adapters", "cmd"}

// hostPathRe matches a host path prefix at a word or path boundary: at the start, after a space or a
// punctuation mark, or after a slash. The text is lowercased first. A bare "dir/" matches too. A longer word
// that only ends in the prefix, such as "unproxy/", does not.
var hostPathRe = regexp.MustCompile(`(^|[^a-z0-9_.-])(` + strings.Join(hostPaths, "|") + `)/`)

// pointsAtHostPath reports whether a comment points at a host path. The caller passes comments only: a string
// literal is test data (R17) and stays out of the path check.
func pointsAtHostPath(comment string) bool { return hostPathRe.MatchString(strings.ToLower(comment)) }

// TestHostPathMatcher pins the forms that the path check catches and the forms that it leaves alone.
func TestHostPathMatcher(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"// see dash/x.go", true},
		{"// see Proxy/authmode.go", true},
		{"// see PROXYAPP/run.go", true},
		{"// dash/", true},
		{"// the dash/ package", true},
		{"// cg/dash/x.go", true},
		{"// (apply/skip)", true},
		{"// `adapters/x`", true},
		{"dash/x.go", true},
		{"// see cmd/", true},
		{"// unproxy/x is not a host path", false},
		{"// a dashboard and a proxy are words", false},
		{"// internal/engine/compute.go", false},
		{"// input/output", false},
		{"// the metrics/ module", false},
	} {
		if got := pointsAtHostPath(tc.text); got != tc.want {
			t.Errorf("pointsAtHostPath(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

// hostNameAllowed lists the Go files that may name a host outside the rule above, each with its reason. It is empty.
var hostNameAllowed = map[string]string{}

// goFiles returns the Go files of the module. With git, it returns the files that git tracks and the new
// files that git does not ignore. Without git, it returns every .go file outside the directories whose name
// starts with a dot.
func goFiles(t *testing.T) []string {
	t.Helper()
	if out, err := exec.Command("git", "ls-files", "--cached", "--others", "--exclude-standard", "*.go").Output(); err == nil && len(out) > 0 {
		return strings.Fields(string(out))
	}
	var files []string
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != "." && strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") {
			files = append(files, filepath.ToSlash(path))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	return files
}

// TestNoHostNamesInGoFiles fails when a Go file names a host or points at a host path. Hosts belong in docs/.
func TestNoHostNamesInGoFiles(t *testing.T) {
	for _, path := range goFiles(t) {
		if _, ok := hostNameAllowed[path]; ok {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		isTest := strings.HasSuffix(path, "_test.go")
		fset := token.NewFileSet()
		file := fset.AddFile(path, fset.Base(), len(src))
		var sc scanner.Scanner
		sc.Init(file, src, nil, scanner.ScanComments)
		for {
			pos, tok, lit := sc.Scan()
			if tok == token.EOF {
				break
			}
			if tok == token.COMMENT && pointsAtHostPath(lit) {
				t.Errorf("%s:%d points at a host path: cite the docs instead", path, fset.Position(pos).Line)
			}
			if isTest && tok != token.COMMENT {
				continue // test data: operator names stay (R17)
			}
			low := strings.ToLower(lit)
			if tok != token.COMMENT && tok != token.STRING && tok != token.IDENT {
				continue
			}
			for _, name := range hostNames {
				if strings.Contains(low, name) {
					t.Errorf("%s:%d names the host %q: say \"a host\" and cite the docs instead", path, fset.Position(pos).Line, name)
				}
			}
		}
	}
}

// hostConcepts lists words that name a specific component of one host, not a generic accounting idea. A
// non-test Go file must not use them, as an identifier or in a comment. The library prices operations for
// every host with the same code, so a host component name does not belong in it. hostNames does not catch
// these, because a concept name carries no host name of its own.
//
// Each word is a coined name of one host, with no generic meaning:
//   - cmdfilter, searchfold, extract_llm, cache_aware_summarizer, expand_restore: pipeline operators.
//   - codesmart, codesafe, housellm, agentdiet: shipped presets.
//
// The list is short on purpose. It leaves out three words that issue #139 named, because each is already
// a generic part of this library, so a ban would be a false positive:
//   - "cachesplit": the engine prices a split cache effect and matches a "cg:cachesplit:" ChangeID
//     (internal/engine/compute.go). Its own generic word is "split" (EffectSplit).
//   - "sweep": used as a plain English word ("A sweep by idle time", internal/engine/state.go).
//   - "substitute": a generic public API (Substitute, SubstituteOps, #138); every host gets the same figure.
//
// Test .go files and generated JSON cases are out of scope, consistent with #132: they model host
// scenarios as test data (R17) and name host operators in both string literals and comments. This guard
// scans only non-test Go files, so it does not touch them.
var hostConcepts = []string{
	"cmdfilter", "searchfold", "extract_llm", "cache_aware_summarizer", "expand_restore",
	"codesmart", "codesafe", "housellm", "agentdiet",
}

// hostConceptRe matches a host concept at a word boundary in lowercased text: at the start or after a
// character that is not a letter or digit, and before such a character or the end. An underscore is a
// boundary, so "extract_llm" also matches "extract_llm_sweep". A longer word that only contains the
// concept glued to more letters, such as "cmdfilterstep", does not match.
var hostConceptRe = regexp.MustCompile(`(^|[^a-z0-9])(` + strings.Join(hostConcepts, "|") + `)([^a-z0-9]|$)`)

// namesHostConcept returns the host concept that text names, or "" when it names none.
func namesHostConcept(text string) string {
	m := hostConceptRe.FindStringSubmatch(strings.ToLower(text))
	if m == nil {
		return ""
	}
	return m[2]
}

// hostConceptAllowed lists the non-test Go files that may name a host concept, each with its reason. It is empty.
var hostConceptAllowed = map[string]string{}

// TestHostConceptMatcher pins the forms that the concept check catches and the generic words it leaves alone.
func TestHostConceptMatcher(t *testing.T) {
	for _, tc := range []struct {
		text string
		want string
	}{
		{"// run the cmdfilter step", "cmdfilter"},
		{"cmdfilter", "cmdfilter"},
		{"context-guru.extract_llm_sweep", "extract_llm"},
		{"the preset codesafe", "codesafe"},
		{"HOUSELLM", "housellm"},
		{"// the searchfold operator", "searchfold"},
		{"// a ping, a miss, a tier, a rate, a ratio, a request, an operation", ""},
		{"// the request ratio prices a removal", ""},
		{"// a split cache effect and a sweep by idle time", ""},
		{"cmdfilterstep", ""}, // glued to more letters: not a boundary match
	} {
		if got := namesHostConcept(tc.text); got != tc.want {
			t.Errorf("namesHostConcept(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

// TestNoHostConceptsInGoFiles fails when a non-test Go file names a host concept. The library stays generic:
// host component names belong in docs/ and in test data, not in the shipped code.
func TestNoHostConceptsInGoFiles(t *testing.T) {
	for _, path := range goFiles(t) {
		if strings.HasSuffix(path, "_test.go") {
			continue // test data: host scenarios and operator names stay (R17), consistent with #132
		}
		if _, ok := hostConceptAllowed[path]; ok {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		fset := token.NewFileSet()
		file := fset.AddFile(path, fset.Base(), len(src))
		var sc scanner.Scanner
		sc.Init(file, src, nil, scanner.ScanComments)
		for {
			pos, tok, lit := sc.Scan()
			if tok == token.EOF {
				break
			}
			if tok != token.COMMENT && tok != token.STRING && tok != token.IDENT {
				continue
			}
			if name := namesHostConcept(lit); name != "" {
				t.Errorf("%s:%d names the host concept %q: keep the library generic and cite the docs instead", path, fset.Position(pos).Line, name)
			}
		}
	}
}
