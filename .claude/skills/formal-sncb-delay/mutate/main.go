// Command mutate proves the plain formal checks can still fail. For each entry in mutations.json it
// copies the module to a temp dir, replaces the entry's anchor once, runs the plain formal checks
// (`go test ./internal/sncb -run Formal`, no formal tag) and wants the named test to fail.
//
//	go run ./.claude/skills/formal-sncb-delay/mutate [-run REGEXP] [-p N]
//
// Exit 1 when any mutation is MISSED, is a BUILD ERROR, or has a stale anchor.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const list = ".claude/skills/formal-sncb-delay/mutations.json"

type mutation struct {
	Name     string `json:"name"`
	Property int    `json:"property"`
	File     string `json:"file"`
	Old      string `json:"old"`
	New      string `json:"new"`
	Expect   string `json:"expect"` // regexp of the Formal test that must fail
}

type verdict string

const (
	caught     verdict = "CAUGHT"
	missed     verdict = "MISSED"
	buildError verdict = "BUILD ERROR"
	stale      verdict = "STALE ANCHOR"
)

type result struct {
	verdict verdict
	detail  string
}

var failLine = regexp.MustCompile(`(?m)^\s*--- FAIL: (\S+)`)

func main() {
	run := flag.String("run", "", "only mutations whose name matches this regexp")
	par := flag.Int("p", max(1, runtime.NumCPU()/2), "mutations to test at once")
	flag.Parse()
	filter, err := regexp.Compile(*run)
	if err != nil {
		fatal(err)
	}
	root, err := moduleRoot()
	if err != nil {
		fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, list))
	if err != nil {
		fatal(err)
	}
	var all []mutation
	if err := json.Unmarshal(raw, &all); err != nil {
		fatal(fmt.Errorf("%s: %v", list, err))
	}
	var todo []mutation
	for _, m := range all {
		if filter.MatchString(m.Name) {
			todo = append(todo, m)
		}
	}
	if len(todo) == 0 {
		fatal(fmt.Errorf("no mutation matches -run %q", *run))
	}

	start := time.Now()
	// A suite that already fails would count every mutation as caught.
	if out, code := formalChecks(root, nil); code != 0 {
		fatal(fmt.Errorf("the plain formal checks fail on the unmutated tree; fix them first:\n%s", tail(out)))
	}

	results := make([]result, len(todo))
	var wg sync.WaitGroup
	var mu sync.Mutex
	sem := make(chan struct{}, *par)
	for i, m := range todo {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r := try(root, m)
			results[i] = r
			mu.Lock()
			fmt.Printf("%-12s P%d %s%s\n", r.verdict, m.Property, m.Name, r.detail)
			mu.Unlock()
		}()
	}
	wg.Wait()

	bad := 0
	for i, r := range results {
		if r.verdict != caught {
			if bad == 0 {
				fmt.Println("\nnot caught:")
			}
			bad++
			fmt.Printf("  %s: %s\n", r.verdict, todo[i].Name)
		}
	}
	fmt.Printf("\n%d of %d mutations caught in %s\n", len(todo)-bad, len(todo), time.Since(start).Round(time.Second))
	if bad > 0 {
		os.Exit(1)
	}
}

func try(root string, m mutation) result {
	src, err := os.ReadFile(filepath.Join(root, m.File))
	if err != nil {
		return result{stale, ": " + err.Error()}
	}
	if n := bytes.Count(src, []byte(m.Old)); n != 1 {
		what := "anchor not found"
		if n > 1 {
			what = fmt.Sprintf("anchor occurs %d times", n)
		}
		return result{stale, fmt.Sprintf(": %s in %s: covered code changed; recheck property %d, update the mutation", what, m.File, m.Property)}
	}
	expect, err := regexp.Compile("^(?:" + m.Expect + ")$")
	if err != nil {
		return result{buildError, ": expect: " + err.Error()}
	}
	out, code := formalChecks(root, func(dir string) error {
		mutated := bytes.Replace(src, []byte(m.Old), []byte(m.New), 1)
		return os.WriteFile(filepath.Join(dir, m.File), mutated, 0o644)
	})
	var failed []string
	hit := false
	for _, f := range failLine.FindAllStringSubmatch(out, -1) {
		name, _, _ := strings.Cut(f[1], "/")
		failed = append(failed, f[1])
		hit = hit || expect.MatchString(name)
	}
	switch {
	case code == 0:
		return result{missed, ""}
	case len(failed) == 0:
		// A mutation that does not compile proves nothing about the checks.
		return result{buildError, "\n" + tail(out)}
	case !hit:
		return result{missed, fmt.Sprintf(": only %s failed, not %s", strings.Join(failed, ", "), m.Expect)}
	}
	return result{caught, ""}
}

// formalChecks copies the module, applies edit to the copy, and runs the plain formal checks there.
func formalChecks(root string, edit func(dir string) error) (string, int) {
	dir, err := os.MkdirTemp("", "sncb-mutate-")
	if err != nil {
		return err.Error(), -1
	}
	defer os.RemoveAll(dir)
	if err := copyModule(root, dir); err != nil {
		return err.Error(), -1
	}
	if edit != nil {
		if err := edit(dir); err != nil {
			return err.Error(), -1
		}
	}
	cmd := exec.Command("go", "test", "./internal/sncb", "-run", "Formal", "-count=1")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return string(out), exit.ExitCode()
		}
		return string(out) + err.Error(), -1
	}
	return string(out), 0
}

// copyModule skips .git, node_modules and the fuzz corpus: a stray corpus file runs as a seed.
func copyModule(root, dir string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" || rel == filepath.Join("internal", "sncb", "testdata", "fuzz") {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dir, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, rel), data, 0o644)
	})
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod above the working directory")
		}
		dir = parent
	}
}

func tail(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return "    " + strings.Join(lines[max(0, len(lines)-12):], "\n    ")
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "mutate:", err)
	os.Exit(2)
}
