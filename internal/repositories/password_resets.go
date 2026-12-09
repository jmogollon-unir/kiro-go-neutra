package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"ticketflow/internal/models"
)

// PasswordResetRepository gestiona la tabla password_resets.
type PasswordResetRepository struct {
	db *sql.DB
}

// NewPasswordResetRepository crea el repositorio de códigos de recuperación.
func NewPasswordResetRepository(db *sql.DB) *PasswordResetRepository {
	return &PasswordResetRepository{db: db}
}

// Replace guarda un código nuevo para el usuario y elimina los anteriores en
// la misma transacción, de modo que solo el último código es válido.
func (r *PasswordResetRepository) Replace(ctx context.Context, pr *models.PasswordReset) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciar transacción: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM password_resets WHERE user_id = ?`, pr.UserID); err != nil {
		return fmt.Errorf("eliminar códigos anteriores: %w", err)
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO password_resets (user_id, code_hash, attempts, created_at, expires_at) VALUES (?, ?, 0, ?, ?)`,
		pr.UserID, pr.CodeHash, ts(pr.CreatedAt), ts(pr.ExpiresAt))
	if err != nil {
		return fmt.Errorf("insertar código: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("obtener id del código: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirmar transacción: %w", err)
	}
	pr.ID = id
	pr.Attempts = 0
	return nil
}

// FindActiveByUser devuelve el código de recuperación vigente del usuario:
// no usado y no expirado en el instante now.
func (r *PasswordResetRepository) FindActiveByUser(ctx context.Context, userID int64, now time.Time) (*models.PasswordReset, error) {
	var (
		pr      models.PasswordReset
		created int64
		expires int64
		used    sql.NullInt64
	)
	err := r.db.QueryRowContext(ctx,
		`SELECT id, user_id, code_hash, attempts, created_at, expires_at, used_at
		   FROM password_resets
		  WHERE user_id = ? AND used_at IS NULL AND expires_at > ?
		  ORDER BY id DESC LIMIT 1`,
		userID, ts(now)).Scan(&pr.ID, &pr.UserID, &pr.CodeHash, &pr.Attempts, &created, &expires, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("buscar código de recuperación: %w", err)
	}
	pr.CreatedAt = fromTS(created)
	pr.ExpiresAt = fromTS(expires)
	if used.Valid {
		t := fromTS(used.Int64)
		pr.UsedAt = &t
	}
	return &pr, nil
}

// ConsumeAttempt suma un intento al código si todavía no ha agotado maxAttempts.
// Devuelve false si el código ya no admite más intentos o ya fue usado. Al
// hacerlo en una sola sentencia UPDATE, dos peticiones simultáneas no pueden
// superar el límite.
func (r *PasswordResetRepository) ConsumeAttempt(ctx context.Context, id int64, maxAttempts int) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE password_resets SET attempts = attempts + 1
		  WHERE id = ? AND used_at IS NULL AND attempts < ?`,
		id, maxAttempts)
	if err != nil {
		return false, fmt.Errorf("registrar intento: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("contar filas: %w", err)
	}
	return n == 1, nil
}

// Complete consume el código y aplica el cambio de contraseña en una sola
// transacción: marca el código como usado, guarda el nuevo hash y revoca todas
// las sesiones del usuario. Devuelve ErrNotFound si el código ya fue usado o
// expiró, lo que garantiza que solo una petición puede consumirlo.
func (r *PasswordResetRepository) Complete(ctx context.Context, resetID, userID int64, newPasswordHash string, now time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciar transacción: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`UPDATE password_resets SET used_at = ?
		  WHERE id = ? AND user_id = ? AND used_at IS NULL AND expires_at > ?`,
		ts(now), resetID, userID, ts(now))
	if err != nil {
		return fmt.Errorf("marcar código como usado: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("contar filas: %w", err)
	}
	if n != 1 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, newPasswordHash, userID); err != nil {
		return fmt.Errorf("actualizar contraseña: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("revocar sesiones: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirmar transacción: %w", err)
	}
	return nil
}
