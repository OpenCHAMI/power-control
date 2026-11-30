package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	db "github.com/golang-migrate/migrate/v4/database"
	pg "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	_ "github.com/lib/pq"
	"github.com/sirupsen/logrus"

	"github.com/openchami/power-control/v2/internal/logger"
	"github.com/openchami/power-control/v2/internal/storage"
)

// Application versioning
const APP_VERSION = "1"

// schemaStepLatest is the --schema-step value meaning "migrate to the newest
// migration found in the migrations directory".
const schemaStepLatest = "latest"

// schemaConfig holds the configuration for the Postgres schema initialization command
type schemaConfig struct {
	step         string
	forceStep    int
	fresh        bool
	migrationDir string
}

// latestMigrationVersion returns the highest migration version found in
// migrationDir. Deriving this from the files, rather than a hard-coded
// constant.
func latestMigrationVersion(migrationDir string) (uint, error) {
	src, err := source.Open("file://" + migrationDir)
	if err != nil {
		return 0, fmt.Errorf("opening migrations in %s: %w", migrationDir, err)
	}
	defer src.Close()

	version, err := src.First()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, fmt.Errorf("no migrations found in %s", migrationDir)
		}
		return 0, fmt.Errorf("reading migrations in %s: %w", migrationDir, err)
	}

	for {
		next, err := src.Next(version)
		if errors.Is(err, os.ErrNotExist) {
			return version, nil
		}
		if err != nil {
			return 0, fmt.Errorf("reading migrations in %s: %w", migrationDir, err)
		}
		version = next
	}
}

// resolveTargetVersion turns a --schema-step value into a migration version.
// It accepts "latest" (case-insensitive) or a number between 0 and latest.
func resolveTargetVersion(step string, latest uint) (uint, error) {
	if strings.EqualFold(step, schemaStepLatest) {
		return latest, nil
	}

	v, err := strconv.ParseUint(step, 10, 64)
	if err != nil || v > uint64(latest) {
		return 0, fmt.Errorf("invalid schema-step value %q: must be %q or a number between 0 and %d",
			step, schemaStepLatest, latest)
	}

	return uint(v), nil
}

// migrateSchema migrates the Postgres schema to the desired version.
func migrateSchema(schema *schemaConfig, postgres *storage.PostgresConfig, err error) {
	lg := logger.Log
	lg.SetLevel(logrus.InfoLevel)

	lg.Printf("init-postgres: Starting...")

	latest, err := latestMigrationVersion(schema.migrationDir)
	if err != nil {
		lg.Fatalf("ERROR: %v", err)
	}

	target, err := resolveTargetVersion(schema.step, latest)
	if err != nil {
		lg.Fatalf("ERROR: %v", err)
	}

	lg.Printf("init-postgres: Version: %s, Latest Schema Version: %d, Target Version: %d",
		APP_VERSION, latest, target)

	// Check vars.
	if schema.forceStep < 0 || schema.forceStep > int(latest) {
		if schema.forceStep != -1 {
			// A negative value was passed (-1 is noop).
			lg.Fatalf("schema-force-step value %d out of range, should be between (inclusive) 0 and %d", schema.forceStep, latest)
		}
	}

	if postgres.Insecure {
		lg.Printf("WARNING: Using insecure connection to postgres.")
	}

	// Open connection to postgres.
	pcsdb, err := storage.OpenDB(*postgres, lg)
	if err != nil {
		lg.Fatalf("ERROR: Access to Postgres database at %s:%d failed: %v\n", postgres.Host, postgres.Port, err)
	}
	lg.Printf("Successfully connected to Postgres at %s:%d", postgres.Host, postgres.Port)
	defer func() {
		err := pcsdb.Close()
		if err != nil {
			lg.Fatalf("ERROR: Attempt to close connection to Postgres failed: %v", err)
		}
	}()

	// Create instance of postgres driver to be used in migration instance creation.
	var pgdriver db.Driver
	pgdriver, err = pg.WithInstance(pcsdb, &pg.Config{})
	if err != nil {
		lg.Fatalf("ERROR: Creating postgres driver failed: %v", err)
	}
	lg.Printf("Successfully created postgres driver")

	// Create migration instance pointing to migrations directory.
	var m *migrate.Migrate
	m, err = migrate.NewWithDatabaseInstance(
		"file://"+schema.migrationDir,
		postgres.DBName,
		pgdriver)
	if err != nil {
		lg.Fatalf("ERROR: Failed to create migration: %v", err)
	} else if m == nil {
		lg.Fatalf("ERROR: Failed to create migration: nil pointer")
	}
	defer m.Close()
	lg.Printf("Successfully created migration instance")

	// If --fresh specified, perform all down migrations (drop tables).
	if schema.fresh {
		err = m.Down()
		if err != nil {
			lg.Fatalf("ERROR: migration.Down() failed: %v", err)
		}
		lg.Printf("migration.Down() succeeded")
	}

	// Force specific migration step if specified (doesn't matter if dirty, since
	// the step is user-specified).
	if schema.forceStep >= 0 {
		err = m.Force(schema.forceStep)
		if err != nil {
			lg.Fatalf("ERROR: migration.Force(%d) failed: %v", schema.forceStep, err)
		}
		lg.Printf("migration.Force(%d) succeeded", schema.forceStep)
	}

	// Check if "dirty" (version is > 0), force current version to clear dirty flag
	// if dirty flag is set.
	var noVersion = false

	version, dirty, err := m.Version()
	if err == migrate.ErrNilVersion {
		lg.Printf("No migrations have been applied yet (version=%d)", version)
		noVersion = true
	} else if err != nil {
		lg.Fatalf("ERROR: Migration failed unexpectedly: %v", err)
	} else {
		lg.Printf("Migration at step %d (dirty=%t)", version, dirty)
	}
	if dirty && schema.forceStep < 0 {
		lg.Printf("Migration is dirty and no --db-force-step specified, forcing current version")
		// Migration is dirty and no version to force was specified.
		// Force the current version to clear the dirty flag.
		// This situation should generally be avoided.
		err = m.Force(int(version))
		if err != nil {
			lg.Fatalf("ERROR: Forcing current version to clear dirty flag failed: %v", err)
		}
		lg.Printf("Forcing current version to clear dirty flag succeeded")
	}

	if noVersion || version != target {
		// Fresh install, or current version does not match the target version.
		// Migrate up or down from current version to target version.
		switch {
		case noVersion:
			lg.Printf("Migration: Initial install, target version %d", target)
		case version < target:
			lg.Printf("Migration: DB at version %d, target version %d; upgrading", version, target)
		default:
			lg.Printf("Migration: DB at version %d, target version %d; downgrading", version, target)
		}
		err = m.Migrate(target)
		if err == migrate.ErrNoChange {
			lg.Printf("Migration: No changes applied (none needed)")
		} else if err != nil {
			lg.Fatalf("ERROR: Migration failed: %v", err)
		} else {
			lg.Printf("Migration succeeded")
		}
	} else {
		lg.Printf("Migration: Already at target version (%d), nothing to do", version)
	}
	lg.Printf("Checking resulting migration version")
	version, dirty, err = m.Version()
	if err == migrate.ErrNilVersion {
		lg.Printf("WARNING: No version after migration")
	} else if err != nil {
		lg.Fatalf("ERROR: migration.Version() failed: %v", err)
	} else {
		lg.Printf("Migration at version %d (dirty=%t)", version, dirty)
	}
}
