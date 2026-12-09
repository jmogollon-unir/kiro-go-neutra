// Package repositories implementa el acceso a datos sobre database/sql.
package repositories

import (
	"errors"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var (
	// ErrNotFound indica que no existe el registro buscado.
	ErrNotFound = errors.New("registro no encontrado")
	// ErrEmailTaken indica que ya existe un usuario con ese correo.
	ErrEmailTaken = errors.New("el correo ya está registrado")
	// ErrNameTaken indica que ya existe una organización con ese nombre.
	ErrNameTaken = errors.New("el nombre de la organización ya existe")
)

// ts convierte un instante a segundos Unix (UTC) para almacenarlo.
func ts(t time.Time) int64 { return t.Unix() }

// fromTS convierte segundos Unix a time.Time en UTC.
func fromTS(sec int64) time.Time { return time.Unix(sec, 0).UTC() }

// isUniqueViolation detecta un error de restricción UNIQUE de SQLite.
func isUniqueViolation(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE ||
			se.Code() == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY
	}
	return false
}
