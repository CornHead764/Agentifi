// Command agentifi is the whole backend: one binary that carries its own
// schema and serves the API. The subcommands are listed in usage.
//
// SQLite schemas migrate on opening, under the data-directory instance lock.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	// The binary carries its own zoneinfo, so the daily sync window is read
	// in the server's TZ whatever the image installs.
	_ "time/tzdata"

	"github.com/CornHead764/agentifi/backend/internal/config"
	"github.com/CornHead764/agentifi/backend/internal/importer"
	"github.com/CornHead764/agentifi/backend/internal/pgimport"
	"github.com/CornHead764/agentifi/backend/internal/sqlitedb"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) < 2 {
		usage()
		return fmt.Errorf("agentifi: a subcommand is required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Before the configuration: these commands must work in a container with
	// no database configured.
	switch os.Args[1] {
	case "import-postgres":
		return importPostgres(ctx, os.Args[2:], os.Stdout)
	case "browser-selftest":
		return browserSelftest(os.Stdout)
	case "probe-sign-in":
		return probeSignIn(os.Stdout, os.Args[2:])
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	switch os.Args[1] {
	case "serve":
		return serve(ctx, cfg)
	case "healthcheck":
		return healthcheck(cfg)
	case "migrate":
		return migrate(ctx, cfg, os.Args[2:])
	case "backup":
		return backupCommand(ctx, cfg, os.Args[2:], os.Stdout)
	case "restore":
		return restoreCommand(ctx, cfg, os.Args[2:], os.Stdin, os.Stdout)
	case "import":
		// The importer's exit code is its result (0 clean, 1 unrepresentable,
		// 2 unreadable file, 3 the write failed), so it exits here rather than
		// returning an error main would flatten to 1.
		//
		// signal.NotifyContext's stop cancels the context, so it must not be
		// called before the import runs. Ctrl-C then rolls the import back.
		os.Exit(importer.Run(ctx, os.Args[2:], os.Stdout, os.Stderr,
			func(ctx context.Context) (*store.Store, error) { return open(ctx, cfg) }))
		return nil
	case "import-csv":
		importCSV(ctx, cfg, os.Args[2:])
		return nil
	case "import-ofx":
		importOFX(ctx, cfg, os.Args[2:])
		return nil
	case "user":
		return userCommand(ctx, cfg, os.Args[2:])
	case "eval":
		return evalCommand(ctx, cfg, os.Args[2:], os.Stdout, os.Stderr)
	case "vehicle":
		return vehicleCommand(ctx, cfg, os.Args[2:])
	case "mail-senders":
		return mailSendersCommand(ctx, cfg, os.Args[2:], os.Stdout)
	case "settle":
		return settleCommand(ctx, cfg, os.Args[2:])
	case "help", "-h", "--help":
		usage()
		return nil
	default:
		usage()
		return fmt.Errorf("agentifi: unknown subcommand %q", os.Args[1])
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `agentifi — self-hosted personal finance

  agentifi migrate   back up, then apply the embedded schema migrations;
                     --skip-backup migrates without the backup
  agentifi serve     serve the API
  agentifi healthcheck  probe a running serve on HTTP_ADDR; exit 0 when healthy
  agentifi browser-selftest  launch the installed Chrome and report
  agentifi probe-sign-in <url>  report what a provider's sign-in page shows the
                     page reading a connector module is written against
  agentifi import    import a Simplifi export; --dry-run reports without writing
  agentifi import-csv  import a Simplifi CSV transaction export into a space
  agentifi import-ofx  import an OFX or QFX bank statement into a space
  agentifi import-postgres --from <DSN> --data <dir> [--storage-path <dir>]
                     verify and migrate Postgres into new SQLite household files
  agentifi eval categorize --household <id> [--with-model] [--out report.json]
                     measure categorization on a time-held-out labelled set
  agentifi settle    finish rows an import or sync wrote but failed to settle
  agentifi mail-senders  say which mail that has filed something came from a
                     sender the mailbox's mail service vouches for
  agentifi backup    take a backup set into BACKUP_DIR now; backup list lists them
  agentifi restore --from <set|day|latest> --identity <file|->
                     restore a set over the live database (needs --confirm
                     <set>), or --rehearse it in a scratch database
  agentifi user add|passwd  make an account or change its password; the
                     first on a fresh install is made with add -superuser
  agentifi user admin --email <address> --on|--off
                     let an account administer the server, or take that
                     away; the last active superuser keeps it
  agentifi user list  every account, whether it is active and a superuser
  agentifi vehicle list|rate|feed-token
                     every vehicle and its odometer; set one's miles a year;
                     or print a new token for its odometer feed

Configuration is read from the environment and from ./.env.
DATA_DIR defaults to ./data; DATABASE_URL also enables the one-time Postgres import.
`)
}

func migrate(ctx context.Context, cfg *config.Config, args []string) error {
	flags := flag.NewFlagSet("migrate", flag.ContinueOnError)
	skipBackup := flags.Bool("skip-backup", false, "migrate without taking a backup first")
	if err := flags.Parse(args); err != nil {
		return err
	}
	lock, err := lockDataDir(cfg)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := importLegacyPostgres(ctx, cfg, lock); err != nil {
		return err
	}
	db, err := open(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()

	if !*skipBackup {
		if err := backupBeforeMigrating(ctx, cfg, db, os.Stdout); err != nil {
			return err
		}
	}

	applied, err := db.Migrate(ctx)
	if err != nil {
		return err
	}
	if len(applied) == 0 {
		fmt.Println("schema is up to date")
		return nil
	}
	for _, m := range applied {
		fmt.Printf("applied %d %s\n", m.Version, m.Source)
	}
	return nil
}

// legacyData checks before opening SQLite: opening creates server.db and would
// otherwise hide the fact that this installation still needs its old data.
func legacyData(ctx context.Context, cfg *config.Config) (bool, error) {
	if _, err := os.Lstat(filepath.Join(cfg.DataDir, "server.db")); err == nil {
		return false, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	if cfg.DatabaseURL == "" {
		return false, nil
	}
	return pgimport.HasData(ctx, cfg.DatabaseURL)
}

func importLegacyPostgres(ctx context.Context, cfg *config.Config, lock *sqlitedb.Lock) error {
	found, err := legacyData(ctx, cfg)
	if err != nil {
		return err
	}
	if !found {
		fmt.Println("no legacy PostgreSQL import needed")
		return nil
	}
	dest, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0700); err != nil {
		return err
	}
	if err := requireMountedDataDir(dest); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(dest, "server.db")); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	// A crash can leave a verified staging directory with some household
	// entries already published, but never a partially written server.db.
	stale, err := filepath.Glob(filepath.Join(dest, ".import-postgres-*"))
	if err != nil {
		return err
	}
	for _, stage := range stale {
		if _, err := os.Stat(filepath.Join(stage, "server.db")); err == nil {
			for _, name := range []string{"households", "attachments"} {
				if _, err := os.Stat(filepath.Join(stage, name)); os.IsNotExist(err) {
					if err := os.RemoveAll(filepath.Join(dest, name)); err != nil {
						return err
					}
				}
			}
		}
		if err := os.RemoveAll(stage); err != nil {
			return err
		}
	}
	if err := pgimport.CheckDestination(dest, cfg.StoragePath); err != nil {
		return fmt.Errorf("refusing legacy import: %w", err)
	}
	storage := cfg.StoragePath
	// A crash after preserving default-layout uploads can leave the original
	// input under its retained name. Reuse it without moving or deleting it.
	legacyRoot, err := filepath.Abs(storage)
	if err != nil {
		return err
	}
	if legacyRoot == filepath.Join(dest, "attachments") {
		if _, err := os.Lstat(storage); os.IsNotExist(err) {
			retained, err := filepath.Glob(filepath.Join(dest, "attachments.legacy-*"))
			if err != nil {
				return err
			}
			if len(retained) > 0 {
				storage = retained[len(retained)-1]
				fmt.Printf("resuming legacy import from retained attachments at %s\n", storage)
			}
		}
	}
	fmt.Println("importing legacy PostgreSQL into SQLite; PostgreSQL data is retained as the fallback snapshot")
	if _, err := pgimport.Import(ctx, pgimport.Options{
		From: cfg.DatabaseURL, Data: dest, StoragePath: storage, Output: os.Stdout,
		RecordCompletion: true, Lock: lock,
	}); err != nil {
		return fmt.Errorf("legacy PostgreSQL import failed; original data is unchanged: %w", err)
	}
	fmt.Printf("imported legacy PostgreSQL into %s; PostgreSQL upgrade marker recorded\n", cfg.DataDir)
	return nil
}

func lockDataDir(cfg *config.Config) (*sqlitedb.Lock, error) {
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		return nil, err
	}
	return sqlitedb.AcquireLock(filepath.Join(cfg.DataDir, "server.lock"))
}

func open(ctx context.Context, cfg *config.Config) (*store.Store, error) {
	return store.OpenSQLite(ctx, cfg.DataDir, time.Now)
}
