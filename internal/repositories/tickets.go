package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"ticketflow/internal/models"
)

// TicketRepository gestiona las tablas tickets y ticket_tags.
type TicketRepository struct {
	db *sql.DB
}

// NewTicketRepository crea el repositorio de tickets.
func NewTicketRepository(db *sql.DB) *TicketRepository {
	return &TicketRepository{db: db}
}

const ticketSelect = `SELECT t.id, t.organization_id, o.name, t.title, t.description, t.priority, t.status,
       t.category, t.creator_id, c.name, t.assignee_id, COALESCE(a.name, ''), t.created_at, t.updated_at
  FROM tickets t
  JOIN organizations o ON o.id = t.organization_id
  JOIN users c ON c.id = t.creator_id
  LEFT JOIN users a ON a.id = t.assignee_id`

// ticketSortSQL traduce los campos de ordenación permitidos a expresiones SQL.
// Es una lista cerrada: el texto que envía el cliente nunca se inserta en la
// consulta, solo se usa como clave de este mapa.
var ticketSortSQL = map[string]string{
	"id":              "t.id",
	"title":           "t.title COLLATE NOCASE",
	"description":     "t.description COLLATE NOCASE",
	"priority":        "CASE t.priority WHEN 'low' THEN 1 WHEN 'medium' THEN 2 WHEN 'high' THEN 3 ELSE 4 END",
	"status":          "CASE t.status WHEN 'open' THEN 1 WHEN 'in_progress' THEN 2 WHEN 'on_hold' THEN 3 WHEN 'resolved' THEN 4 ELSE 5 END",
	"category":        "t.category",
	"organization_id": "t.organization_id",
	"creator_id":      "t.creator_id",
	"assignee_id":     "t.assignee_id",
	"created_at":      "t.created_at",
	"updated_at":      "t.updated_at",
}

func scanTicket(row rowScanner) (*models.Ticket, error) {
	var (
		t        models.Ticket
		assignee sql.NullInt64
		created  int64
		updated  int64
	)
	err := row.Scan(&t.ID, &t.OrganizationID, &t.OrganizationName, &t.Title, &t.Description, &t.Priority, &t.Status,
		&t.Category, &t.CreatorID, &t.CreatorName, &assignee, &t.AssigneeName, &created, &updated)
	if err != nil {
		return nil, err
	}
	if assignee.Valid {
		id := assignee.Int64
		t.AssigneeID = &id
	}
	t.CreatedAt, t.UpdatedAt = fromTS(created), fromTS(updated)
	t.Tags = []string{}
	return &t, nil
}

func searchText(title, description string) string {
	return strings.ToLower(title + "\n" + description)
}

// Create inserta el ticket con sus etiquetas y rellena su ID y los nombres
// de organización y creador.
func (r *TicketRepository) Create(ctx context.Context, t *models.Ticket) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciar transacción: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`INSERT INTO tickets (organization_id, title, description, search_text, priority, status, category,
		                      creator_id, assignee_id, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.OrganizationID, t.Title, t.Description, searchText(t.Title, t.Description), string(t.Priority), string(t.Status),
		t.Category, t.CreatorID, nullInt64(t.AssigneeID), ts(t.CreatedAt), ts(t.UpdatedAt))
	if err != nil {
		return fmt.Errorf("insertar ticket: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("obtener id del ticket: %w", err)
	}
	if err := replaceTags(ctx, tx, id, t.Tags); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirmar transacción: %w", err)
	}
	t.ID = id
	return nil
}

func replaceTags(ctx context.Context, tx *sql.Tx, ticketID int64, tags []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM ticket_tags WHERE ticket_id = ?`, ticketID); err != nil {
		return fmt.Errorf("borrar etiquetas: %w", err)
	}
	for _, tag := range tags {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ticket_tags (ticket_id, tag) VALUES (?, ?)`, ticketID, tag); err != nil {
			return fmt.Errorf("insertar etiqueta: %w", err)
		}
	}
	return nil
}

// loadTags rellena las etiquetas de los tickets con una sola consulta.
func (r *TicketRepository) loadTags(ctx context.Context, tickets []*models.Ticket) error {
	if len(tickets) == 0 {
		return nil
	}
	byID := make(map[int64]*models.Ticket, len(tickets))
	args := make([]any, 0, len(tickets))
	for _, t := range tickets {
		byID[t.ID] = t
		args = append(args, t.ID)
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT ticket_id, tag FROM ticket_tags WHERE ticket_id IN (`+placeholders(len(args))+`) ORDER BY ticket_id, tag`, args...)
	if err != nil {
		return fmt.Errorf("leer etiquetas: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id  int64
			tag string
		)
		if err := rows.Scan(&id, &tag); err != nil {
			return fmt.Errorf("leer etiqueta: %w", err)
		}
		byID[id].Tags = append(byID[id].Tags, tag)
	}
	return rows.Err()
}

// placeholders devuelve "?, ?, ?" con n marcadores.
func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// FindByID devuelve el ticket con sus etiquetas. Devuelve ErrNotFound si no existe.
func (r *TicketRepository) FindByID(ctx context.Context, id int64) (*models.Ticket, error) {
	t, err := scanTicket(r.db.QueryRowContext(ctx, ticketSelect+` WHERE t.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("buscar ticket: %w", err)
	}
	if err := r.loadTags(ctx, []*models.Ticket{t}); err != nil {
		return nil, err
	}
	return t, nil
}

// escapeLike escapa los comodines de LIKE para que el texto se busque tal cual.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// where construye las condiciones del filtro. Todos los valores van como
// parámetros; el SQL solo contiene fragmentos fijos. Con includeStatus=false
// se ignora el filtro de estado (lo usa el recuento por estado).
func where(f models.TicketFilter, includeStatus bool) (string, []any) {
	var (
		conds []string
		args  []any
	)
	add := func(cond string, a ...any) {
		conds = append(conds, cond)
		args = append(args, a...)
	}
	if f.OrganizationID != nil {
		add("t.organization_id = ?", *f.OrganizationID)
	}
	if f.CreatorID != nil {
		add("t.creator_id = ?", *f.CreatorID)
	}
	if includeStatus && len(f.Statuses) > 0 {
		vals := make([]any, len(f.Statuses))
		for i, s := range f.Statuses {
			vals[i] = string(s)
		}
		add("t.status IN ("+placeholders(len(vals))+")", vals...)
	}
	if len(f.Priorities) > 0 {
		vals := make([]any, len(f.Priorities))
		for i, p := range f.Priorities {
			vals[i] = string(p)
		}
		add("t.priority IN ("+placeholders(len(vals))+")", vals...)
	}
	if f.Category != "" {
		add("t.category = ?", f.Category)
	}
	for _, tag := range f.Tags {
		add("EXISTS (SELECT 1 FROM ticket_tags g WHERE g.ticket_id = t.id AND g.tag = ?)", tag)
	}
	switch {
	case f.Unassigned:
		add("t.assignee_id IS NULL")
	case f.AssigneeID != nil:
		add("t.assignee_id = ?", *f.AssigneeID)
	}
	for _, term := range f.Terms {
		add(`t.search_text LIKE ? ESCAPE '\'`, "%"+escapeLike(term)+"%")
	}
	if f.CreatedFrom != nil {
		add("t.created_at >= ?", ts(*f.CreatedFrom))
	}
	if f.CreatedTo != nil {
		add("t.created_at <= ?", ts(*f.CreatedTo))
	}
	if f.UpdatedFrom != nil {
		add("t.updated_at >= ?", ts(*f.UpdatedFrom))
	}
	if f.UpdatedTo != nil {
		add("t.updated_at <= ?", ts(*f.UpdatedTo))
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// List devuelve una página de tickets que cumplen el filtro y el total sin paginar.
func (r *TicketRepository) List(ctx context.Context, f models.TicketFilter) ([]*models.Ticket, int, error) {
	sortKey := f.Sort
	if sortKey == "" {
		sortKey = "created_at"
	}
	orderExpr, ok := ticketSortSQL[sortKey]
	if !ok {
		return nil, 0, fmt.Errorf("campo de ordenación no válido: %q", sortKey)
	}
	dir := "ASC"
	if f.Desc {
		dir = "DESC"
	}
	cond, args := where(f, true)

	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets t`+cond, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("contar tickets: %w", err)
	}

	query := ticketSelect + cond + " ORDER BY " + orderExpr + " " + dir + ", t.id " + dir + " LIMIT ? OFFSET ?"
	rows, err := r.db.QueryContext(ctx, query, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("listar tickets: %w", err)
	}
	defer rows.Close()

	tickets := []*models.Ticket{}
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("leer ticket: %w", err)
		}
		tickets = append(tickets, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("recorrer tickets: %w", err)
	}
	rows.Close()
	if err := r.loadTags(ctx, tickets); err != nil {
		return nil, 0, err
	}
	return tickets, total, nil
}

// CountByStatus cuenta los tickets que cumplen el filtro (sin su condición de
// estado) agrupados por estado. Los estados sin tickets figuran con 0.
func (r *TicketRepository) CountByStatus(ctx context.Context, f models.TicketFilter) (map[models.TicketStatus]int, error) {
	cond, args := where(f, false)
	rows, err := r.db.QueryContext(ctx, `SELECT t.status, COUNT(*) FROM tickets t`+cond+` GROUP BY t.status`, args...)
	if err != nil {
		return nil, fmt.Errorf("contar tickets por estado: %w", err)
	}
	defer rows.Close()

	counts := make(map[models.TicketStatus]int, len(models.TicketStatuses))
	for _, s := range models.TicketStatuses {
		counts[s] = 0
	}
	for rows.Next() {
		var (
			status models.TicketStatus
			n      int
		)
		if err := rows.Scan(&status, &n); err != nil {
			return nil, fmt.Errorf("leer recuento: %w", err)
		}
		counts[status] = n
	}
	return counts, rows.Err()
}

// CountByAssigneeAndStatus cuenta los tickets que cumplen el filtro agrupados
// por agente y estado. Los tickets sin agente forman un grupo con AssigneeID nil.
// El orden de los grupos no está definido.
func (r *TicketRepository) CountByAssigneeAndStatus(ctx context.Context, f models.TicketFilter) ([]models.AssigneeStatusCount, error) {
	cond, args := where(f, true)
	rows, err := r.db.QueryContext(ctx,
		`SELECT t.assignee_id, COALESCE(a.name, ''), t.status, COUNT(*)
		   FROM tickets t
		   LEFT JOIN users a ON a.id = t.assignee_id`+cond+`
		  GROUP BY t.assignee_id, t.status`, args...)
	if err != nil {
		return nil, fmt.Errorf("contar tickets por agente: %w", err)
	}
	defer rows.Close()

	var out []models.AssigneeStatusCount
	for rows.Next() {
		var (
			c        models.AssigneeStatusCount
			assignee sql.NullInt64
		)
		if err := rows.Scan(&assignee, &c.AssigneeName, &c.Status, &c.Count); err != nil {
			return nil, fmt.Errorf("leer recuento: %w", err)
		}
		if assignee.Valid {
			id := assignee.Int64
			c.AssigneeID = &id
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Update aplica los cambios parciales en una transacción: lee los valores
// actuales y escribe los resultantes, de modo que dos actualizaciones de
// campos distintos no se pisan. Devuelve ErrNotFound si el ticket no existe.
func (r *TicketRepository) Update(ctx context.Context, id int64, p models.TicketPatch, now time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciar transacción: %w", err)
	}
	defer tx.Rollback()

	var (
		title, description, category string
		priority                     models.TicketPriority
	)
	err = tx.QueryRowContext(ctx, `SELECT title, description, priority, category FROM tickets WHERE id = ?`, id).
		Scan(&title, &description, &priority, &category)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("leer ticket: %w", err)
	}
	if p.Title != nil {
		title = *p.Title
	}
	if p.Description != nil {
		description = *p.Description
	}
	if p.Priority != nil {
		priority = *p.Priority
	}
	if p.Category != nil {
		category = *p.Category
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE tickets SET title = ?, description = ?, search_text = ?, priority = ?, category = ?, updated_at = ? WHERE id = ?`,
		title, description, searchText(title, description), string(priority), category, ts(now), id); err != nil {
		return fmt.Errorf("actualizar ticket: %w", err)
	}
	if p.Tags != nil {
		if err := replaceTags(ctx, tx, id, *p.Tags); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirmar transacción: %w", err)
	}
	return nil
}

// SetStatus cambia el estado. Devuelve ErrNotFound si el ticket no existe.
func (r *TicketRepository) SetStatus(ctx context.Context, id int64, status models.TicketStatus, now time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE tickets SET status = ?, updated_at = ? WHERE id = ?`, string(status), ts(now), id)
	if err != nil {
		return fmt.Errorf("cambiar estado: %w", err)
	}
	return requireOneRow(res)
}

// SetAssignee asigna el ticket a un usuario, o lo deja sin asignar si es nil.
// Devuelve ErrNotFound si el ticket no existe.
func (r *TicketRepository) SetAssignee(ctx context.Context, id int64, assignee *int64, now time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE tickets SET assignee_id = ?, updated_at = ? WHERE id = ?`, nullInt64(assignee), ts(now), id)
	if err != nil {
		return fmt.Errorf("asignar ticket: %w", err)
	}
	return requireOneRow(res)
}

// Delete elimina el ticket y sus etiquetas. Devuelve ErrNotFound si no existe.
func (r *TicketRepository) Delete(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM tickets WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("eliminar ticket: %w", err)
	}
	return requireOneRow(res)
}
