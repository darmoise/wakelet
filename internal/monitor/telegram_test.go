package monitor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testTgToken = "123456:TEST-TOKEN"
	testChatID  = "-1009988776655"
)

func notifier(srv *httptest.Server) *TelegramNotifier {
	return &TelegramNotifier{Token: testTgToken, ChatID: testChatID, BaseURL: srv.URL, Client: srv.Client()}
}

func TestTelegramOK(t *testing.T) {
	var mu sync.Mutex
	var method, path, ct string
	var form map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		mu.Lock()
		method, path, ct = r.Method, r.URL.Path, r.Header.Get("Content-Type")
		form = r.PostForm
		mu.Unlock()
		w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer srv.Close()
	if err := notifier(srv).Notify(context.Background(), "hello <b>x</b>"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if method != http.MethodPost || path != "/bot"+testTgToken+"/sendMessage" || ct != "application/x-www-form-urlencoded" {
		t.Errorf("request: %s %s %s", method, path, ct)
	}
	if form["chat_id"][0] != testChatID || form["text"][0] != "hello <b>x</b>" {
		t.Errorf("form: %v", form)
	}
	if _, ok := form["parse_mode"]; ok {
		t.Error("parse_mode must not be set")
	}
}

func TestTelegramErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		header map[string]string
		body   string
		want   string
		retry  time.Duration
	}{
		{"ok false", 400, nil, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`, "telegram: Bad Request: chat not found (HTTP 400)", 0},
		{"429", 429, nil, `{"ok":false,"description":"Too Many Requests: retry after 12","parameters":{"retry_after":12}}`, "(HTTP 429)", 12 * time.Second},
		{"429 header only", 429, map[string]string{"Retry-After": "5"}, `nope`, "telegram: unexpected HTTP status 429", 5 * time.Second},
		{"huge retry", 429, nil, `{"ok":false,"parameters":{"retry_after":99999}}`, "(HTTP 429)", time.Hour},
		{"not json", 502, nil, `<html>bad gateway</html>`, "telegram: unexpected HTTP status 502", 0},
		{"description with token", 400, nil, `{"ok":false,"description":"bad ` + testTgToken + ` and ` + testChatID + `"}`, "bad *** and ***", 0},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for k, v := range c.header {
				w.Header().Set(k, v)
			}
			w.WriteHeader(c.status)
			w.Write([]byte(c.body))
		}))
		err := notifier(srv).Notify(context.Background(), "x")
		srv.Close()
		var se *SendError
		if !errors.As(err, &se) {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !strings.Contains(se.Msg, c.want) || se.RetryAfter != c.retry {
			t.Errorf("%s: got %q retry %v", c.name, se.Msg, se.RetryAfter)
		}
		if strings.Contains(se.Msg, testTgToken) || strings.Contains(se.Msg, testChatID) {
			t.Errorf("%s: leak: %q", c.name, se.Msg)
		}
	}
}

func TestTelegramClosedServerNoLeak(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	err := notifier(srv).Notify(context.Background(), "x")
	if err == nil {
		t.Fatal("expected error")
	}
	// The request URL contains the token, so a raw net/http error would leak it.
	for _, s := range []string{testTgToken, testChatID, "/bot"} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("error contains %q: %q", s, err)
		}
	}
}

func TestTelegramCancel(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body) // lets the server notice the client going away
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- notifier(srv).Notify(ctx, "x") }()
	<-started
	cancel()
	select {
	case err := <-done:
		if err == nil || strings.Contains(err.Error(), testTgToken) {
			t.Fatalf("err: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Notify did not stop after cancel")
	}
}
