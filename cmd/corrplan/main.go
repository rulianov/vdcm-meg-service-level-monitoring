// Command corrplan is the dry run of the switch to the redundancy group model (docs/REDUNDANCY_ROLLOUT.md, step 3).
//
//	corrplan -dsn postgres://... [-model groups] [-json]
//
// It reads the database and says, for EVERY live service, what the groups model would do to it: membership (members
// gained and lost, services created, retired, forwarded), the path in groups form (groups and legs, built with the same
// code the monitor runs), the backup-service relations before and after, and the state of every group from the live flags.
// Nothing is written and no device is contacted: every session of the pool is read-only (default_transaction_read_only),
// every statement is a SELECT, and the correlation dry run runs in a read-only transaction. It is meant to be run against
// the lab database through an ssh tunnel, by the owner.
//
// Output: a readable report (the summary table first), or with -json one redgroup.ShadowRecord per line on standard
// output (the summary then goes to standard error). Exit code: 0 when nothing stops the switch; 1 when a service is
// retired without a forward, a service is created without a clear reason, or a groups path cannot be built; 2 for a
// usage or connection error.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv)) }

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("corrplan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", getenv("VDCM_DATABASE_URL"), "database URL (read only; or VDCM_DATABASE_URL)")
	model := fs.String("model", "groups", `the model to compare with the stored services: "groups" (the only one that differs from today)`)
	asJSON := fs.Bool("json", false, "print redgroup.ShadowRecord JSON lines instead of the report")
	timeout := fs.Duration("timeout", 5*time.Minute, "give up after this long")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *dsn == "" {
		fmt.Fprintln(stderr, "corrplan: give -dsn (or VDCM_DATABASE_URL)")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	pool, err := openReadOnly(ctx, *dsn)
	if err != nil {
		fmt.Fprintln(stderr, "corrplan:", err)
		return 2
	}
	defer pool.Close()
	rep, err := Analyse(ctx, pool, Options{Model: *model, Now: time.Now().UTC()})
	if err != nil {
		fmt.Fprintln(stderr, "corrplan:", err)
		return 2
	}
	if *asJSON {
		writeSummary(stderr, rep)
		if err := WriteJSON(stdout, rep); err != nil {
			fmt.Fprintln(stderr, "corrplan:", err)
			return 2
		}
	} else {
		WriteText(stdout, rep)
	}
	if !rep.OK() {
		return 1
	}
	return 0
}

// openReadOnly opens a pool whose every session is read-only: a statement that wrote would fail, whatever the code does.
func openReadOnly(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.ConnConfig.RuntimeParams["application_name"] = "corrplan"
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}
