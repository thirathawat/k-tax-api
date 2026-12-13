// Command k-tax-api runs the K-Tax HTTP API.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/thirathawat/k-tax-api/internal/api"
	"github.com/thirathawat/k-tax-api/internal/postgres"
)

func main() {
	if err := setPostgresDefaults(); err != nil {
		slog.Error("could not set PostgreSQL defaults")
		os.Exit(1)
	}

	gin.SetMode(gin.ReleaseMode)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	stop()
	if err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

// Set defaults before pgx reads the environment. The connection string and
// service file take precedence, including explicit hosts and certificate checks.
func setPostgresDefaults() error {
	for key, value := range map[string]string{"PGHOST": "localhost", "PGSSLMODE": "require"} {
		if os.Getenv(key) == "" {
			if err := os.Setenv(key, value); err != nil {
				return err
			}
		}
	}
	return nil
}

func run(ctx context.Context) error {
	cfg, err := readConfig()
	if err != nil {
		return err
	}

	const shutdownMessage = "shutting down the server"
	store, err := postgres.Open(ctx, cfg.dsn)
	if err != nil {
		if ctx.Err() != nil {
			slog.Info(shutdownMessage)
			return nil
		}
		return errors.New("could not initialize PostgreSQL")
	}
	defer func() {
		if err := store.Close(); err != nil {
			slog.Error("could not close PostgreSQL")
		}
	}()

	server := &http.Server{
		Addr:              cfg.addr,
		Handler:           api.New(store, cfg.admin),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}
	var serveErr error
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		serveErr = server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		slog.Info(shutdownMessage)
	case <-stopped:
	}

	// Draining requests still need the database and a fresh deadline.
	drain, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err = shutdown(drain, server)
	<-stopped
	if !errors.Is(serveErr, http.ErrServerClosed) {
		return errors.New("HTTP server failed")
	}
	if err != nil {
		return errors.New("HTTP shutdown failed")
	}
	return nil
}

func shutdown(ctx context.Context, server *http.Server) error {
	if err := server.Shutdown(ctx); err != nil {
		return errors.Join(err, server.Close())
	}
	return nil
}

type config struct {
	addr  string
	dsn   string
	admin api.Credentials
}

func readConfig() (config, error) {
	host := os.Getenv("BIND_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" {
		return config{}, errors.New("BIND_HOST must be an IP address without a zone")
	}
	port, err := strconv.ParseUint(os.Getenv("PORT"), 10, 16)
	if err != nil || port == 0 {
		return config{}, errors.New("PORT must be between 1 and 65535")
	}
	addr := netip.AddrPortFrom(ip, uint16(port))

	dsn := os.Getenv("DATABASE_URL")
	if strings.TrimSpace(dsn) == "" {
		return config{}, errors.New("DATABASE_URL is required")
	}

	admin := api.Credentials{
		Username: os.Getenv("ADMIN_USERNAME"),
		Password: os.Getenv("ADMIN_PASSWORD"),
	}
	if admin.Username == "" || strings.Contains(admin.Username, ":") || strings.IndexFunc(admin.Username, unicode.IsControl) >= 0 {
		return config{}, errors.New("invalid ADMIN_USERNAME")
	}
	if admin.Password == "" || strings.IndexFunc(admin.Password, unicode.IsControl) >= 0 {
		return config{}, errors.New("invalid ADMIN_PASSWORD")
	}

	return config{addr: addr.String(), dsn: dsn, admin: admin}, nil
}
