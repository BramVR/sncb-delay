// Runs the CLI offline for scripts/site-examples.ts, which builds the site's examples from its stdout.
// Usage: go run ./scripts/site-run < request.json   (from the repo root)
//
// The request lists runs in order; each prints its stdout under its name. Recorded iRail responses
// answer every request and the Infrabel points URL is served from test/fixtures/infrabel/points.json.
// Runs with cached set share one temp store per process (fill it with an ingest run first); the
// others see an empty store. stdinFrom pipes an earlier run's stdout into `-`.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/BramVR/sncb-delay/internal/sncb"
)

type request struct {
	Now  string `json:"now"`
	Runs []struct {
		Name      string   `json:"name"`
		Argv      []string `json:"argv"`
		StdinFrom string   `json:"stdinFrom"`
		Cached    bool     `json:"cached"`
	} `json:"runs"`
}

type response struct {
	Runs  map[string]string `json:"runs"`
	Facts struct {
		TicketTypes         []string `json:"ticketTypes"`
		CompensationURLNL   string   `json:"compensationUrlNl"`
		DelayCertificateURL string   `json:"delayCertificateUrl"`
	} `json:"facts"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "site-run:", err)
		os.Exit(1)
	}
}

func run() error {
	var req request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		return err
	}
	now, err := time.Parse(time.RFC3339, req.Now)
	if err != nil {
		return err
	}
	fixtures, err := filepath.Abs("test/fixtures")
	if err != nil {
		return err
	}
	points := "@infrabel/points.json"
	fetch, err := sncb.FixtureFetch(fixtures, map[string]sncb.Served{sncb.PointsURL: {Status: 200, Body: &points}}, true)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "sncb-delay-site-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	var res response
	res.Runs = map[string]string{}
	for _, r := range req.Runs {
		stdin, ok := res.Runs[r.StdinFrom]
		if r.StdinFrom != "" && !ok {
			return fmt.Errorf("run %q: stdinFrom %q has not run yet", r.Name, r.StdinFrom)
		}
		deps := sncb.Deps{
			Fetch: fetch,
			ReadInput: func(p string) (string, error) {
				if p != "-" {
					return "", fmt.Errorf("site-run reads only stdin, not %s", p)
				}
				return stdin, nil
			},
			Now: func() int64 { return now.UnixMilli() },
			// A path that does not exist reads as "nothing cached".
			StoreDir: filepath.Join(tmp, "none"),
		}
		if r.Cached {
			deps.StoreDir = filepath.Join(tmp, "cached")
		}
		var out bytes.Buffer
		sncb.Main(r.Argv, deps, &out)
		res.Runs[r.Name] = out.String()
	}
	res.Facts.TicketTypes = sncb.TicketTypes
	res.Facts.CompensationURLNL = sncb.CompensationURLNL
	res.Facts.DelayCertificateURL = sncb.DelayCertificateURL
	return json.NewEncoder(os.Stdout).Encode(res)
}
