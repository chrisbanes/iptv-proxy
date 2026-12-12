package xtreamproxy

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Requests after New must not inherit the authentication timeout's cancelled context.
func TestNewClientUsableAfterAuthentication(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("action") == "" {
			_, _ = w.Write([]byte(`{"user_info":{"auth":1},"server_info":{}}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	cli, err := New("user", "pass", srv.URL, "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := cli.GetLiveCategories(); err != nil {
		t.Fatalf("GetLiveCategories after New: %v", err)
	}
}
