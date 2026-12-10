package sncb

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A made-up token: no real one is ever in the repo.
const fakeToken = "fake-mobilitytwin-token-0123456789"

const mobilityTwin4Dec = "https://api.mobilitytwin.brussels/infrabel/punctuality?timestamp=2026-12-05T12:00:00Z"

func writeToken(t *testing.T, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(fakeToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// mobilityTwinRun runs ingest --date 2026-12-04 against a fake MobilityTwin that answers with status and
// the recorded day, and returns the exit code, stdout, stderr and the headers MobilityTwin received.
func mobilityTwinRun(t *testing.T, tokenFile string, status int, fetchErr error) (int, string, string, map[string]string) {
	t.Helper()
	return mobilityTwinServe(t, tokenFile, status, readFixture(t, "@mobilitytwin/punctuality-2026-12-04.json"), fetchErr)
}

// mobilityTwinServe is mobilityTwinRun with body as MobilityTwin's answer.
func mobilityTwinServe(t *testing.T, tokenFile string, status int, body string, fetchErr error) (int, string, string, map[string]string) {
	t.Helper()
	points := fixtureFetch(t, map[string]Served{pointsURL: {200, ptr("@infrabel/points.json")}}, false, nil)
	var got map[string]string
	d := testDeps(t, nil)
	d.Fetch = func(u string, headers map[string]string) (*Response, error) {
		if u != mobilityTwin4Dec {
			return points(u, headers)
		}
		got = headers
		if fetchErr != nil {
			return nil, fetchErr
		}
		return &Response{status, io.NopCloser(strings.NewReader(body))}, nil
	}
	// Errors print on stdout; only an internal failure writes to stderr, so watch it too.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = w
	var out bytes.Buffer
	code := Main([]string{"ingest", "--date", "2026-12-04", "--token-file", tokenFile, "--store", filepath.Join(t.TempDir(), "store")}, d, &out)
	os.Stderr = stderr
	w.Close()
	errText, _ := io.ReadAll(r)
	for name, text := range map[string]string{"stdout": out.String(), "stderr": string(errText)} {
		if strings.Contains(text, fakeToken) {
			t.Fatalf("%s holds the token:\n%s", name, text)
		}
	}
	return code, out.String(), string(errText), got
}

func TestMobilityTwinSendsTheTokenAsABearerHeaderOnly(t *testing.T) {
	code, out, _, headers := mobilityTwinRun(t, writeToken(t, 0o600), 200, nil)
	if code != 0 || !strings.Contains(out, `"dataset": "mobilitytwin-infrabel-punctuality"`) || !strings.Contains(out, "doi:10.1145/3589132.3625634") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if headers["Authorization"] != "Bearer "+fakeToken || headers["User-Agent"] != UserAgent || strings.Contains(mobilityTwin4Dec, fakeToken) {
		t.Fatalf("headers %v", headers)
	}
}

func TestMobilityTwinErrorsNameTheURLAndStatusOnly(t *testing.T) {
	path := writeToken(t, 0o600)
	for _, c := range []struct {
		status            int
		fetchErr          error
		code, wantMessage string
	}{
		{401, nil, "download_error", "MobilityTwin refused the token in " + path + " (HTTP 401)"},
		{404, nil, "not_published", "MobilityTwin has no snapshot for 2026-12-04 (HTTP 404)"},
		{500, nil, "download_error", "MobilityTwin request failed: HTTP 500"},
		// A transport error that echoes the header must not carry the token out.
		{0, errors.New("bad header Bearer " + fakeToken), "download_error", "MobilityTwin request failed: bad header Bearer [token]"},
	} {
		code, out, _, _ := mobilityTwinRun(t, path, c.status, c.fetchErr)
		if code != 1 || !strings.Contains(out, `"code": "`+c.code+`"`) || !strings.Contains(out, c.wantMessage) || !strings.Contains(out, `"url": "`+mobilityTwin4Dec+`"`) {
			t.Errorf("HTTP %d: exit %d\n%s", c.status, code, out)
		}
	}
}

func TestMobilityTwinTokenFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "token")
	code, out, _, headers := mobilityTwinRun(t, missing, 200, nil)
	if code != 1 || !strings.Contains(out, `"code": "token_missing"`) || !strings.Contains(out, "https://mobilitytwin.brussels/auth/register/") ||
		!strings.Contains(out, "chmod 600 "+missing) || headers != nil {
		t.Fatalf("missing token: exit %d, request %v\n%s", code, headers, out)
	}
	if runtime.GOOS == "windows" {
		return
	}
	open := writeToken(t, 0o644)
	code, out, _, headers = mobilityTwinRun(t, open, 200, nil)
	if code != 1 || !strings.Contains(out, `"code": "token_insecure"`) || !strings.Contains(out, "chmod 600 "+open) || headers != nil {
		t.Fatalf("group-readable token: exit %d, request %v\n%s", code, headers, out)
	}
}

// The token goes out over HTTP/1.1 (GODEBUG=http2debug logs HTTP/2 headers) and follows no redirect.
func TestBearerRequestsUseHTTP1AndRefuseRedirects(t *testing.T) {
	var proto int
	var redirected http.Header
	mux := http.NewServeMux()
	mux.HandleFunc("/day", func(w http.ResponseWriter, r *http.Request) { proto = r.ProtoMajor })
	mux.HandleFunc("/from", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/to", http.StatusFound) })
	mux.HandleFunc("/to", func(w http.ResponseWriter, r *http.Request) { redirected = r.Header })
	srv := httptest.NewUnstartedServer(mux)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	// The server speaks HTTP/2 to a client that offers it.
	if res, err := srv.Client().Get(srv.URL + "/day"); err != nil || res.ProtoMajor != 2 {
		t.Fatalf("test server does not speak HTTP/2: %v", err)
	}
	transport := bearerClient.Transport.(*http.Transport)
	saved := transport.TLSClientConfig
	transport.TLSClientConfig = &tls.Config{RootCAs: srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
	defer func() { transport.TLSClientConfig = saved }()

	bearer := map[string]string{"Authorization": "Bearer " + fakeToken}
	res, err := httpFetch(srv.URL+"/day", bearer)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if proto != 1 {
		t.Fatalf("bearer request went out over HTTP/%d", proto)
	}
	_, err = httpFetch(srv.URL+"/from", bearer)
	if err == nil || err.Error() != "refused a redirect from "+srv.URL+"/from" || redirected != nil {
		t.Fatalf("redirect: err %v, redirected request headers %v", err, redirected)
	}
}

// A server that echoes the bearer value into its rows must not carry it into the output: errors quote no
// arbitrary response value, and the token is redacted from every message and note as a backstop.
func TestMobilityTwinReflectedTokenStaysOut(t *testing.T) {
	path := writeToken(t, 0o600)
	day := readFixture(t, "@mobilitytwin/punctuality-2026-12-04.json")
	for _, c := range []struct {
		name, old, new string
		code           int
		want           string
	}{
		{"datdep", `"datdep":"2026-12-04"`, `"datdep":"` + fakeToken + `"`, 1, "MobilityTwin returned rows for another date, not 2026-12-04"},
		{"planned date", `"planned_date_dep":"2026-12-04"`, `"planned_date_dep":"` + fakeToken + `"`, 1, `"code": "invalid_data"`},
		{"station name", `"ptcar_lg_nm_nl":"BINCHE"`, `"ptcar_lg_nm_nl":"` + fakeToken + `"`, 0, "WILLEBROEK, [token]. Try --refresh-points."},
	} {
		// mobilityTwinServe fails the test when stdout or stderr holds the token.
		code, out, _, _ := mobilityTwinServe(t, path, 200, strings.Replace(day, c.old, c.new, 1), nil)
		if code != c.code || !strings.Contains(out, c.want) {
			t.Errorf("%s: exit %d\n%s", c.name, code, out)
		}
	}
}

func TestRedactTokenCoversMessageDetailsAndPlainErrors(t *testing.T) {
	_, err := redactToken(nil, cliError("invalid_data", "rows for "+fakeToken, KV{"url", "https://x/?t=" + fakeToken}), fakeToken)
	c := err.(*CliError)
	if c.Message != "rows for [token]" || c.Details[0].Value != "https://x/?t=[token]" {
		t.Fatalf("got %q %v", c.Message, c.Details)
	}
	if _, err := redactToken(nil, errors.New("write "+fakeToken), fakeToken); err.Error() != "write [token]" {
		t.Fatalf("got %v", err)
	}
}
