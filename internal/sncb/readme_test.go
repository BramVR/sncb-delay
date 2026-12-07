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
		if strings.HasPrefix(lines[i], "```") { // a block no citation introduced: skip its content
			for open := lines[i]; i+1 < len(lines) && !closesFence(lines[i+1], open); i++ {
			}
			i++
			continue
		}
		// A paragraph may wrap: read it whole, joining its lines with spaces.
		start := i
		for i < len(lines) && lines[i] != "" && !strings.HasPrefix(lines[i], "```") {
			i++
		}
		para := strings.Join(lines[start:i], " ")
		names := readmeGolden.FindAllStringSubmatch(para, -1)
		fence := i
		for fence < len(lines) && lines[fence] == "" {
			fence++
		}
		if len(names) != 1 || fence == i || fence >= len(lines) || !strings.HasPrefix(lines[fence], "```") {
			continue // no block of its own: a golden cited in prose only
		}
		at := start + 1 // README line number of the citing paragraph
		end := fence + 1
		for end < len(lines) && !closesFence(lines[end], lines[fence]) {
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

// closesFence: a run of backticks at least as long as the opener's closes its block (CommonMark).
func closesFence(line, open string) bool {
	run := len(open) - len(strings.TrimLeft(open, "`"))
	return len(line) >= run && strings.Trim(line, "`") == ""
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
