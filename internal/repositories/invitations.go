package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"ticketflow/internal/models"
)

// InvitationRepository gestiona la tabla invitations.
type InvitationRepository struct {
	db *sql.DB
}

// NewInvitationRepository crea el repositorio de invitaciones.
func NewInvitationRepository(db *sql.DB) *InvitationRepository {
	return &InvitationRepository{db: db}
}

// Replace guarda una invitación nueva y elimina las pendientes anteriores para
// el mismo correo y organización, de modo que solo el último enlace es válido.
func (r *InvitationRepository) Replace(ctx context.Context, inv *models.Invitation) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciar transacción: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM invitations WHERE organization_id = ? AND email = ? AND accepted_at IS NULL`,
		inv.OrganizationID, inv.Email); err != nil {
		return fmt.Errorf("eliminar invitaciones anteriores: %w", err)
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO invitations (organization_id, email, role, token_hash, invited_by, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		inv.OrganizationID, inv.Email, string(inv.Role), inv.TokenHash, inv.InvitedBy, ts(inv.CreatedAt), ts(inv.ExpiresAt))
	if err != nil {
		return fmt.Errorf("insertar invitación: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("obtener id de la invitación: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirmar transacción: %w", err)
	}
	inv.ID = id
	return nil
}

// FindPendingByTokenHash devuelve la invitación con ese hash de token que no
// se ha aceptado ni ha expirado en el instante now.
func (r *InvitationRepository) FindPendingByTokenHash(ctx context.Context, tokenHash string, now time.Time) (*models.Invitation, error) {
	var (
		inv     models.Invitation
		created int64
		expires int64
	)
	err := r.db.QueryRowContext(ctx,
		`SELECT id, organization_id, email, role, token_hash, invited_by, created_at, expires_at
		   FROM invitations
		  WHERE token_hash = ? AND accepted_at IS NULL AND expires_at > ?`,
		tokenHash, ts(now)).
		Scan(&inv.ID, &inv.OrganizationID, &inv.Email, &inv.Role, &inv.TokenHash, &inv.InvitedBy, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("buscar invitación: %w", err)
	}
	inv.CreatedAt = fromTS(created)
	inv.ExpiresAt = fromTS(expires)
	return &inv, nil
}

// Accept consume la invitación y crea la cuenta en una sola transacción.
// Devuelve ErrNotFound si la invitación ya se usó o expiró, lo que garantiza que
// solo una petición puede aceptarla, y ErrEmailTaken si el correo ya tiene
// cuenta (en cuyo caso la invitación queda sin consumir).
func (r *InvitationRepository) Accept(ctx context.Context, invitationID int64, u *models.User, now time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciar transacción: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`UPDATE invitations SET accepted_at = ?
		  WHERE id = ? AND accepted_at IS NULL AND expires_at > ?`,
		ts(now), invitationID, ts(now))
	if err != nil {
		return fmt.Errorf("marcar invitación como aceptada: %w", err)
	}
	if err := requireOneRow(res); err != nil {
		return err
	}

	ins, err := tx.ExecContext(ctx,
		`INSERT INTO users (email, name, password_hash, role, organization_id, active, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		u.Email, u.Name, u.PasswordHash, string(u.Role), nullInt64(u.OrganizationID), boolInt(u.Active), ts(u.CreatedAt))
	if err != nil {
		if isUniqueViolation(err) {
			return ErrEmailTaken
		}
		return fmt.Errorf("crear usuario: %w", err)
	}
	id, err := ins.LastInsertId()
	if err != nil {
		return fmt.Errorf("obtener id del usuario: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirmar transacción: %w", err)
	}
	u.ID = id
	return nil
}
