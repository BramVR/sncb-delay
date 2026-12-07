package sncb

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// README examples cite their golden ("golden `NAME.out`"). The fenced block right after such a
// paragraph must be that golden's stdout, byte for byte, so a behavior change that rewrites the
// golden with -update also fails here until the README shows the new output.
var readmeGolden = regexp.MustCompile("golden `([\\w.-]+\\.out)`")

func TestReadmeExamplesMatchGoldens(t *testing.T) {
	text, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(text), "\n")
	checked := 0
	for i := 0; i < len(lines); i++ {
		if f, ok := openFence(lines[i]); ok { // a block no citation introduced: skip its content
			for i+1 < len(lines) && !f.closedBy(lines[i+1]) {
				i++
			}
			i++
			continue
		}
		// A paragraph may wrap: read it whole, joining its lines with spaces.
		start := i
		for i < len(lines) && lines[i] != "" && !isFence(lines[i]) {
			i++
		}
		para := strings.Join(lines[start:i], " ")
		names := readmeGolden.FindAllStringSubmatch(para, -1)
		fence := i
		for fence < len(lines) && lines[fence] == "" {
			fence++
		}
		if len(names) != 1 || fence == i || fence >= len(lines) || !isFence(lines[fence]) {
			continue // no block of its own: a golden cited in prose only
		}
		f, _ := openFence(lines[fence])
		at := start + 1 // README line number of the citing paragraph
		end := fence + 1
		for end < len(lines) && !f.closedBy(lines[end]) {
			end++
		}
		block := strings.Join(lines[fence+1:end], "\n") + "\n"
		i = end
		name := names[0][1]
		paths, _ := filepath.Glob(filepath.Join("testdata", "golden", "*", name))
		if len(paths) != 1 {
			t.Errorf("README.md:%d cites golden %s: want exactly one testdata/golden/*/%s, found %d", at, name, name, len(paths))
			continue
		}
		golden, err := os.ReadFile(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		exit, stdout, _ := strings.Cut(string(golden), "\n")
		if block != stdout {
			t.Errorf("README.md:%d: the block after this paragraph is not %s; paste its stdout (after the %q line) into README.md\n%s",
				at, paths[0], exit, firstDiff(stdout, block))
		}
		if m := regexp.MustCompile(`\bexit (\d)\b`).FindStringSubmatch(para); m != nil && "exit "+m[1] != exit {
			t.Errorf("README.md:%d says exit %s, %s records %q", at, m[1], paths[0], exit)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no README example cites a golden; the pattern golden `NAME.out` before a fenced block changed?")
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

func isFence(line string) bool { _, ok := openFence(line); return ok }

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
		if opens := isFence(tc.line); opens != tc.opens {
			t.Errorf("isFence(%q) = %v, want %v", tc.line, opens, tc.opens)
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
