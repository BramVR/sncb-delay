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
// <!-- golden: GROUP/NAME.out --> (a path under testdata/golden), and the paragraph right above
// the marker cites it ("golden `NAME.out`"). The test parses only the block after each marker, so
// a fence elsewhere, nested in a list item or not, can never hide or shift a cited block (#40).
// The block must be that golden's stdout, byte for byte, so a behavior change that rewrites the
// golden with -update also fails here until the README shows the new output.
var (
	goldenMarker     = regexp.MustCompile(`^<!-- golden: ([\w.-]+/[\w.-]+\.out) -->$`)
	goldenMarkerLike = regexp.MustCompile(`(?i)<!--\s*golden[\s:]+[^\s>]*\.out\s*-->`) // may wrap: matched on the whole text
	atxHeading       = regexp.MustCompile(`^ {0,3}#{1,6}(\s|$)`)
	// Any run of backticks, a link around the code span, and prose whitespace (a no-break space,
	// one line break, never a blank line) around the name or inside the code span, still cite.
	goldenMention = regexp.MustCompile("golden" + inlineSpace + "\\[?`+" + inlineSpace + "([\\w.-]+\\.out)" + inlineSpace + "`+")
	exitMention   = regexp.MustCompile(`\bexit` + inlineSpace + `(\d+)\b`)
)

const inlineSpace = `[ \t\p{Zs}]*\n?[ \t\p{Zs}]*`

func TestReadmeExamplesMatchGoldens(t *testing.T) {
	for _, err := range checkGoldenCitations("../../README.md", "testdata/golden") {
		t.Error(err)
	}
}

// checkGoldenCitations binds each marker to the citation in the paragraph right above it and
// compares the marked block with the golden's stdout. It reports a citation no marker claims, a
// marker with no citation or no block under it, a malformed marker, an exit code the paragraph
// gets wrong, and drift.
func checkGoldenCitations(doc, goldenDir string) []error {
	raw, err := os.ReadFile(doc)
	if err != nil {
		return []error{err}
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	lineStart := make([]int, len(lines)+1) // lineStart[len(lines)] is one past the end
	for i, line := range lines {
		lineStart[i+1] = lineStart[i] + len(line) + 1
	}
	name := filepath.Base(doc)
	lineAt := func(offset int) int { return strings.Count(text[:offset], "\n") + 1 }
	var errs []error
	fail := func(line int, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s:%d: %s", name, line, fmt.Sprintf(format, args...)))
	}

	// A citation may wrap across lines, so match it on the whole text.
	mentions := goldenMention.FindAllStringSubmatchIndex(text, -1)
	claimed := make([]bool, len(mentions))
	markerLike := map[int]bool{}
	for _, m := range goldenMarkerLike.FindAllStringIndex(text, -1) {
		markerLike[lineAt(m[0])-1] = true
	}
	checked := 0
	for i, line := range lines {
		if !markerLike[i] {
			continue
		}
		m := goldenMarker.FindStringSubmatch(line)
		if m == nil {
			fail(i+1, "malformed golden marker %q; write <!-- golden: GROUP/NAME.out --> alone on its line, unindented", line)
			continue
		}
		path := m[1]
		// The paragraph right above the marker: the nearest run of prose lines. A fence or heading
		// line ends it, so a block or section between the citation and the marker breaks the pair.
		pEnd := i
		for pEnd > 0 && strings.TrimSpace(lines[pEnd-1]) == "" {
			pEnd--
		}
		pStart := pEnd
		for pStart > 0 && isProse(lines[pStart-1]) {
			pStart--
		}
		var cites []int
		for k, c := range mentions {
			if c[0] >= lineStart[pStart] && c[1] <= lineStart[pEnd] {
				cites = append(cites, k)
				claimed[k] = true
			}
		}
		if len(cites) != 1 {
			fail(i+1, "marker %s: the paragraph right above it must cite exactly one golden, (golden `%s`), found %d", path, filepath.Base(path), len(cites))
			continue
		}
		cite := mentions[cites[0]]
		if cited := text[cite[2]:cite[3]]; cited != filepath.Base(path) {
			fail(i+1, "marker names %s, the paragraph above it cites golden %s", path, cited)
			continue
		}
		// Flush left: an indented opener strips that indent from the rendered block.
		f, ok := fence{}, false
		if i+1 < len(lines) && strings.TrimLeft(lines[i+1], " ") == lines[i+1] {
			f, ok = openFence(lines[i+1])
		}
		if !ok {
			fail(i+1, "marker %s: the next line must open a fenced block, unindented", path)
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
		if e := exitMention.FindStringSubmatch(text[lineStart[pStart]:lineStart[pEnd]]); e != nil && "exit "+e[1] != exit {
			fail(pStart+1, "says exit %s, %s records %q", e[1], path, exit)
		}
		checked++
	}
	for k, c := range mentions {
		if !claimed[k] {
			fail(lineAt(c[0]), "cites golden %s with no marker; put <!-- golden: GROUP/%s --> on the line right before its block", text[c[2]:c[3]], text[c[2]:c[3]])
		}
	}
	if checked == 0 && len(errs) == 0 {
		errs = append(errs, fmt.Errorf("%s: no golden marker; a cited example sits under <!-- golden: GROUP/NAME.out -->", name))
	}
	return errs
}

// isProse: not blank, not a heading, and no fence run anywhere, so a fence behind any container
// prefix (a list item, a quote) ends the paragraph. Prose with a literal ``` fails closed.
func isProse(line string) bool {
	return strings.TrimSpace(line) != "" && !atxHeading.MatchString(line) &&
		!strings.Contains(line, "```") && !strings.Contains(line, "~~~")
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
		{"marker, no citation", "<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "found 0"},
		{"marker, no block", cited + "<!-- golden: g/x.out -->\n\n```text\na\nb\n```\n", "next line must open a fenced block"},
		{"block never closed", cited + "<!-- golden: g/x.out -->\n```text\na\nb\n", "never closed"},
		{"malformed marker", cited + "  <!-- golden: g/x.out -->\n```text\na\nb\n```\n", "malformed golden marker"},
		{"marker names another golden", "Refused (golden `y.out`):\n\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "paragraph above it cites golden y.out"},
		{"missing golden", "Refused (golden `z.out`):\n\n<!-- golden: g/z.out -->\n```text\na\n```\n", "marker names g/z.out"},
		{"wrong exit", "Refused (golden `x.out`, exit 0):\n\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "says exit 0"},
		{"no marker at all", "Nothing cited here.\n", "no golden marker"},
		{"crlf", strings.ReplaceAll(cited+"<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "\n", "\r\n"), ""},
		{"exit before citation", "Refused (exit 0, golden `x.out`):\n\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "says exit 0"},
		{"exit wraps", "Refused, exit\n0 (golden `x.out`):\n\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "says exit 0"},
		{"double backticks, no marker", "Refused (golden ``x.out``):\n\n```text\na\nb\n```\n", "cites golden x.out with no marker"},
		{"no-break space, no marker", "Refused (golden\u00a0`x.out`):\n\n```text\na\nb\n```\n", "cites golden x.out with no marker"},
		{"marker-like comment", cited + "<!-- golden: g/x.out -->\n```text\na\nb\n```\n\n<!--  golden: g/x.out -->\n", "malformed golden marker"},
		{"two citations, one paragraph", "Refused (golden `x.out`), also golden `x.out`:\n\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "found 2"},
		// Review of #40: a later marker under its own heading must not claim an earlier citation
		// whose drifted block has no marker.
		{"marker right after a drifted block", cited + "```text\na\nc\n```\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "found 0"},
		{"output fence right before the citation", "```text\nexit 0\n```\n" + cited + "<!-- golden: g/x.out -->\n```text\na\nb\n```\n", ""},
		{"heading between citation and marker", cited + "### Copy\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "found 0"},
		{"code span wraps, no marker", "Refused (golden ``\nx.out\n``):\n\n```text\na\nb\n```\n", "cites golden x.out with no marker"},
		{"blank line is no citation", "Refused, golden\n\n`x.out`.\n", "no golden marker"},
		{"multiline marker-like comment", cited + "<!-- golden: g/x.out -->\n```text\na\nb\n```\n\n<!--\ngolden: g/x.out -->\n", "malformed golden marker"},
		// Review 3 of #40: an unclosed fence in a list item ends at the item and shows its drift.
		{"unclosed list fence before the marker", cited + "- ```text\n  a\n  c\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "found 0"},
		{"comment that is not a marker", "<!-- Golden fixtures for the examples below are offline. -->\n" + cited + "<!-- golden: g/x.out -->\n```text\na\nb\n```\n", ""},
		{"wrapped line starting with #", "Refused, see\n#40 (golden `x.out`):\n\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", ""},
		{"indented opener", cited + "<!-- golden: g/x.out -->\n  ```text\na\nb\n```\n", "unindented"},
		{"missing colon marker", cited + "<!-- golden: g/x.out -->\n```text\na\nb\n```\n\n<!-- golden g/x.out -->\n", "malformed golden marker"},
		// Review 4 of #40.
		{"linked citation", "Refused (golden [`x.out`](g/x.out)):\n\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", ""},
		{"linked citation, no marker", "Refused (golden [`x.out`](g/x.out)):\n\n```text\na\nc\n```\n", "cites golden x.out with no marker"},
		{"prose comment naming a golden", "<!-- Golden x.out is regenerated after changes to claim. -->\n" + cited + "<!-- golden: g/x.out -->\n```text\na\nb\n```\n", ""},
		{"later marker claims earlier citation", cited + "```text\na\nc\n```\n\n### Reference copy\n\n<!-- golden: g/x.out -->\n```text\na\nb\n```\n", "found 0"},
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
