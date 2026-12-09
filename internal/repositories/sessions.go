package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"ticketflow/internal/models"
)

// SessionRepository gestiona la tabla sessions.
type SessionRepository struct {
	db *sql.DB
}

// NewSessionRepository crea el repositorio de sesiones.
func NewSessionRepository(db *sql.DB) *SessionRepository {
	return &SessionRepository{db: db}
}

// Create inserta la sesión y rellena su ID.
func (r *SessionRepository) Create(ctx context.Context, s *models.Session) error {
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		s.TokenHash, s.UserID, ts(s.CreatedAt), ts(s.ExpiresAt))
	if err != nil {
		return fmt.Errorf("insertar sesión: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("obtener id de la sesión: %w", err)
	}
	s.ID = id
	return nil
}

// FindUserByTokenHash devuelve el usuario dueño de una sesión que no ha
// expirado en el instante now. Devuelve ErrNotFound si no existe, ha expirado,
// o si la cuenta o su organización están desactivadas.
func (r *SessionRepository) FindUserByTokenHash(ctx context.Context, tokenHash string, now time.Time) (*models.User, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT u.id, u.email, u.name, u.password_hash, u.role, u.organization_id,
		        u.active, COALESCE(o.active, 1), u.created_at
		   FROM sessions s
		   JOIN users u ON u.id = s.user_id
		   LEFT JOIN organizations o ON o.id = u.organization_id
		  WHERE s.token_hash = ? AND s.expires_at > ?
		    AND u.active = 1 AND COALESCE(o.active, 1) = 1`,
		tokenHash, ts(now))
	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("buscar sesión: %w", err)
	}
	return u, nil
}

// DeleteByTokenHash elimina una sesión. No falla si no existe.
func (r *SessionRepository) DeleteByTokenHash(ctx context.Context, tokenHash string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash); err != nil {
		return fmt.Errorf("eliminar sesión: %w", err)
	}
	return nil
}

// DeleteExpired elimina las sesiones expiradas en el instante now y devuelve cuántas.
func (r *SessionRepository) DeleteExpired(ctx context.Context, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, ts(now))
	if err != nil {
		return 0, fmt.Errorf("eliminar sesiones expiradas: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("contar sesiones eliminadas: %w", err)
	}
	return n, nil
}

// CountByUser devuelve cuántas sesiones (vigentes o no) tiene un usuario.
func (r *SessionRepository) CountByUser(ctx context.Context, userID int64) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE user_id = ?`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("contar sesiones: %w", err)
	}
	return n, nil
}
