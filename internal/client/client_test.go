package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDo(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"nested error", 404, `{"error":{"code":"not_found","message":"gone"}}`, "gone"},
		{"deploy error", 409, `{"error":"pool full","code":"insufficient_pool"}`, "pool full"},
		{"non JSON error", 502, `<html>private diagnostic</html>`, "Cloady didn't answer"},
		{"rejected by a proxy", 403, `<html>private diagnostic</html>`, "request was rejected"},
		{"token redacted", 403, `{"error":"secret-token denied"}`, "[REDACTED] denied"},
		{"payment required", 402, `{"error":{"code":"payment_required","message":"add a card","details":{"confirm":"1.code"}}}`, "add a card"},
		{"details list", 400, `{"error":{"code":"bad_body","message":"Invalid body","details":[{"path":["name"]}]}}`, "Invalid body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Header.Get("Authorization") != "Bearer secret-token" {
					t.Error("missing token")
				}
				if r.Header.Get("Content-Type") != "application/json" {
					t.Error("missing JSON content type")
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c, err := New(srv.URL, "secret-token", "test", time.Second)
			if err != nil {
				t.Fatal(err)
			}
			err = c.Do(context.Background(), "POST", "/api/workspaces", map[string]string{"name": "test"}, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("unexpected error: %v", err)
			}
			if calls != 1 {
				t.Fatalf("mutation retried %d times", calls)
			}
			if IsNotFound(err) != (tc.status == 404) {
				t.Fatal("wrong 404 classification")
			}
		})
	}
}
func TestConfirmation(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		if body, _ := io.ReadAll(r.Body); string(body) != `{"enabled":true}` {
			t.Errorf("unexpected body %q", body)
		}
		if r.URL.Query().Get("confirm") != "1.code" {
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(`{"error":{"code":"confirmation_required","message":"costs money","details":{"action":"Start this workspace's subscription at $5.00 a month","confirm":"1.code"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"enabled":true}`))
	}))
	defer srv.Close()
	c, err := New(srv.URL, "secret-token", "test", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.Do(context.Background(), "PATCH", AppPath("ws", "app", "production", "usw1", "/backups"), map[string]bool{"enabled": true}, &out); err != nil || !out.Enabled {
		t.Fatalf("err %v, out %+v", err, out)
	}
	if len(queries) != 2 || queries[1] != "env=production&region=usw1&confirm=1.code" {
		t.Fatalf("unexpected requests %v", queries)
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("redirect followed with credentials") }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "token", "test", time.Second)
	if err := c.Do(context.Background(), "POST", "/api/workspaces", nil, nil); err == nil {
		t.Fatal("expected redirect error")
	}
}
func TestCancellation(t *testing.T) {
	c, _ := New("https://cloady.com", "token", "test", time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Do(ctx, "GET", "/api/regions", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation: %v", err)
	}
}
func TestURLValidation(t *testing.T) {
	for _, u := range []string{"", ":bad", "file:///tmp/x", "https://user:pass@example.com", "https://example.com?q=x", "https://example.com#x"} {
		if _, err := New(u, "token", "test", time.Second); err == nil {
			t.Errorf("accepted %q", u)
		}
	}
}
func TestPaths(t *testing.T) {
	got := AppPath("a b", "web", "preview", "eu&1", "/vars")
	if got != "/api/workspaces/a%20b/apps/web/vars?env=preview&region=eu%261" {
		t.Fatal(got)
	}
}
