// Package database abre la base de datos SQLite en memoria y aplica el esquema.
package database

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"sort"

	// Driver SQLite en Go puro (sin CGO).
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// memoryDSN abre una base en memoria con claves foráneas activas.
const memoryDSN = "file::memory:?_pragma=foreign_keys(1)"

// OpenMemory abre una base de datos SQLite en memoria nueva y aplica las migraciones.
//
// Cada conexión a ":memory:" tiene su propia base, así que el pool se limita a
// una sola conexión que nunca se cierra por inactividad. Con una sola conexión,
// el código que use una transacción no debe lanzar otras consultas mientras
// la transacción esté abierta.
func OpenMemory(ctx context.Context) (*sql.DB, error) {
	db, err := sql.Open("sqlite", memoryDSN)
	if err != nil {
		return nil, fmt.Errorf("abrir base de datos: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(0)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("conectar con la base de datos: %w", err)
	}
	if err := Migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// Migrate ejecuta en orden alfabético los archivos migrations/*.sql. Como la
// base de datos es siempre nueva al arrancar, no se guarda un historial.
func Migrate(ctx context.Context, db *sql.DB) error {
	names, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("listar migraciones: %w", err)
	}
	sort.Strings(names)
	for _, name := range names {
		script, err := migrationFiles.ReadFile(name)
		if err != nil {
			return fmt.Errorf("leer %s: %w", name, err)
		}
		if _, err := db.ExecContext(ctx, string(script)); err != nil {
			return fmt.Errorf("aplicar %s: %w", name, err)
		}
	}
	return nil
}
