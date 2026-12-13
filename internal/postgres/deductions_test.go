package postgres

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/thirathawat/k-tax-api/internal/pgtest"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

func createTestSchema(t *testing.T) (*url.URL, *sql.DB) {
	t.Helper()
	// Use the test database URL without overriding its TLS trust settings.
	t.Setenv("PGSERVICE", "")
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("TEST_DATABASE_URL must be a PostgreSQL URL")
	}
	cfg, err := parseConnectionConfig(dsn)
	if err != nil {
		t.Fatal("parseConnectionConfig(TEST_DATABASE_URL) failed")
	}
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close(test database) failed: %v", err)
		}
	})

	schema := "ktax_test_" + strings.ToLower(rand.Text())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("Create test schema: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("Drop test schema %q: %v", schema, err)
		}
	})

	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	return u, db
}

func TestPersistentDeductions(t *testing.T) {
	ctx := t.Context()
	u, _ := createTestSchema(t)
	dsn := u.String()
	var stores [2]*Deductions
	var group sync.WaitGroup
	for i := range stores {
		group.Go(func() {
			store, err := Open(ctx, dsn)
			if err != nil {
				t.Errorf("Open(empty schema) failed: %v", err)
				return
			}
			stores[i] = store
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Errorf("Close(initial store) failed: %v", err)
				}
			})
		})
	}
	group.Wait()
	if t.Failed() {
		return
	}

	defaults := tax.Deductions{Personal: 6_000_000, KReceipt: 5_000_000}
	if got, err := stores[0].Load(ctx); err != nil || got != defaults {
		t.Errorf("Load(new installation) = (%+v, %v), want (%+v, nil)", got, err, defaults)
	}

	group.Go(func() {
		if err := stores[0].SetPersonal(ctx, 1_000_001); err != nil {
			t.Errorf("SetPersonal(1000001) failed: %v", err)
		}
	})
	group.Go(func() {
		if err := stores[1].SetKReceipt(ctx, 1); err != nil {
			t.Errorf("SetKReceipt(1) failed: %v", err)
		}
	})
	group.Wait()
	for _, store := range stores {
		if err := store.Close(); err != nil {
			t.Fatalf("Close(before restart) failed: %v", err)
		}
	}

	reopened, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open(existing schema) failed: %v", err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Errorf("Close(reopened): %v", err)
		}
	}()
	want := tax.Deductions{Personal: 1_000_001, KReceipt: 1}
	if got, err := reopened.Load(ctx); err != nil || got != want {
		t.Errorf("Load(after restart) = (%+v, %v), want (%+v, nil)", got, err, want)
	}
}

func TestDeductionLimits(t *testing.T) {
	ctx := t.Context()
	u, _ := createTestSchema(t)
	store, err := Open(ctx, u.String())
	if err != nil {
		t.Fatalf("Open(test database) failed: %v", err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close(store): %v", err)
		}
	}()

	tests := []struct {
		name            string
		set             func(context.Context, tax.Amount) error
		minimumExcluded tax.Amount
	}{
		{name: "SetPersonal", set: store.SetPersonal, minimumExcluded: 1_000_000},
		{name: "SetKReceipt", set: store.SetKReceipt, minimumExcluded: 0},
	}
	for _, test := range tests {
		if err := test.set(ctx, 10_000_000); err != nil {
			t.Errorf("%s(10000000) failed: %v", test.name, err)
		}
		for _, amount := range []tax.Amount{test.minimumExcluded, 10_000_001} {
			err := test.set(ctx, amount)
			var constraint interface{ SQLState() string }
			if !errors.As(err, &constraint) || constraint.SQLState() != "23514" {
				t.Errorf("%s(%d) error = %v, want SQLSTATE 23514", test.name, amount, err)
			}
		}
	}
	want := tax.Deductions{Personal: 10_000_000, KReceipt: 10_000_000}
	if got, err := store.Load(ctx); err != nil || got != want {
		t.Errorf("Load(after rejected updates) = (%+v, %v), want (%+v, nil)", got, err, want)
	}

	if _, err := store.db.ExecContext(ctx, "DELETE FROM deductions"); err != nil {
		t.Fatalf("Delete test policy: %v", err)
	}
	if _, err := store.Load(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("Load(missing policy) error = %v, want sql.ErrNoRows", err)
	}
	for _, test := range tests {
		if err := test.set(ctx, 7_000_000); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("%s(7000000, missing policy) error = %v, want sql.ErrNoRows", test.name, err)
		}
	}
}

func TestOpenInvalidDSN(t *testing.T) {
	pgtest.IsolateEnvironment(t)
	if _, err := Open(t.Context(), "postgres://user:secret@host:badport/db"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Error("Open(malformed URL) must return an error without credentials")
	}
}

func TestOpenCanceled(t *testing.T) {
	pgtest.IsolateEnvironment(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Open(ctx, "host=localhost dbname=test sslmode=require"); !errors.Is(err, context.Canceled) {
		t.Errorf("Open(canceled) error = %v, want context.Canceled", err)
	}
}

// stalledReader passes authentication and setup through to pgx. On the first
// reply after setup it observes the backend and withholds all response bytes.
type stalledReader struct {
	io.Reader
	observe func() error
	query   string
}

func (r *stalledReader) Read(p []byte) (int, error) {
	if r.observe == nil {
		return r.Reader.Read(p)
	}
	// Disarm before reading so a late reply cannot retrigger observation.
	observe := r.observe
	r.observe = nil
	if _, err := r.Reader.Read(p); err != nil {
		return 0, err
	}
	if err := observe(); err != nil {
		return 0, err
	}
	for {
		if _, err := r.Reader.Read(p); err != nil {
			return 0, err
		}
	}
}

func openStalledStore(t *testing.T) (*Deductions, *stalledReader) {
	t.Helper()
	u, observer := createTestSchema(t)
	cfg, err := parseConnectionConfig(u.String())
	if err != nil {
		t.Fatalf("parseConnectionConfig(test database) failed: %v", err)
	}
	// Stall the frontend reader without hiding the TLS socket from pgx's
	// channel binding or intercepting its connection cleanup.
	var reader *stalledReader
	cfg.BuildFrontend = func(r io.Reader, w io.Writer) *pgproto3.Frontend {
		reader = &stalledReader{Reader: r}
		return pgproto3.NewFrontend(reader, w)
	}
	var socket net.Conn
	cfg.AfterConnect = func(_ context.Context, conn *pgconn.PgConn) error {
		socket = conn.Conn()
		return nil
	}
	// A session reset ping would stall before the statement under test.
	skipPing := stdlib.OptionShouldPing(func(context.Context, stdlib.ShouldPingParams) bool { return false })
	db := stdlib.OpenDB(*cfg, skipPing)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close(stalled store) failed: %v", err)
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := initialize(ctx, db); err != nil {
		t.Fatalf("initialize(test database) failed: %v", err)
	}

	// Cache the prepared statement so Load can execute without a describe
	// round trip. Reading the PID then replaces the warm-up query in pg_stat_activity.
	store := &Deductions{db: db}
	if _, err := store.Load(ctx); err != nil {
		t.Fatalf("Load(before stall) failed: %v", err)
	}
	var pid int
	if err := db.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatalf("Read test backend PID: %v", err)
	}

	// Bound the test even if the caller stops propagating its deadline.
	if err := socket.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline(test connection) failed: %v", err)
	}
	reader.observe = func() error {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		return observer.QueryRowContext(ctx, "SELECT query FROM pg_stat_activity WHERE pid = $1", pid).Scan(&reader.query)
	}
	return store, reader
}

func TestLoadDeadline(t *testing.T) {
	store, reader := openStalledStore(t)
	start := time.Now()
	_, err := store.Load(t.Context())
	if elapsed := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || elapsed >= 3*time.Second {
		t.Errorf("Load(stalled connection) took %v, error = %v, want deadline exceeded within 3s", elapsed, err)
	}
	const want = "SELECT personal_satang, k_receipt_satang FROM deductions WHERE singleton"
	if got := reader.query; got != want {
		t.Errorf("Load(stalled connection) backend query = %q, want %q", got, want)
	}
}

func TestInitializeDeadline(t *testing.T) {
	store, reader := openStalledStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := initialize(ctx, store.db)
	if elapsed := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || elapsed >= time.Second {
		t.Errorf("initialize(stalled BEGIN) took %v, error = %v, want deadline exceeded within 1s", elapsed, err)
	}
	if got := reader.query; !strings.EqualFold(got, "BEGIN") {
		t.Errorf("initialize(stalled connection) backend query = %q, want BEGIN", got)
	}
}

func TestOpenInvalidStartupParameter(t *testing.T) {
	u, _ := createTestSchema(t)
	query := u.Query()
	query.Set("client_min_messages", "secret")
	u.RawQuery = query.Encode()
	if _, err := Open(t.Context(), u.String()); err == nil || strings.Contains(err.Error(), "secret") {
		t.Error("Open(invalid startup parameter) must return an error without the parameter value")
	}
}

func TestParseConnectionConfigTLS(t *testing.T) {
	pgtest.IsolateEnvironment(t)
	tests := []struct {
		dsn     string
		envMode string
		wantTLS bool
	}{
		{dsn: "postgres://db/tax", wantTLS: true},
		{dsn: "postgres://db/tax?host=another", wantTLS: true},
		{dsn: "postgresql://db/tax?application_name=ktax", wantTLS: true},
		{dsn: "host=db dbname=tax password='contains sslmode=disable'", wantTLS: true},
		{dsn: "postgres://db/tax?sslmode=disable"},
		{dsn: "host=db dbname=tax sslmode=disable"},
		{dsn: "host=db dbname=tax", envMode: "disable"},
		{dsn: "postgres://db/tax?sslmode=verify-full", envMode: "disable", wantTLS: true},
	}
	for _, test := range tests {
		mode := cmp.Or(test.envMode, "require")
		t.Setenv("PGSSLMODE", mode)
		cfg, err := parseConnectionConfig(test.dsn)
		if err != nil {
			t.Errorf("parseConnectionConfig(%q, PGSSLMODE=%q) failed: %v", test.dsn, mode, err)
			continue
		}
		if got := cfg.TLSConfig != nil; got != test.wantTLS || len(cfg.Fallbacks) != 0 {
			t.Errorf("parseConnectionConfig(%q, PGSSLMODE=%q) TLS = %t, fallbacks = %d, want TLS = %t and no fallback", test.dsn, mode, got, len(cfg.Fallbacks), test.wantTLS)
		}
	}
}

func TestParseConnectionConfigRejectsMixedTransport(t *testing.T) {
	pgtest.IsolateEnvironment(t)
	t.Setenv("PGSSLMODE", "require")
	for _, dsn := range []string{
		"postgres://db/tax?sslmode=",
		"host=db dbname=tax sslmode=''",
		"postgresql://db/tax?sslmode=prefer",
		"host=db dbname=tax sslmode=allow",
	} {
		if _, err := parseConnectionConfig(dsn); err == nil {
			t.Errorf("parseConnectionConfig(%q) succeeded, want error for mixed TLS and plaintext", dsn)
		}
	}
}

func TestParseConnectionConfigVerifyFull(t *testing.T) {
	pgtest.IsolateEnvironment(t)
	t.Setenv("PGSSLMODE", "disable")
	cfg, err := parseConnectionConfig("postgres://db.example.test/tax?sslmode=verify-full")
	if err != nil {
		t.Fatalf("parseConnectionConfig(verify-full): %v", err)
	}
	if cfg.TLSConfig == nil || cfg.TLSConfig.InsecureSkipVerify || cfg.TLSConfig.ServerName != "db.example.test" {
		t.Error("parseConnectionConfig(verify-full) must verify the certificate and database hostname")
	}
}

func TestServiceTLS(t *testing.T) {
	pgtest.IsolateEnvironment(t)
	t.Setenv("PGSSLMODE", "require")
	file := t.TempDir() + "/pg_service.conf"
	if err := os.WriteFile(file, []byte("[ktax]\nhost=db.example.test\nsslmode=verify-full\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PGSERVICEFILE", file)
	for _, dsn := range []string{"service=ktax", "postgres:///tax?service=ktax"} {
		cfg, err := parseConnectionConfig(dsn)
		if err != nil {
			t.Errorf("parseConnectionConfig(%q): %v", dsn, err)
			continue
		}
		if cfg.Host != "db.example.test" || cfg.TLSConfig == nil || cfg.TLSConfig.InsecureSkipVerify || cfg.TLSConfig.ServerName != "db.example.test" {
			t.Errorf("parseConnectionConfig(%q) did not preserve the service host and verify-full", dsn)
		}
	}
}

func TestRejectNonTCPHosts(t *testing.T) {
	pgtest.IsolateEnvironment(t)
	for _, dsn := range []string{"host=/tmp dbname=tax sslmode=require", "host=primary,/tmp dbname=tax sslmode=disable"} {
		if _, err := parseConnectionConfig(dsn); err == nil {
			t.Errorf("parseConnectionConfig(%q) succeeded, want error for a non-TCP target", dsn)
		}
	}
}

func TestRejectImplicitSocket(t *testing.T) {
	pgtest.IsolateEnvironment(t)
	t.Setenv("PGHOST", "localhost")
	t.Setenv("PGSSLMODE", "require")
	cfg, err := pgx.ParseConfig("host=''")
	if err != nil {
		t.Fatalf("ParseConfig(empty host): %v", err)
	}
	if network, _ := pgconn.NetworkAddress(cfg.Host, cfg.Port); network != "unix" {
		t.Skip("pgx resolves empty hosts to TCP on this platform")
	}
	for _, dsn := range []string{
		"postgres://db.example.test/tax?host=&sslmode=verify-full",
		"postgres://db/tax?host= &sslmode=verify-full",
		"postgres://db/tax? host=&sslmode=verify-full",
		"postgres://user:p?ass@db/tax?host=",
		"postgresql://db.example.test/tax?host=primary&host=",
		"postgres://db.example.test/tax?host=primary,",
		"postgres://db.example.test/tax?%68ost=",
	} {
		if _, err := parseConnectionConfig(dsn); err == nil {
			t.Errorf("parseConnectionConfig(%q) succeeded, want error for implicit socket", dsn)
		}
	}
}
