package accountant

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// This file is check A1 of the host issue 1665 (architecture checks). The accountant is generic (CLAUDE.md): it has no
// concept of one host. The test parses every non-test Go file of the repo, in every nested module, and
// fails when an identifier, a string literal or a comment holds a banned word.
//
// A hit is allowed in two ways:
//   - a marker "//vocab:ok <reason>" on the same line or on the line above, with a non-empty reason;
//   - a line in vocab_allowlist.txt. The list only shrinks: a hit above the list fails, and a list line
//     with no hit fails too.

// vocabBanned lists the banned words, each with its reason. A word is lower case and has no separator.
// A text matches when its words, joined without a separator, equal a banned word (see vocabHits).
var vocabBanned = map[string]string{
	// Words that name a host feature.
	"sweep":               "a host cut operation",
	"keepalivesubstitute": "a host keep-alive substitute (a substitute and a keep-alive in one text)",
	"preset":              "a host configuration bundle",
	"offload":             "a host reversible-cut operation",
	"toolfilter":          "a host component",
	"campaign":            "a host cache plan",
	"contextguru":         "the host name (the hyphenated form, ContextGuru)",
	"extractllm":          "a host component (extract_llm, extract_llm_sweep)",
	"extractllmsweep":     "a host component",

	// Component names. Source: the registered components of the main host
	// (docs/data-dependence/components/ on origin/main). Each is a coined name with no generic meaning.
	"agentdiet":            "a host component and preset",
	"cacheawaresummarizer": "a host component",
	"cacheinject":          "a host component",
	"cmdfilter":            "a host component",
	"expandrestore":        "a host component",
	"linecap":              "a host component",
	"readlifecycle":        "a host component",
	"searchcap":            "a host component",
	"searchfold":           "a host component",
	"smartcrush":           "a host component",
	"toolschema":           "a host component",
	"toon":                 "a host component",
	"codesmart":            "a host preset",
	"codesafe":             "a host preset",
	"housellm":             "a host preset",
	// Left out on purpose, because each is a plain word: collapse, dedup, extract, format, mask, skeleton,
	// summarize, textclean, failed_run.
}

// vocabSuffixes are the endings that a banned word may carry: presets, offloaded, sweeps.
var vocabSuffixes = []string{"", "s", "es", "d", "ed", "ing"}

// vocabWords splits a text into lower-case words. It splits at every character that is not a letter or a
// digit, and inside camelCase: "KeepAliveReport" gives keep, alive, report. "HTTPServer" gives http, server.
func vocabWords(text string) [][]string {
	var chunks [][]string
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	endChunk := func() {
		flush()
		if len(words) > 0 {
			chunks = append(chunks, words)
			words = nil
		}
	}
	rs := []rune(text)
	for i, r := range rs {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			if r == '_' || r == '-' {
				flush() // a separator inside one name: the chunk goes on
			} else {
				endChunk() // a space or punctuation: a new chunk
			}
			continue
		}
		if unicode.IsUpper(r) && len(cur) > 0 {
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	endChunk()
	return chunks
}

// vocabHits returns the banned words that a text holds, without duplicates, sorted. A banned word matches a
// run of one to four consecutive words of ONE chunk (see vocabWords) whose concatenation is the banned word plus
// an optional suffix. So "OffLoad", "off_load" and "offload" all match "offload", and "sweeper" does not match
// "sweep", because it is one word. Two words that a space separates never join: "keep the code safe", "a line
// cap" and "compared to on-demand" hold no banned word. The data needs no cross-word join: every banned
// compound is one name in the code (CodeSafe, code_safe, extract_llm, keep-alive).
func vocabHits(text string) []string {
	chunks := vocabWords(text)
	var all []string
	found := map[string]bool{}
	for _, words := range chunks {
		all = append(all, words...)
		for i := range words {
			cat := ""
			for n := 0; n < 4 && i+n < len(words); n++ {
				cat += words[i+n]
				for _, suf := range vocabSuffixes {
					if strings.HasSuffix(cat, suf) {
						if _, ok := vocabBanned[strings.TrimSuffix(cat, suf)]; ok && (suf == "" || len(cat) > len(suf)) {
							found[strings.TrimSuffix(cat, suf)] = true
						}
					}
				}
			}
		}
	}
	// A keep-alive substitute is a host concept. A ping and a keep-alive alone are generic (CLAUDE.md), so
	// "substitute" or "substitution" counts only when the same text also holds "keep-alive".
	keepAlive := false
	for _, words := range chunks {
		if hasWord(words, "keepalive") || hasPair(words, "keep", "alive") {
			keepAlive = true
		}
	}
	if keepAlive && (hasWord(all, "substitute") || hasWord(all, "substitution")) {
		found["keepalivesubstitute"] = true
	}
	var out []string
	for w := range found {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

func hasWord(words []string, w string) bool {
	for _, x := range words {
		for _, suf := range vocabSuffixes {
			if x == w+suf {
				return true
			}
		}
	}
	return false
}

func hasPair(words []string, a, b string) bool {
	for i := 0; i+1 < len(words); i++ {
		if words[i] == a && words[i+1] == b {
			return true
		}
	}
	return false
}

func TestVocabMatcher(t *testing.T) {
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"a ping, pings, a keep-alive ping, KeepAliveReport, keep_alive", nil},
		{"KeepAliveSubstitute", []string{"keepalivesubstitute"}},
		{"a keep-alive substitute", []string{"keepalivesubstitute"}},
		{"keep_alive_substitutes", []string{"keepalivesubstitute"}},
		{"substitute for the keepalive", []string{"keepalivesubstitute"}},
		{"a substitute value", nil},
		{"a keep-alive substitution", []string{"keepalivesubstitute"}},
		{"KeepAliveSubstitutions", []string{"keepalivesubstitute"}},
		{"keep the code safe", nil},
		{"a line cap", nil},
		{"the tool schema", nil},
		{"the read lifecycle, expand the restore", nil},
		{"compared to on-demand", nil},
		{"CodeSafe", []string{"codesafe"}},
		{"code_safe", []string{"codesafe"}},
		{"LineCap", []string{"linecap"}},
		{"context-guru", []string{"contextguru"}},
		{"ContextGuru", []string{"contextguru"}},
		{"the sweep, the Sweep and SWEEP", []string{"sweep"}},
		{"presets", []string{"preset"}},
		{"extract_llm_sweep", []string{"extractllm", "extractllmsweep", "sweep"}},
		{"cmdFilterCost", []string{"cmdfilter"}},
		{"CacheAwareSummarizer", []string{"cacheawaresummarizer"}},
		{"offloaded", []string{"offload"}},
		{"mapping", nil},
		{"shipping", nil},
		{"typing", nil},
		{"stopping, skipping, dumping, pumping", nil},
		{"campaigner", nil},
		{"sweeper", nil},
		{"cartoon, toonify", nil},
		{"a rate, a tier, a miss, a ratio, an operation", nil},
		{"", nil},
	} {
		got := vocabHits(tc.text)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("vocabHits(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

// vocabHit is one place where a banned word appears.
type vocabHit struct {
	file string
	line int
	word string
	text string
}

var vocabMarkerRe = regexp.MustCompile(`^//\s*vocab:ok(\s+(\S.*))?$`)

// vocabScan returns the hits of one file that carry no valid marker, and the marker errors.
func vocabScan(path string) (hits []vocabHit, markerErrs []string, err error) {
	fset := token.NewFileSet()
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	srcLines := strings.Split(string(src), "\n")
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, nil, err
	}
	okLines := map[int]bool{}
	markers := map[*ast.Comment]bool{}
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			m := vocabMarkerRe.FindStringSubmatch(c.Text)
			if m == nil {
				continue
			}
			markers[c] = true
			line := fset.Position(c.Pos()).Line
			if strings.TrimSpace(m[2]) == "" {
				markerErrs = append(markerErrs, path+":"+strconv.Itoa(line)+": //vocab:ok needs a reason")
				continue
			}
			okLines[line] = true
			// A marker on its own line exempts the next line. A trailing marker (code first) exempts only its own.
			pos := fset.Position(c.Pos())
			if strings.TrimSpace(srcLines[line-1][:pos.Column-1]) == "" {
				okLines[line+1] = true
			}
		}
	}
	add := func(pos token.Pos, text string) {
		start := fset.Position(pos).Line
		for i, ln := range strings.Split(text, "\n") {
			for _, w := range vocabHits(ln) {
				if okLines[start+i] {
					continue
				}
				hits = append(hits, vocabHit{path, start + i, w, strings.TrimSpace(ln)})
			}
		}
	}
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			if !markers[c] {
				add(c.Pos(), c.Text)
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			add(x.Pos(), x.Name)
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				add(x.Pos(), x.Value)
			}
		}
		return true
	})
	return hits, markerErrs, nil
}

// vocabFiles returns the non-test Go files of the repo, in every nested module.
func vocabFiles(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, p := range goFiles(t) {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		skip := false
		for _, part := range strings.Split(p, "/") {
			if strings.HasPrefix(part, ".") || part == "testdata" {
				skip = true
			}
		}
		if !skip {
			out = append(out, p)
		}
	}
	return out
}

// vocabAllowlist reads vocab_allowlist.txt. Each line is "<path> <word> <count>". A "#" starts a comment.
func vocabAllowlist(t *testing.T) map[[2]string]int {
	t.Helper()
	list := map[[2]string]int{}
	f, err := os.Open("vocab_allowlist.txt")
	if err != nil {
		t.Fatalf("open allow-list: %v", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		n, err := strconv.Atoi(fields[len(fields)-1])
		if len(fields) != 3 || err != nil || n < 1 {
			t.Fatalf("allow-list line %q: want \"<path> <word> <count>\"", line)
		}
		list[[2]string{fields[0], fields[1]}] = n
	}
	return list
}

// TestNoHostVocabularyInGoFiles is check A1. See the top of this file.
func TestNoHostVocabularyInGoFiles(t *testing.T) {
	files := vocabFiles(t)
	if len(files) < 20 {
		t.Fatalf("scanned %d non-test Go files: the file list is broken, the guard proves nothing", len(files))
	}
	count := map[[2]string]int{}
	first := map[[2]string]vocabHit{}
	for _, path := range files {
		hits, markerErrs, err := vocabScan(path)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, e := range markerErrs {
			t.Error(e)
		}
		for _, h := range hits {
			k := [2]string{h.file, h.word}
			if count[k] == 0 {
				first[k] = h
			}
			count[k]++
		}
	}
	allow := vocabAllowlist(t)
	var keys [][2]string
	for k := range count {
		keys = append(keys, k)
	}
	for k := range allow {
		if _, ok := count[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	for _, k := range keys {
		got, want := count[k], allow[k]
		switch {
		case got > want:
			h := first[k]
			t.Errorf("%s:%d holds the host word %q (%s) %d time(s), the allow-list has %d: use a generic word, or add //vocab:ok <reason>\n\t%s",
				k[0], h.line, k[1], vocabBanned[k[1]], got, want, h.text)
		case got < want:
			t.Errorf("vocab_allowlist.txt: %s %s lists %d, found %d: lower the count or remove the line (the list only shrinks)", k[0], k[1], want, got)
		}
	}
}

// TestVocabMarkerScope pins the marker rules: a marker on its own line exempts the next line, and a trailing
// marker exempts only its own line.
func TestVocabMarkerScope(t *testing.T) {
	src := "package x\n\n" +
		"//vocab:ok reason one\n" + // line 3: own-line marker
		"var a = \"sweep\"\n" + // line 4: exempt
		"var b = \"sweep\" //vocab:ok reason two\n" + // line 5: trailing marker, exempt
		"var c = \"sweep\"\n" + // line 6: not exempt (a trailing marker does not reach down)
		"var d = \"sweep\" //vocab:ok\n" // line 7: marker with no reason
	path := filepath.Join(t.TempDir(), "x.go")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	hits, markerErrs, err := vocabScan(path)
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, h := range hits {
		lines = append(lines, h.line)
	}
	if len(lines) != 2 || lines[0] != 6 || lines[1] != 7 {
		t.Errorf("hit lines = %v, want [6 7]", lines)
	}
	if len(markerErrs) != 1 {
		t.Errorf("marker errors = %v, want 1", markerErrs)
	}
}
