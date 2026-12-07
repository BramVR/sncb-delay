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
	for i, line := range lines {
		names := readmeGolden.FindAllStringSubmatch(line, -1)
		if len(names) != 1 || i+2 >= len(lines) || lines[i+1] != "" || !strings.HasPrefix(lines[i+2], "```") {
			continue // no block of its own: a golden cited in prose only
		}
		end := i + 3
		for end < len(lines) && lines[end] != "```" {
			end++
		}
		block := strings.Join(lines[i+3:end], "\n") + "\n"
		name := names[0][1]
		paths, _ := filepath.Glob(filepath.Join("testdata", "golden", "*", name))
		if len(paths) != 1 {
			t.Errorf("README.md:%d cites golden %s: want exactly one testdata/golden/*/%s, found %d", i+1, name, name, len(paths))
			continue
		}
		golden, err := os.ReadFile(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		exit, stdout, _ := strings.Cut(string(golden), "\n")
		if block != stdout {
			t.Errorf("README.md:%d: the block after this line is not %s; paste its stdout (after the %q line) into README.md\n%s",
				i+1, paths[0], exit, firstDiff(stdout, block))
		}
		if m := regexp.MustCompile(`\bexit (\d)\b`).FindStringSubmatch(line); m != nil && "exit "+m[1] != exit {
			t.Errorf("README.md:%d says exit %s, %s records %q", i+1, m[1], paths[0], exit)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no README example cites a golden; the pattern golden `NAME.out` before a fenced block changed?")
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
