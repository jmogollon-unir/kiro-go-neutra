package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"ticketflow/internal/models"
)

// UserRepository gestiona la tabla users.
type UserRepository struct {
	db *sql.DB
}

// NewUserRepository crea el repositorio de usuarios.
func NewUserRepository(db *sql.DB) *UserRepository {
	return &UserRepository{db: db}
}

// userSelect lee un usuario junto con el estado de su organización.
const userSelect = `SELECT u.id, u.email, u.name, u.password_hash, u.role, u.organization_id,
       u.active, COALESCE(o.active, 1), u.created_at
  FROM users u
  LEFT JOIN organizations o ON o.id = u.organization_id`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(row rowScanner) (*models.User, error) {
	var (
		u         models.User
		org       sql.NullInt64
		active    int
		orgActive int
		created   int64
	)
	if err := row.Scan(&u.ID, &u.Email, &u.Name, &u.PasswordHash, &u.Role, &org, &active, &orgActive, &created); err != nil {
		return nil, err
	}
	if org.Valid {
		id := org.Int64
		u.OrganizationID = &id
	}
	u.Active = active == 1
	u.OrganizationActive = orgActive == 1
	u.CreatedAt = fromTS(created)
	return &u, nil
}

func nullInt64(p *int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *p, Valid: true}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Create inserta el usuario y rellena su ID. Devuelve ErrEmailTaken si el correo ya existe.
func (r *UserRepository) Create(ctx context.Context, u *models.User) error {
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO users (email, name, password_hash, role, organization_id, active, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		u.Email, u.Name, u.PasswordHash, string(u.Role), nullInt64(u.OrganizationID), boolInt(u.Active), ts(u.CreatedAt))
	if err != nil {
		if isUniqueViolation(err) {
			return ErrEmailTaken
		}
		return fmt.Errorf("insertar usuario: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("obtener id del usuario: %w", err)
	}
	u.ID = id
	return nil
}

// FindByEmail busca un usuario por correo (ya normalizado en minúsculas).
func (r *UserRepository) FindByEmail(ctx context.Context, email string) (*models.User, error) {
	u, err := scanUser(r.db.QueryRowContext(ctx, userSelect+` WHERE u.email = ?`, email))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("buscar usuario por correo: %w", err)
	}
	return u, nil
}

// FindByID busca un usuario por su identificador.
func (r *UserRepository) FindByID(ctx context.Context, id int64) (*models.User, error) {
	u, err := scanUser(r.db.QueryRowContext(ctx, userSelect+` WHERE u.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("buscar usuario por id: %w", err)
	}
	return u, nil
}

// ListByOrganization devuelve una página de usuarios de la organización,
// ordenados por nombre, y el total de usuarios que tiene.
func (r *UserRepository) ListByOrganization(ctx context.Context, orgID int64, limit, offset int) ([]*models.User, int, error) {
	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE organization_id = ?`, orgID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("contar usuarios: %w", err)
	}

	rows, err := r.db.QueryContext(ctx,
		userSelect+` WHERE u.organization_id = ? ORDER BY u.name COLLATE NOCASE, u.id LIMIT ? OFFSET ?`,
		orgID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("listar usuarios: %w", err)
	}
	defer rows.Close()

	users := []*models.User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("leer usuario: %w", err)
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("recorrer usuarios: %w", err)
	}
	return users, total, nil
}

// ListAssignable devuelve los usuarios activos de la organización que pueden
// tener tickets asignados (agentes y administradores de organización),
// ordenados por nombre.
func (r *UserRepository) ListAssignable(ctx context.Context, orgID int64) ([]*models.User, error) {
	rows, err := r.db.QueryContext(ctx,
		userSelect+` WHERE u.organization_id = ? AND u.active = 1 AND u.role IN ('agent', 'org_admin')
		 ORDER BY u.name COLLATE NOCASE, u.id`, orgID)
	if err != nil {
		return nil, fmt.Errorf("listar agentes: %w", err)
	}
	defer rows.Close()

	users := []*models.User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("leer usuario: %w", err)
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// UpdateRole cambia el rol de un usuario. Devuelve ErrNotFound si no existe.
func (r *UserRepository) UpdateRole(ctx context.Context, id int64, role models.Role) error {
	res, err := r.db.ExecContext(ctx, `UPDATE users SET role = ? WHERE id = ?`, string(role), id)
	if err != nil {
		return fmt.Errorf("actualizar rol: %w", err)
	}
	return requireOneRow(res)
}

// SetActive activa o desactiva una cuenta. Al desactivarla se borran en la
// misma transacción todas sus sesiones, para que sus tokens dejen de valer.
// Devuelve ErrNotFound si el usuario no existe.
func (r *UserRepository) SetActive(ctx context.Context, id int64, active bool) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciar transacción: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `UPDATE users SET active = ? WHERE id = ?`, boolInt(active), id)
	if err != nil {
		return fmt.Errorf("actualizar estado del usuario: %w", err)
	}
	if err := requireOneRow(res); err != nil {
		return err
	}
	if !active {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
			return fmt.Errorf("revocar sesiones: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirmar transacción: %w", err)
	}
	return nil
}

func requireOneRow(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("contar filas: %w", err)
	}
	if n != 1 {
		return ErrNotFound
	}
	return nil
}
