package sncb

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A README example that shows a golden's output sits right under a marker line naming it,
// <!-- golden: GROUP/NAME.out --> (a path under testdata/golden), and the prose before it cites it
// ("golden `NAME.out`"). The test parses only the block after each marker, so a fence elsewhere,
// nested in a list item or not, can never hide or shift a cited block (#40). The block must be
// that golden's stdout, byte for byte, so a behavior change that rewrites the golden with -update
// also fails here until the README shows the new output.
var (
	goldenMarker  = regexp.MustCompile(`^<!-- golden: ([\w.-]+/[\w.-]+\.out) -->$`)
	goldenMention = regexp.MustCompile("golden\\s+`([\\w.-]+\\.out)`")
	exitMention   = regexp.MustCompile(`\bexit (\d+)\b`)
)

func TestReadmeExamplesMatchGoldens(t *testing.T) {
	for _, err := range checkGoldenCitations("../../README.md", "testdata/golden") {
		t.Error(err)
	}
}

// checkGoldenCitations pairs each prose citation with the next marker and compares the marked
// block with the golden's stdout. It reports a citation with no marker, a marker with no citation
// or no block under it, a malformed marker, an exit code the prose gets wrong, and drift.
func checkGoldenCitations(doc, goldenDir string) []error {
	raw, err := os.ReadFile(doc)
	if err != nil {
		return []error{err}
	}
	text := string(raw)
	lines := strings.Split(text, "\n")
	name := filepath.Base(doc)
	lineAt := func(offset int) int { return strings.Count(text[:offset], "\n") + 1 }
	var errs []error
	fail := func(line int, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s:%d: %s", name, line, fmt.Sprintf(format, args...)))
	}

	// A citation may wrap across lines, so match it on the whole text.
	mentions := goldenMention.FindAllStringSubmatchIndex(text, -1)
	offset, checked := 0, 0
	for i, line := range lines {
		lineStart := offset
		offset += len(line) + 1
		if !strings.Contains(line, "<!-- golden") {
			continue
		}
		m := goldenMarker.FindStringSubmatch(line)
		if m == nil {
			fail(i+1, "malformed golden marker %q; write <!-- golden: GROUP/NAME.out --> alone on its line, unindented", line)
			continue
		}
		path := m[1]
		// The citation for this marker is the one right before it, after any earlier marker.
		var cites [][]int
		for len(mentions) > 0 && mentions[0][0] < lineStart {
			cites = append(cites, mentions[0])
			mentions = mentions[1:]
		}
		for _, c := range cites[:max(len(cites)-1, 0)] {
			fail(lineAt(c[0]), "cites golden %s with no marker; put <!-- golden: GROUP/%s --> on the line right before its block", text[c[2]:c[3]], text[c[2]:c[3]])
		}
		if len(cites) == 0 {
			fail(i+1, "marker %s has no citation before it; say (golden `%s`) in the prose that introduces the block", path, filepath.Base(path))
			continue
		}
		cite := cites[len(cites)-1]
		if cited := text[cite[2]:cite[3]]; cited != filepath.Base(path) {
			fail(i+1, "marker names %s, the prose before it cites golden %s", path, cited)
			continue
		}
		f, ok := fence{}, false
		if i+1 < len(lines) {
			f, ok = openFence(lines[i+1])
		}
		if !ok {
			fail(i+1, "marker %s: the next line must open a fenced block", path)
			continue
		}
		end := i + 2
		for end < len(lines) && !f.closedBy(lines[end]) {
			end++
		}
		if end == len(lines) {
			fail(i+2, "the block under marker %s is never closed", path)
			continue
		}
		golden, err := os.ReadFile(filepath.Join(goldenDir, path))
		if err != nil {
			fail(i+1, "marker names %s: %v", path, err)
			continue
		}
		exit, stdout, _ := strings.Cut(string(golden), "\n")
		block := strings.Join(lines[i+2:end], "\n") + "\n"
		if block != stdout {
			fail(i+2, "the block under this marker is not %s; paste its stdout (after the %q line) into %s\n%s",
				path, exit, name, firstDiff(stdout, block))
		}
		if e := exitMention.FindStringSubmatch(text[cite[0]:lineStart]); e != nil && "exit "+e[1] != exit {
			fail(lineAt(cite[0]), "says exit %s, %s records %q", e[1], path, exit)
		}
		checked++
	}
	for _, c := range mentions {
		fail(lineAt(c[0]), "cites golden %s with no marker; put <!-- golden: GROUP/%s --> on the line right before its block", text[c[2]:c[3]], text[c[2]:c[3]])
	}
	if checked == 0 && len(errs) == 0 {
		errs = append(errs, fmt.Errorf("%s: no golden marker; a cited example sits under <!-- golden: GROUP/NAME.out -->", name))
	}
	return errs
}

// The cases each doc must fail or pass, against a one-golden fixture (exit 3, stdout "a\nb\n").
func TestGoldenCitationFailures(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "g"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "g", "x.out"), []byte("exit 3\na\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const cited = "Refused (golden `x.out`, exit 3):\n\n"
	for _, tc := range []struct{ name, doc, want string }{
		{"match", cited + "<!-- golden: g/x.out -->\n```text\na\nb\n```\n", ""},
		{"citation wraps", "Refused (golden\n`x.out`):\n\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", ""},
		{"drift", cited + "<!-- golden: g/x.out -->\n```text\na\nc\n```\n", "is not g/x.out"},
		// #40: the list item's closer is valid CommonMark (2 spaces into the item) but 4 from the
		// margin; a whole-file fence scan never saw it close and skipped the cited block's drift.
		{"nested fence before drift", "- Run:\n\n  ```sh\n  cmd\n    ```\n\n" + cited + "<!-- golden: g/x.out -->\n```text\na\nc\n```\n", "is not g/x.out"},
		{"citation, no marker", cited + "```text\na\nb\n```\n", "cites golden x.out with no marker"},
		{"marker, no citation", "<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "has no citation"},
		{"marker, no block", cited + "<!-- golden: g/x.out -->\n\n```text\na\nb\n```\n", "next line must open a fenced block"},
		{"block never closed", cited + "<!-- golden: g/x.out -->\n```text\na\nb\n", "never closed"},
		{"malformed marker", cited + "  <!-- golden: g/x.out -->\n```text\na\nb\n```\n", "malformed golden marker"},
		{"marker names another golden", "Refused (golden `y.out`):\n\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "prose before it cites golden y.out"},
		{"missing golden", "Refused (golden `z.out`):\n\n<!-- golden: g/z.out -->\n```text\na\n```\n", "marker names g/z.out"},
		{"wrong exit", "Refused (golden `x.out`, exit 0):\n\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "says exit 0"},
		{"no marker at all", "Nothing cited here.\n", "no golden marker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := filepath.Join(dir, "DOC.md")
			if err := os.WriteFile(doc, []byte(tc.doc), 0o644); err != nil {
				t.Fatal(err)
			}
			errs := checkGoldenCitations(doc, dir)
			if tc.want == "" {
				for _, err := range errs {
					t.Errorf("unexpected: %v", err)
				}
				return
			}
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), tc.want) {
				t.Errorf("want a first error containing %q, got %v", tc.want, errs)
			}
		})
	}
}

// fence is an open fenced code block, recognized by CommonMark's rules (spec 0.31.2, 4.5): up to 3
// spaces of indent, then 3 or more backticks or tildes; a backtick opener's info string has no
// backtick. A guessed rule ("starts with ```") failed four reviews in a row.
type fence struct {
	char byte
	n    int
}

// fenceRun splits off up to 3 spaces of indent and the run of one fence character.
func fenceRun(line string) (char byte, n int, rest string, ok bool) {
	s := strings.TrimLeft(line, " ")
	if len(line)-len(s) > 3 || s == "" || (s[0] != '`' && s[0] != '~') {
		return 0, 0, "", false
	}
	rest = strings.TrimLeft(s, s[:1])
	return s[0], len(s) - len(rest), rest, true
}

func openFence(line string) (fence, bool) {
	c, n, rest, ok := fenceRun(line)
	if !ok || n < 3 || (c == '`' && strings.Contains(rest, "`")) {
		return fence{}, false
	}
	return fence{c, n}, true
}

// closedBy: the same character, at least as many, then only spaces or tabs.
func (f fence) closedBy(line string) bool {
	c, n, rest, ok := fenceRun(line)
	return ok && c == f.char && n >= f.n && strings.Trim(rest, " \t") == ""
}

func TestReadmeFenceRules(t *testing.T) {
	for _, tc := range []struct {
		open, line    string
		opens, closes bool
	}{
		{"```", "```json", true, false},
		{"```", "````inline code````", false, false}, // backticks in a backtick info string: not a fence
		{"```", "~~~", true, false},                  // a tilde run never closes a backtick fence
		{"````", "```", true, false},                 // shorter than the opener
		{"````", "  ````", true, true},               // indented closer
		{"````", "````  \t", true, true},             // trailing whitespace
		{"```", "``` x", true, false},                // trailing text
		{"```", "    ```", false, false},             // 4 spaces: indented code, not a fence
		{"~~~", "~~~~", true, true},
	} {
		f, _ := openFence(tc.open)
		if _, opens := openFence(tc.line); opens != tc.opens {
			t.Errorf("openFence(%q) opens = %v, want %v", tc.line, opens, tc.opens)
		}
		if closes := f.closedBy(tc.line); closes != tc.closes {
			t.Errorf("fence %q closedBy(%q) = %v, want %v", tc.open, tc.line, closes, tc.closes)
		}
	}
}

func firstDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range max(len(w), len(g)) {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			return fmt.Sprintf("first difference at block line %d:\n  golden: %s\n  README: %s", i+1, wl, gl)
		}
	}
	return ""
}
