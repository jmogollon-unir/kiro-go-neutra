package repositories

import (
	"context"
	"database/sql"
	"fmt"

	"ticketflow/internal/models"
)

// NotificationRepository gestiona la tabla notifications.
type NotificationRepository struct {
	db   *sql.DB
	maxN int
}

// NewNotificationRepository crea el repositorio. Con maxRows > 0 conserva solo
// las últimas maxRows notificaciones, igual que el registro de auditoría.
func NewNotificationRepository(db *sql.DB, maxRows int) *NotificationRepository {
	return &NotificationRepository{db: db, maxN: maxRows}
}

// Create guarda la notificación y rellena su ID.
func (r *NotificationRepository) Create(ctx context.Context, n *models.Notification) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciar transacción: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`INSERT INTO notifications (user_id, email, kind, subject, body, ticket_id, status, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		nullInt64(n.UserID), n.Email, n.Kind, n.Subject, n.Body, nullInt64(n.TicketID), n.Status, ts(n.CreatedAt))
	if err != nil {
		return fmt.Errorf("insertar notificación: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("obtener id de la notificación: %w", err)
	}
	if r.maxN > 0 && id > int64(r.maxN) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM notifications WHERE id <= ?`, id-int64(r.maxN)); err != nil {
			return fmt.Errorf("aplicar el máximo de notificaciones: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirmar transacción: %w", err)
	}
	n.ID = id
	return nil
}

// ListForUser devuelve las notificaciones de un usuario, de la más reciente a la
// más antigua, y el total. Son las enviadas a su cuenta y las que se enviaron a
// su correo antes de que tuviera cuenta (la invitación). Con kind distinto de
// vacío, solo las de ese tipo.
func (r *NotificationRepository) ListForUser(ctx context.Context, userID int64, email, kind string, limit, offset int) ([]*models.Notification, int, error) {
	cond := ` WHERE (user_id = ? OR (user_id IS NULL AND email = ?))`
	args := []any{userID, email}
	if kind != "" {
		cond += ` AND kind = ?`
		args = append(args, kind)
	}

	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications`+cond, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("contar notificaciones: %w", err)
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, user_id, email, kind, subject, body, ticket_id, status, created_at
		   FROM notifications`+cond+` ORDER BY id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("listar notificaciones: %w", err)
	}
	defer rows.Close()

	out := []*models.Notification{}
	for rows.Next() {
		var (
			n       models.Notification
			user    sql.NullInt64
			ticket  sql.NullInt64
			created int64
		)
		if err := rows.Scan(&n.ID, &user, &n.Email, &n.Kind, &n.Subject, &n.Body, &ticket, &n.Status, &created); err != nil {
			return nil, 0, fmt.Errorf("leer notificación: %w", err)
		}
		if user.Valid {
			v := user.Int64
			n.UserID = &v
		}
		if ticket.Valid {
			v := ticket.Int64
			n.TicketID = &v
		}
		n.CreatedAt = fromTS(created)
		out = append(out, &n)
	}
	return out, total, rows.Err()
}
