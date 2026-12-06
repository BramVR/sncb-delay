package sncb

// Replays testdata/golden/scenarios.json: every scenario of the original TypeScript test suite, with
// the exact stdout and exit code the TypeScript CLI printed. Run `go test ./... -update` to rewrite
// the expected output after an intended behavior change.

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite golden files")

type servedResponse struct {
	Status int     `json:"status"`
	Body   *string `json:"body"`
}

type goldenStep struct {
	Name   string                    `json:"name"`
	Args   []string                  `json:"args"`
	Dump   bool                      `json:"dump"`
	Now    string                    `json:"now"`
	Irail  *bool                     `json:"irail"`
	Served map[string]servedResponse `json:"served"`
	Stdin  *string                   `json:"stdin"`
	Files  map[string]string         `json:"files"`
}

type goldenGroup struct {
	Name  string       `json:"name"`
	Steps []goldenStep `json:"steps"`
}

const goldenNow = "2026-12-06T09:00:00+01:00"

func fixturesDir(t *testing.T) string {
	dir, err := filepath.Abs("../../test/fixtures")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func readFixture(t *testing.T, ref string) string {
	if !strings.HasPrefix(ref, "@") {
		return ref
	}
	b, err := os.ReadFile(filepath.Join(fixturesDir(t), ref[1:]))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type fetchCall struct{ url, userAgent string }

// fixtureFetch serves `served` first, then recorded iRail responses by URL (unless irail is false).
func fixtureFetch(t *testing.T, served map[string]servedResponse, irail bool, calls *[]fetchCall) Fetch {
	var requests map[string]string
	b, err := os.ReadFile(filepath.Join(fixturesDir(t), "irail/requests.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &requests); err != nil {
		t.Fatal(err)
	}
	byURL := map[string]string{}
	for name, u := range requests {
		byURL[u] = name
	}
	return func(u string, headers map[string]string) (*Response, error) {
		if calls != nil {
			*calls = append(*calls, fetchCall{u, headers["User-Agent"]})
		}
		if r, ok := served[u]; ok {
			body := ""
			if r.Body != nil {
				body = readFixture(t, *r.Body)
			}
			return &Response{r.Status, io.NopCloser(strings.NewReader(body))}, nil
		}
		name, ok := byURL[u]
		if !ok || !irail {
			return nil, errors.New("unmapped iRail request in test: " + u)
		}
		return &Response{200, io.NopCloser(strings.NewReader(readFixture(t, "@irail/"+name+".json")))}, nil
	}
}

func dumpStore(t *testing.T, store string) string {
	var out []string
	entries, err := os.ReadDir(filepath.Join(store, "days"))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	for _, name := range names {
		gz, err := os.ReadFile(filepath.Join(store, "days", name))
		if err != nil {
			t.Fatal(err)
		}
		text, err := gunzip(gz)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, "== days/"+name, string(text))
	}
	points, err := os.ReadFile(filepath.Join(store, "points.json"))
	if err != nil {
		t.Fatal(err)
	}
	out = append(out, "== points.json", string(points))
	return strings.Join(out, "\n") + "\n"
}

func epochMs(t *testing.T, iso string) int64 {
	if iso == "" {
		iso = goldenNow
	}
	parsed, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.UnixMilli()
}

func firstDifference(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < max(len(w), len(g)); i++ {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			return fmt.Sprintf("line %d:\n  want %q\n  got  %q", i+1, wl, gl)
		}
	}
	return "lengths differ"
}

func TestGolden(t *testing.T) {
	text, err := os.ReadFile("testdata/golden/scenarios.json")
	if err != nil {
		t.Fatal(err)
	}
	var groups []goldenGroup
	if err := json.Unmarshal(text, &groups); err != nil {
		t.Fatal(err)
	}
	fix := fixturesDir(t)
	for _, group := range groups {
		t.Run(group.Name, func(t *testing.T) {
			tmp := t.TempDir()
			store := filepath.Join(tmp, "store")
			expand := strings.NewReplacer("$FIX", fix, "$STORE", store, "$TMP", tmp)
			unexpand := func(s string) string {
				return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(s, store, "$STORE"), tmp, "$TMP"), fix, "$FIX")
			}
			for _, step := range group.Steps {
				for name, content := range step.Files {
					path := filepath.Join(tmp, name)
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						t.Fatal(err)
					}
					var data []byte
					if literal, ok := strings.CutPrefix(content, "@gzip:"); ok {
						var b bytes.Buffer
						w := gzip.NewWriter(&b)
						w.Write([]byte(literal))
						w.Close()
						data = b.Bytes()
					} else {
						data = []byte(readFixture(t, content))
					}
					if err := os.WriteFile(path, data, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				var got string
				if step.Dump {
					got = unexpand(dumpStore(t, store))
				} else {
					args := make([]string, len(step.Args))
					for i, a := range step.Args {
						args[i] = expand.Replace(a)
					}
					stdin := ""
					if step.Stdin != nil {
						stdin = expand.Replace(*step.Stdin)
					}
					now := epochMs(t, step.Now)
					deps := Deps{
						Fetch: fixtureFetch(t, step.Served, step.Irail == nil || *step.Irail, nil),
						ReadInput: func(p string) (string, error) {
							if p == "-" {
								return stdin, nil
							}
							return readInput(p)
						},
						Now:      func() int64 { return now },
						StoreDir: store,
					}
					var stdout bytes.Buffer
					code := Main(args, deps, &stdout)
					got = fmt.Sprintf("exit %d\n%s", code, unexpand(stdout.String()))
				}
				path := filepath.Join("testdata/golden", group.Name, step.Name+".out")
				if *update {
					if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
						t.Fatal(err)
					}
					continue
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if got != string(want) {
					t.Errorf("%s/%s differs from the TypeScript output at %s", group.Name, step.Name, firstDifference(string(want), got))
				}
			}
		})
	}
}
