// Package postgres stores the K-Tax deduction policy in PostgreSQL.
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

const queryTimeout = 2 * time.Second

// Deductions manages the single policy shared by all API instances.
type Deductions struct {
	db *sql.DB
}

// Open connects to PostgreSQL and initializes the policy on first use.
// The caller must close the returned store.
func Open(ctx context.Context, dsn string) (*Deductions, error) {
	cfg, err := parseConnectionConfig(dsn)
	if err != nil {
		return nil, err
	}
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(10)

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := initialize(ctx, db); err != nil {
		// Server diagnostics can echo sensitive connection settings.
		return nil, errors.Join(errors.New("could not initialize PostgreSQL"), ctx.Err(), db.Close())
	}
	return &Deductions{db: db}, nil
}

// Close releases the database connection pool.
func (d *Deductions) Close() error {
	return d.db.Close()
}

// Load reads both deductions from the same snapshot.
func (d *Deductions) Load(ctx context.Context) (tax.Deductions, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	const query = "SELECT personal_satang, k_receipt_satang FROM deductions WHERE singleton"
	var policy tax.Deductions
	err := d.db.QueryRowContext(ctx, query).Scan(&policy.Personal, &policy.KReceipt)
	return policy, err
}

// SetPersonal updates only the personal deduction.
func (d *Deductions) SetPersonal(ctx context.Context, amount tax.Amount) error {
	return d.update(ctx, "UPDATE deductions SET personal_satang = $1 WHERE singleton RETURNING singleton", amount)
}

// SetKReceipt updates only the K-Receipt limit.
func (d *Deductions) SetKReceipt(ctx context.Context, amount tax.Amount) error {
	return d.update(ctx, "UPDATE deductions SET k_receipt_satang = $1 WHERE singleton RETURNING singleton", amount)
}

func (d *Deductions) update(ctx context.Context, query string, amount tax.Amount) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	// Scan returns sql.ErrNoRows if the policy has disappeared.
	var singleton bool
	return d.db.QueryRowContext(ctx, query, amount).Scan(&singleton)
}

func initialize(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	// Serialize first startup across instances. CREATE TABLE IF NOT EXISTS
	// alone can race on PostgreSQL's catalog when the table is absent.
	const schema = `
		SELECT pg_advisory_xact_lock(hashtext('k-tax.deductions'));
		CREATE TABLE IF NOT EXISTS deductions (
			singleton boolean PRIMARY KEY CHECK (singleton),
			personal_satang bigint NOT NULL CHECK (personal_satang > 1000000 AND personal_satang <= 10000000),
			k_receipt_satang bigint NOT NULL CHECK (k_receipt_satang > 0 AND k_receipt_satang <= 10000000)
		)`
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return errors.Join(err, tx.Rollback())
	}

	const seed = `
		INSERT INTO deductions (singleton, personal_satang, k_receipt_satang)
		VALUES (true, $1, $2) ON CONFLICT (singleton) DO NOTHING`
	defaults := tax.DefaultDeductions()
	if _, err := tx.ExecContext(ctx, seed, defaults.Personal, defaults.KReceipt); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

func parseConnectionConfig(dsn string) (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		// Parse errors may include the original URL with credentials.
		return nil, errors.New("invalid PostgreSQL connection settings")
	}
	// An empty host can resolve to a local socket, where pgx ignores TLS.
	if network, _ := pgconn.NetworkAddress(cfg.Host, cfg.Port); network != "tcp" {
		return nil, errors.New("PostgreSQL requires a TCP host")
	}
	for _, host := range cfg.Fallbacks {
		if network, _ := pgconn.NetworkAddress(host.Host, host.Port); network != "tcp" {
			return nil, errors.New("PostgreSQL requires a TCP fallback host")
		}
		if (cfg.TLSConfig == nil) != (host.TLSConfig == nil) {
			return nil, errors.New("PostgreSQL connections must use a consistent TLS mode")
		}
	}
	cfg.ConnectTimeout = queryTimeout
	return cfg, nil
}
