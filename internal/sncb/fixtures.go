package sncb

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Helpers for the scripts/ tools. FixtureFetch and ReadFixture are also the tests' offline replay, so
// the site examples (scripts/site-run) and the golden tests run the CLI the same way.

// Values the site prints next to the CLI examples.
var TicketTypes = ticketTypes

const (
	CompensationURLNL   = compensationURLNL
	DelayCertificateURL = delayCertificateURL
	PointsURL           = pointsURL
)

// Served is a canned response by URL. A Body starting with "@" names a file under the fixtures dir.
type Served struct {
	Status int     `json:"status"`
	Body   *string `json:"body"`
}

// ReadFixture returns ref, or the contents of the file under dir that "@path" names.
func ReadFixture(dir, ref string) (string, error) {
	path, ok := strings.CutPrefix(ref, "@")
	if !ok {
		return ref, nil
	}
	b, err := os.ReadFile(filepath.Join(dir, path))
	return string(b), err
}

// FixtureFetch replays dir (test/fixtures): served first, then, unless irail is false, the recorded
// iRail response that irail/requests.json maps the URL to. Any other URL is an error.
func FixtureFetch(dir string, served map[string]Served, irail bool) (Fetch, error) {
	b, err := os.ReadFile(filepath.Join(dir, "irail/requests.json"))
	if err != nil {
		return nil, err
	}
	var requests map[string]string
	if err := json.Unmarshal(b, &requests); err != nil {
		return nil, err
	}
	byURL := map[string]string{}
	for name, u := range requests {
		byURL[u] = name
	}
	respond := func(status int, ref string) (*Response, error) {
		body, err := ReadFixture(dir, ref)
		if err != nil {
			return nil, err
		}
		return &Response{status, io.NopCloser(strings.NewReader(body))}, nil
	}
	return func(u string, _ map[string]string) (*Response, error) {
		if r, ok := served[u]; ok {
			if r.Body == nil {
				return respond(r.Status, "")
			}
			return respond(r.Status, *r.Body)
		}
		if name, ok := byURL[u]; ok && irail {
			return respond(200, "@irail/"+name+".json")
		}
		return nil, errors.New("unmapped iRail request in test: " + u)
	}, nil
}

// ConnectionsURL is the iRail request check makes for a departure at date + hhmm (Brussels time).
func ConnectionsURL(from, to, date, hhmm string) string {
	return connectionsURL(from, to, brusselsToEpoch(date, hhmm))
}

// RecordFixture fetches an iRail URL and returns its JSON body re-serialized with 2-space indent.
func RecordFixture(rawURL string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	text, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	body, err := parseJSON(string(text))
	if err != nil {
		return nil, err
	}
	return IndentJSON(body)
}

// IndentJSON is JSON.stringify(v, null, 2) plus a newline; v may come from ParseJSON.
func IndentJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	err := writeJSON(&b, v, "  ")
	return b.Bytes(), err
}

// CompactJSON is JSON.stringify(v) plus a newline.
func CompactJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	err := writeJSON(&b, v, "")
	return b.Bytes(), err
}

// Field reads obj?.key from a ParseJSON value.
func Field(v any, key string) (any, bool) { return field(v, key) }

// ParseJSON is JSON.parse, keeping JavaScript's object key order.
func ParseJSON(text string) (any, error) { return parseJSON(text) }

// SetKey sets key on an object from ParseJSON, appending it when new.
func SetKey(obj any, key string, value any) {
	o := obj.(*jsObject)
	if _, ok := o.values[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

// NewObject is an empty object for SetKey.
func NewObject() any { return &jsObject{values: map[string]any{}} }
