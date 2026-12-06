package sncb

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
)

// Helpers for scripts/record-fixtures; tests never call them.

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
