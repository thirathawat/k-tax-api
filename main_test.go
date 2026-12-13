package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5"
	"github.com/thirathawat/k-tax-api/internal/api"
	"github.com/thirathawat/k-tax-api/internal/pgtest"
)

func TestRunStartup(t *testing.T) {
	pgtest.IsolateEnvironment(t)
	t.Setenv("BIND_HOST", "")
	t.Setenv("PORT", "8080")
	t.Setenv("ADMIN_USERNAME", "adminTax")
	t.Setenv("ADMIN_PASSWORD", "one:two")

	t.Run("canceled", func(t *testing.T) {
		// run skips main's defaults. A mixed TLS fallback would fail before cancellation.
		t.Setenv("DATABASE_URL", "host=127.0.0.1 port=1 dbname=startup_test sslmode=disable")
		var logs strings.Builder
		defer log.SetOutput(log.Writer())
		log.SetOutput(&logs)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := run(ctx); err != nil {
			t.Errorf("run(canceled) = %v, want nil", err)
		}
		if got := strings.Count(logs.String(), "shutting down the server"); got != 1 {
			t.Errorf("run(canceled) logged the shutdown message %d times, want once", got)
		}
	})

	t.Run("invalid DSN", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://user:secret@127.0.0.1:badport/startup_test")
		if err := run(t.Context()); err == nil || strings.Contains(err.Error(), "secret") {
			t.Error("run(invalid DSN) must return an error without credentials")
		}
	})
}

func TestReadConfig(t *testing.T) {
	t.Setenv("DATABASE_URL", "host=localhost dbname=tax")
	t.Setenv("ADMIN_USERNAME", "adminTax")
	t.Setenv("ADMIN_PASSWORD", "one:two")

	tests := []struct{ host, port, addr string }{
		{"", "1", "127.0.0.1:1"},
		{"", "8080", "127.0.0.1:8080"},
		{"", "65535", "127.0.0.1:65535"},
		{"0.0.0.0", "8080", "0.0.0.0:8080"},
		{"::1", "8080", "[::1]:8080"},
	}
	for _, test := range tests {
		t.Setenv("BIND_HOST", test.host)
		t.Setenv("PORT", test.port)
		got, err := readConfig()
		if err != nil {
			t.Errorf("readConfig(BIND_HOST=%q, PORT=%q) returned %v, want success", test.host, test.port, err)
			continue
		}
		want := config{
			addr:  test.addr,
			dsn:   "host=localhost dbname=tax",
			admin: api.Credentials{Username: "adminTax", Password: "one:two"},
		}
		if diff := cmp.Diff(want, got, cmp.AllowUnexported(config{})); diff != "" {
			t.Errorf("readConfig(BIND_HOST=%q, PORT=%q) mismatch (-want +got):\n%s", test.host, test.port, diff)
		}
	}
}

func TestInvalidConfig(t *testing.T) {
	t.Setenv("BIND_HOST", "")
	t.Setenv("PORT", "8080")
	t.Setenv("DATABASE_URL", "host=localhost dbname=tax")
	t.Setenv("ADMIN_USERNAME", "adminTax")
	t.Setenv("ADMIN_PASSWORD", "one:two")

	tests := []struct{ key, value string }{
		{"BIND_HOST", "localhost"}, {"BIND_HOST", " 127.0.0.1"}, {"BIND_HOST", "::1 "},
		{"BIND_HOST", "127.0.0.1:8080"}, {"BIND_HOST", "[::1]:8080"}, {"BIND_HOST", "fe80::1%en0"},
		{"PORT", ""}, {"PORT", "0"}, {"PORT", "-1"}, {"PORT", "65536"}, {"PORT", "http"},
		{"DATABASE_URL", ""}, {"DATABASE_URL", "  "},
		{"ADMIN_USERNAME", ""}, {"ADMIN_USERNAME", "user:name"}, {"ADMIN_USERNAME", "user\t"},
		{"ADMIN_PASSWORD", ""}, {"ADMIN_PASSWORD", "pass\n"}, {"ADMIN_PASSWORD", "pass\x7f"},
	}
	for _, test := range tests {
		t.Run(test.key+"="+test.value, func(t *testing.T) {
			t.Setenv(test.key, test.value)
			if _, err := readConfig(); err == nil {
				t.Error("readConfig() succeeded, want an error")
			}
		})
	}
}

func TestShutdownDeadline(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()

	client := server.Client()
	client.Timeout = 5 * time.Second
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, err := client.Get(server.URL)
		if err == nil {
			t.Errorf("GET during forced shutdown = %d, want closed connection", resp.StatusCode)
			if err := resp.Body.Close(); err != nil {
				t.Errorf("Close(response body) failed: %v", err)
			}
		}
	}()
	select {
	case <-started:
	case <-done:
		t.Fatal("GET failed before reaching the handler")
	}

	ctx, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()
	if err := shutdown(ctx, server.Config); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("shutdown(expired context) = %v, want deadline exceeded", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("shutdown(expired context) left the connection open")
	}
}

func TestDatabaseDefaults(t *testing.T) {
	pgtest.IsolateEnvironment(t)
	t.Setenv("PGHOST", "")
	t.Setenv("PGSSLMODE", "")
	if err := setPostgresDefaults(); err != nil {
		t.Fatalf("setPostgresDefaults() with empty PGHOST and PGSSLMODE: %v", err)
	}
	if host, mode := os.Getenv("PGHOST"), os.Getenv("PGSSLMODE"); host != "localhost" || mode != "require" {
		t.Errorf("setPostgresDefaults() with empty settings gave PGHOST=%q, PGSSLMODE=%q, want localhost and require", host, mode)
	}

	for _, dsn := range []string{"dbname=tax", "postgres:///tax"} {
		cfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			t.Errorf("pgx.ParseConfig(%q) after setPostgresDefaults(): %v", dsn, err)
			continue
		}
		if hasTLS := cfg.TLSConfig != nil; cfg.Host != "localhost" || !hasTLS || len(cfg.Fallbacks) != 0 {
			t.Errorf("pgx.ParseConfig(%q) with defaults gave host=%q, TLS=%t, fallbacks=%d, want localhost with TLS and no fallback", dsn, cfg.Host, hasTLS, len(cfg.Fallbacks))
		}
	}
}

func TestPostgresEnvironment(t *testing.T) {
	t.Setenv("PGHOST", "db.example.test")
	t.Setenv("PGSSLMODE", "verify-full")
	if err := setPostgresDefaults(); err != nil {
		t.Fatalf("setPostgresDefaults() with db.example.test and verify-full: %v", err)
	}
	if host, mode := os.Getenv("PGHOST"), os.Getenv("PGSSLMODE"); host != "db.example.test" || mode != "verify-full" {
		t.Errorf("setPostgresDefaults() gave PGHOST=%q, PGSSLMODE=%q, want unchanged db.example.test and verify-full", host, mode)
	}
}
