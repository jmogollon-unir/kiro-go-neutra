package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"ticketflow/internal/models"
)

// OrganizationRepository gestiona la tabla organizations.
type OrganizationRepository struct {
	db *sql.DB
}

// NewOrganizationRepository crea el repositorio de organizaciones.
func NewOrganizationRepository(db *sql.DB) *OrganizationRepository {
	return &OrganizationRepository{db: db}
}

const orgColumns = "id, name, active, created_at"

func scanOrganization(row rowScanner) (*models.Organization, error) {
	var (
		o       models.Organization
		active  int
		created int64
	)
	if err := row.Scan(&o.ID, &o.Name, &active, &created); err != nil {
		return nil, err
	}
	o.Active = active == 1
	o.CreatedAt = fromTS(created)
	return &o, nil
}

// Create inserta la organización y rellena su ID. Devuelve ErrNameTaken si el
// nombre ya existe (sin distinguir mayúsculas).
func (r *OrganizationRepository) Create(ctx context.Context, o *models.Organization) error {
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO organizations (name, active, created_at) VALUES (?, ?, ?)`,
		o.Name, boolInt(o.Active), ts(o.CreatedAt))
	if err != nil {
		if isUniqueViolation(err) {
			return ErrNameTaken
		}
		return fmt.Errorf("insertar organización: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("obtener id de la organización: %w", err)
	}
	o.ID = id
	return nil
}

// FindByID busca una organización por su identificador.
func (r *OrganizationRepository) FindByID(ctx context.Context, id int64) (*models.Organization, error) {
	o, err := scanOrganization(r.db.QueryRowContext(ctx, `SELECT `+orgColumns+` FROM organizations WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("buscar organización: %w", err)
	}
	return o, nil
}

// List devuelve una página de organizaciones ordenadas por nombre y el total.
func (r *OrganizationRepository) List(ctx context.Context, limit, offset int) ([]*models.Organization, int, error) {
	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM organizations`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("contar organizaciones: %w", err)
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+orgColumns+` FROM organizations ORDER BY name COLLATE NOCASE, id LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("listar organizaciones: %w", err)
	}
	defer rows.Close()

	orgs := []*models.Organization{}
	for rows.Next() {
		o, err := scanOrganization(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("leer organización: %w", err)
		}
		orgs = append(orgs, o)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("recorrer organizaciones: %w", err)
	}
	return orgs, total, nil
}

// Deactivate desactiva la organización y borra las sesiones de todos sus
// miembros en la misma transacción. Es idempotente. Devuelve ErrNotFound si no existe.
func (r *OrganizationRepository) Deactivate(ctx context.Context, id int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciar transacción: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `UPDATE organizations SET active = 0 WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("desactivar organización: %w", err)
	}
	if err := requireOneRow(res); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM sessions WHERE user_id IN (SELECT id FROM users WHERE organization_id = ?)`, id); err != nil {
		return fmt.Errorf("revocar sesiones de la organización: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirmar transacción: %w", err)
	}
	return nil
}
