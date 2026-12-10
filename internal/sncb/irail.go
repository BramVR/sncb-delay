package sncb

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	Version   = "0.1.0"
	UserAgent = "sncb-delay/" + Version + " (+https://github.com/BramVR/sncb-delay)"
	irailBase = "https://api.irail.be/v1"
)

// Response is an HTTP response; Body streams large downloads (Infrabel monthly files are ~340 MB).
type Response struct {
	Status int
	Body   io.ReadCloser
}

// Fetch performs a GET. Tests replace it with recorded fixtures; nothing in a test touches the network.
type Fetch func(url string, headers map[string]string) (*Response, error)

// bearerClient sends requests that carry a token (MobilityTwin's Authorization header). HTTP/1.1 only:
// GODEBUG=http2debug logs HTTP/2 request headers, token included. No redirects: the header goes to the
// URL asked for and nowhere else, and the error names that URL only.
var bearerClient = &http.Client{
	Transport: func() *http.Transport {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.ForceAttemptHTTP2 = false
		t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
		return t
	}(),
	CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		return fmt.Errorf("refused a redirect from %s", via[0].URL)
	},
}

func httpFetch(rawURL string, headers map[string]string) (*Response, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := http.DefaultClient
	if _, ok := headers["Authorization"]; ok {
		client = bearerClient
	}
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return nil, ue.Err
		}
		return nil, err
	}
	return &Response{res.StatusCode, res.Body}, nil
}

type Connections struct {
	URL      string
	Journeys []Journey
	Realtime bool
}

type rawEnd struct {
	Station     string `json:"station"`
	StationInfo struct {
		ID string `json:"id"`
	} `json:"stationinfo"`
	Time        string `json:"time"`
	Delay       string `json:"delay"`
	Canceled    string `json:"canceled"`
	Vehicle     string `json:"vehicle"`
	VehicleInfo struct {
		ShortName string `json:"shortname"`
	} `json:"vehicleinfo"`
}

type rawVia struct {
	Arrival   rawEnd `json:"arrival"`
	Departure rawEnd `json:"departure"`
}

type rawConnection struct {
	Departure rawEnd `json:"departure"`
	Arrival   rawEnd `json:"arrival"`
	Vias      *struct {
		Via []rawVia `json:"via"`
	} `json:"vias"`
}

func (c rawConnection) vias() []rawVia {
	if c.Vias == nil {
		return nil
	}
	return c.Vias.Via
}

// formEncode is URLSearchParams encoding: keeps A-Z a-z 0-9 * - . _, space as +, the rest %XX.
func formEncode(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '*', c == '-', c == '.', c == '_':
			b.WriteByte(c)
		case c == ' ':
			b.WriteByte('+')
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func connectionsURL(from, to string, atMs int64) string {
	date := localDate(atMs)
	params := [][2]string{
		{"from", from},
		{"to", to},
		{"date", date[8:10] + date[5:7] + date[2:4]},
		{"time", strings.Replace(localTime(atMs), ":", "", 1)},
		{"timesel", "departure"},
		{"results", "6"},
		{"format", "json"},
		{"lang", "nl"},
	}
	parts := make([]string, len(params))
	for i, p := range params {
		parts[i] = formEncode(p[0]) + "=" + formEncode(p[1])
	}
	return irailBase + "/connections/?" + strings.Join(parts, "&")
}

func ends(c rawConnection) []rawEnd {
	out := []rawEnd{c.Departure}
	for _, v := range c.vias() {
		out = append(out, v.Arrival, v.Departure)
	}
	return append(out, c.Arrival)
}

// iRail reports delay "0" both for on-time trains and for trains it has no realtime data on.
// A response only carries realtime if some stop in it is non-zero or canceled; then its zeros are trusted.
func carriesRealtime(connections []rawConnection) bool {
	for _, c := range connections {
		for _, e := range ends(c) {
			if e.Delay != "0" || e.Canceled == "1" {
				return true
			}
		}
	}
	return false
}

// A delay on a stop that has not happened yet is a forecast, not an actual.
func irailStop(end rawEnd, realtime bool, nowMs int64) Stop {
	plannedMs := int64(jsNumber(end.Time)) * 1000
	delaySec := jsNumber(end.Delay)
	s := Stop{
		Station:  StationRef{end.StationInfo.ID, end.Station},
		Planned:  toIso(plannedMs),
		Forecast: realtime && float64(plannedMs)+delaySec*1000 > float64(nowMs),
		Canceled: realtime && end.Canceled == "1",
	}
	if realtime {
		s.Delay = ptr(jsRound(delaySec / 60))
	}
	return s
}

func toJourney(c rawConnection, realtime bool, nowMs int64) Journey {
	boardings := []rawEnd{c.Departure}
	alightings := []rawEnd{}
	for _, v := range c.vias() {
		boardings = append(boardings, v.Departure)
		alightings = append(alightings, v.Arrival)
	}
	alightings = append(alightings, c.Arrival)
	legs := make([]Leg, len(boardings))
	for i, board := range boardings {
		legs[i] = Leg{Train: board.VehicleInfo.ShortName, VehicleID: board.Vehicle, From: irailStop(board, realtime, nowMs), To: irailStop(alightings[i], realtime, nowMs)}
	}
	return Journey{legs}
}

func parseConnections(rawURL, text string, body any, useRealtime bool, nowMs int64) (Connections, error) {
	list, isList := field(body, "connection")
	if _, isArray := list.([]any); !isList || !isArray {
		message := "unexpected body"
		if m, ok := field(body, "message"); ok {
			if s, ok := m.(string); ok {
				message = s
			}
		}
		return Connections{}, cliError("irail_error", "iRail returned no connections: "+message, KV{"url", rawURL})
	}
	var doc struct {
		Connection []rawConnection `json:"connection"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		return Connections{}, cliError("irail_error", "iRail returned no connections: unexpected body", KV{"url", rawURL})
	}
	realtime := useRealtime && carriesRealtime(doc.Connection)
	journeys := make([]Journey, len(doc.Connection))
	for i, c := range doc.Connection {
		journeys[i] = toJourney(c, realtime, nowMs)
	}
	return Connections{rawURL, journeys, realtime}, nil
}

type irailClient struct {
	fetch       Fetch
	minInterval time.Duration
	sleep       func(time.Duration)
	now         func() int64
	last        time.Time
	// A window lists departures with the same request a check of its first departure makes, so recent
	// good replies are kept by URL; a failure is retried by the next caller. Bounded: a year-long scan
	// must not hold every reply. A kept reply is read at its fetch time, so a forecast in it never
	// turns into an actual because the clock moved on.
	replies map[string]irailReply
	order   []string
}

const keptReplies = 32

type irailReply struct {
	text      string
	body      any
	fetchedMs int64
}

func newIrailClient(fetch Fetch, minInterval time.Duration, now func() int64) *irailClient {
	return &irailClient{fetch: fetch, minInterval: minInterval, sleep: time.Sleep, now: now, replies: map[string]irailReply{}}
}

func readAllString(r io.ReadCloser) (string, error) {
	if r == nil {
		return "", nil
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	return string(b), err
}

func (c *irailClient) get(rawURL string) (string, any, error) {
	for attempt := 0; ; attempt++ {
		if wait := time.Until(c.last.Add(c.minInterval)); wait > 0 {
			c.sleep(wait)
		}
		c.last = time.Now()
		res, err := c.fetch(rawURL, map[string]string{"User-Agent": UserAgent, "Accept": "application/json"})
		var text string
		if err == nil {
			text, err = readAllString(res.Body)
		}
		if err != nil {
			return "", nil, cliError("irail_error", "iRail request failed: "+err.Error(), KV{"url", rawURL})
		}
		retryable := res.Status == 429 || res.Status >= 500
		body, perr := parseJSON(text)
		if perr == nil && !retryable {
			return text, body, nil
		}
		if attempt >= 1 {
			return "", nil, cliError("irail_error", "iRail request failed (HTTP "+strconv.Itoa(res.Status)+"): "+truncateUTF16(text, 200), KV{"url", rawURL})
		}
		c.sleep(time.Second)
	}
}

// connections asks iRail for connections; realtime false asks for the timetable only.
func (c *irailClient) connections(from, to string, atMs int64, realtime bool) (Connections, error) {
	u := connectionsURL(from, to, atMs)
	if r, ok := c.replies[u]; ok {
		return parseConnections(u, r.text, r.body, realtime, r.fetchedMs)
	}
	text, body, err := c.get(u)
	if err != nil {
		return Connections{}, err
	}
	fetchedMs := c.now()
	found, err := parseConnections(u, text, body, realtime, fetchedMs)
	if err != nil {
		// A planner error is not kept: the next caller asks again.
		return Connections{}, err
	}
	if len(c.order) == keptReplies {
		delete(c.replies, c.order[0])
		c.order = c.order[1:]
	}
	c.replies[u] = irailReply{text, body, fetchedMs}
	c.order = append(c.order, u)
	return found, nil
}
