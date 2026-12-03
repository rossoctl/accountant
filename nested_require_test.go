package accountant

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// nestedModules lists the folders of this repo's nested Go modules. Each one depends on the root module.
var nestedModules = []string{"metrics", "host", "events"}

// realVersionRe matches a tag version (v0.18.0) or a commit pseudo-version
// (v0.18.1-0.20261203092703-3476c4c50a17). The "v0.0.0" placeholders are rejected on their own below.
var realVersionRe = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// rootRequire returns the version at which a go.mod file requires the root module, or "" if it does not
// require it. It reads both forms: a one-line "require <module> <version>" and a line inside a require block.
func rootRequire(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(sc.Text()), "require "))
		if len(fields) >= 2 && fields[0] == module {
			return fields[1]
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return ""
}

// TestNestedModulesRequireARealRootVersion fails when a nested module requires the root module at a
// placeholder version such as v0.0.0.
//
// Go uses a "replace" line only in the main module. A host that imports a nested module ignores the nested
// module's "replace ... => ../", so the nested module's "require" is the only minimum it can set for the root
// module. With v0.0.0 the host's own root pin wins, even when that pin is older than the root code the nested
// module was tested with. The build then mixes versions, and no test checks the mix. A real version makes Go
// raise the host's root module to at least that version. See RELEASING.md.
func TestNestedModulesRequireARealRootVersion(t *testing.T) {
	for _, dir := range nestedModules {
		path := filepath.Join(dir, "go.mod")
		v := rootRequire(t, path)
		switch {
		case v == "":
			t.Errorf("%s does not require %s", path, module)
		case strings.HasPrefix(v, "v0.0.0"):
			t.Errorf("%s requires %s %s, a placeholder: require the root commit this module needs (RELEASING.md)", path, module, v)
		case !realVersionRe.MatchString(v):
			t.Errorf("%s requires %s %q, not a tag or pseudo-version", path, module, v)
		}
	}
}

// TestRootRequire pins the two go.mod forms that rootRequire reads.
func TestRootRequire(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ name, body, want string }{
		{"block", "module x\n\nrequire (\n\t" + module + " v0.18.0\n\tother v1.0.0\n)\n", "v0.18.0"},
		{"one line", "module x\n\nrequire " + module + " v0.18.1-0.20261203092703-3476c4c50a17\n", "v0.18.1-0.20261203092703-3476c4c50a17"},
		{"submodule only", "module x\n\nrequire " + module + "/host v0.18.0\n", ""},
		{"replace only", "module x\n\nreplace " + module + " => ../\n", ""},
	} {
		path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".mod")
		if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := rootRequire(t, path); got != tc.want {
			t.Errorf("%s: rootRequire = %q, want %q", tc.name, got, tc.want)
		}
	}
}
