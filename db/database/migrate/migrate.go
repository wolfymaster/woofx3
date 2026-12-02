package main

import (
	"fmt"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/wolfymaster/woofx3/db/database"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/eventnames"
	"gorm.io/gorm"
)

// Migrate runs all migrations for the dialect of the open connection.
func Migrate(db *gorm.DB, dialect database.Dialect) error {
	chain, err := migrations.For(dialect)
	if err != nil {
		return err
	}
	return gormigrate.New(db, migrations.Options, chain).Migrate()
}

// Rollback rolls back the last migration for the dialect of the open connection.
func Rollback(db *gorm.DB, dialect database.Dialect) error {
	chain, err := migrations.For(dialect)
	if err != nil {
		return err
	}
	return gormigrate.New(db, migrations.Options, chain).RollbackLast()
}

func eventNamesDialect(dialect database.Dialect) (eventnames.Dialect, error) {
	switch dialect {
	case database.DialectPostgres:
		return eventnames.PostgresDialect(), nil
	case database.DialectSQLite:
		return eventnames.SQLiteDialect(), nil
	}
	return eventnames.Dialect{}, fmt.Errorf("no event name rewrite for dialect %q", dialect)
}

// EventNamesPlan reports what migration 0083 would rewrite in the database as
// it is now, and changes nothing.
func EventNamesPlan(db *gorm.DB, dialect database.Dialect) (eventnames.Report, error) {
	d, err := eventNamesDialect(dialect)
	if err != nil {
		return nil, err
	}
	return eventnames.Plan(db, d)
}

// EventNamesRestore puts back the event names migration 0083 journaled.
func EventNamesRestore(db *gorm.DB, dialect database.Dialect) (eventnames.Report, error) {
	d, err := eventNamesDialect(dialect)
	if err != nil {
		return nil, err
	}
	var report eventnames.Report
	err = db.Transaction(func(tx *gorm.DB) error {
		var restoreErr error
		report, restoreErr = eventnames.Restore(tx, d)
		return restoreErr
	})
	return report, err
}
