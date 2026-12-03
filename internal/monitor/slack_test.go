package monitor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const testSlackToken = "xoxp-TEST-TOKEN"

// slackServer returns a test server and a getter for the last request and body.
func slackServer(t *testing.T, status int, header map[string]string, body string) (*httptest.Server, func() (*http.Request, string)) {
	t.Helper()
	var mu sync.Mutex
	var got http.Request
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = *r.Clone(context.Background())
		gotBody = string(raw)
		mu.Unlock()
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, func() (*http.Request, string) {
		mu.Lock()
		defer mu.Unlock()
		return &got, gotBody
	}
}

func check(srv *httptest.Server) (Presence, error) {
	c := &SlackChecker{BaseURL: srv.URL, Token: testSlackToken, UserID: "U123ABC", Client: srv.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return c.Check(ctx)
}

func TestSlackCheckerOK(t *testing.T) {
	for _, want := range []Presence{Active, Away} {
		srv, last := slackServer(t, 200, nil, `{"ok":true,"presence":"`+string(want)+`","online":true,"extra":{"a":1}}`)
		p, err := check(srv)
		if err != nil || p != want {
			t.Fatalf("%s: %q %v", want, p, err)
		}
		req, body := last()
		if req.Method != http.MethodPost || req.URL.Path != "/api/users.getPresence" {
			t.Errorf("request: %s %s", req.Method, req.URL)
		}
		if req.Header.Get("Authorization") != "Bearer "+testSlackToken {
			t.Errorf("auth header: %q", req.Header.Get("Authorization"))
		}
		if req.URL.RawQuery != "" || strings.Contains(req.URL.String(), testSlackToken) || strings.Contains(body, testSlackToken) {
			t.Errorf("token leaked into URL or body")
		}
		form, _ := url.ParseQuery(body)
		if form.Get("user") != "U123ABC" {
			t.Errorf("body: %q", body)
		}
		if ct := req.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
			t.Errorf("content type %q", ct)
		}
	}
}

func TestSlackCheckerErrors(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		header    map[string]string
		body      string
		code      string
		permanent bool
		retry     time.Duration
	}{
		{"invalid_auth", 200, nil, `{"ok":false,"error":"invalid_auth"}`, "invalid_auth", true, 0},
		{"invalid_auth http 401", 401, nil, `{"ok":false,"error":"invalid_auth"}`, "invalid_auth", true, 0},
		{"missing_scope", 200, nil, `{"ok":false,"error":"missing_scope","needed":"users:read"}`, "missing_scope", true, 0},
		{"user_not_found", 200, nil, `{"ok":false,"error":"user_not_found"}`, "user_not_found", true, 0},
		{"token_expired", 200, nil, `{"ok":false,"error":"token_expired"}`, "token_expired", true, 0},
		{"ratelimited 200", 200, map[string]string{"Retry-After": "30"}, `{"ok":false,"error":"ratelimited"}`, "ratelimited", false, 30 * time.Second},
		{"429 retry-after", 429, map[string]string{"Retry-After": "45"}, `{"ok":false,"error":"ratelimited"}`, "ratelimited", false, 45 * time.Second},
		{"429 no body", 429, map[string]string{"Retry-After": "7"}, ``, "ratelimited", false, 7 * time.Second},
		{"429 huge", 429, map[string]string{"Retry-After": "999999"}, ``, "ratelimited", false, time.Hour},
		{"429 negative", 429, map[string]string{"Retry-After": "-5"}, ``, "ratelimited", false, 0},
		{"429 no header", 429, nil, ``, "ratelimited", false, 0},
		{"500", 500, nil, `oops`, "http_500", false, 0},
		{"html", 200, nil, `<html>hi</html>`, "invalid_json", false, 0},
		{"no presence", 200, nil, `{"ok":true}`, "invalid_response", false, 0},
		{"empty presence", 200, nil, `{"ok":true,"presence":""}`, "invalid_response", false, 0},
		{"unknown presence", 200, nil, `{"ok":true,"presence":"dnd"}`, "invalid_response", false, 0},
		{"weird code", 200, nil, `{"ok":false,"error":"Bad Code <script>"}`, "unknown_error", false, 0},
		{"unknown code", 200, nil, `{"ok":false,"error":"fatal_error"}`, "fatal_error", false, 0},
		{"empty code", 200, nil, `{"ok":false}`, "unknown_error", false, 0},
	}
	for _, c := range cases {
		srv, _ := slackServer(t, c.status, c.header, c.body)
		_, err := check(srv)
		var ce *CheckError
		if !errors.As(err, &ce) {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if ce.Code != c.code || ce.Permanent != c.permanent || ce.RetryAfter != c.retry {
			t.Errorf("%s: got %+v", c.name, ce)
		}
		if strings.Contains(err.Error(), testSlackToken) || strings.Contains(err.Error(), "script") {
			t.Errorf("%s: unsafe error %q", c.name, err)
		}
	}
}

func TestSlackCheckerNetwork(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	_, err := check(srv)
	var ce *CheckError
	if !errors.As(err, &ce) || ce.Permanent || ce.Code != "request_failed" {
		t.Fatalf("closed server: %v", err)
	}
	if strings.Contains(err.Error(), testSlackToken) || strings.Contains(err.Error(), srv.URL) {
		t.Errorf("error leaks: %q", err)
	}
}

func TestSlackCheckerTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body) // lets the server notice the client going away
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer srv.Close()
	c := &SlackChecker{BaseURL: srv.URL, Token: testSlackToken, UserID: "U1", Client: srv.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.Check(ctx)
	var ce *CheckError
	if !errors.As(err, &ce) || ce.Permanent {
		t.Fatalf("timeout: %v", err)
	}
	if strings.Contains(err.Error(), testSlackToken) {
		t.Errorf("leak: %q", err)
	}
}
