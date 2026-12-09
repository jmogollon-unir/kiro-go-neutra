package repositories

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"ticketflow/internal/models"
)

// AuditRepository gestiona la tabla audit_events. Solo permite añadir y consultar.
type AuditRepository struct {
	db        *sql.DB
	maxEvents int
}

// NewAuditRepository crea el repositorio. Con maxEvents > 0 conserva solo las
// últimas maxEvents entradas: al añadir una nueva se borran las más antiguas,
// para que la base de datos en memoria no crezca sin límite. Con 0 no se borra nada.
func NewAuditRepository(db *sql.DB, maxEvents int) *AuditRepository {
	return &AuditRepository{db: db, maxEvents: maxEvents}
}

// Create añade la entrada y rellena su ID.
func (r *AuditRepository) Create(ctx context.Context, e *models.AuditEvent) error {
	details := string(e.Details)
	if details == "" {
		details = "{}"
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciar transacción: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`INSERT INTO audit_events (created_at, actor_id, actor_email, actor_name, organization_id, action,
		                           entity_type, entity_id, details, ip, request_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ts(e.CreatedAt), nullInt64(e.ActorID), e.ActorEmail, e.ActorName, nullInt64(e.OrganizationID), e.Action,
		e.EntityType, nullInt64(e.EntityID), details, e.IP, e.RequestID)
	if err != nil {
		return fmt.Errorf("insertar entrada de auditoría: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("obtener id de la entrada: %w", err)
	}
	if r.maxEvents > 0 && id > int64(r.maxEvents) {
		// Los identificadores solo crecen, así que todo lo que quede por
		// debajo de este umbral es más antiguo que las últimas maxEvents entradas.
		if _, err := tx.ExecContext(ctx, `DELETE FROM audit_events WHERE id <= ?`, id-int64(r.maxEvents)); err != nil {
			return fmt.Errorf("aplicar el máximo de entradas: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirmar transacción: %w", err)
	}
	e.ID = id
	e.Details = []byte(details)
	return nil
}

func scanAudit(row rowScanner) (*models.AuditEvent, error) {
	var (
		e       models.AuditEvent
		actor   sql.NullInt64
		org     sql.NullInt64
		entity  sql.NullInt64
		created int64
		details string
	)
	err := row.Scan(&e.ID, &created, &actor, &e.ActorEmail, &e.ActorName, &org, &e.Action,
		&e.EntityType, &entity, &details, &e.IP, &e.RequestID)
	if err != nil {
		return nil, err
	}
	e.CreatedAt = fromTS(created)
	if actor.Valid {
		v := actor.Int64
		e.ActorID = &v
	}
	if org.Valid {
		v := org.Int64
		e.OrganizationID = &v
	}
	if entity.Valid {
		v := entity.Int64
		e.EntityID = &v
	}
	e.Details = []byte(details)
	return &e, nil
}

const auditColumns = `id, created_at, actor_id, actor_email, actor_name, organization_id, action,
       entity_type, entity_id, details, ip, request_id`

// auditWhere construye las condiciones del filtro, siempre con parámetros.
func auditWhere(f models.AuditFilter) (string, []any) {
	var (
		conds []string
		args  []any
	)
	add := func(cond string, a ...any) {
		conds = append(conds, cond)
		args = append(args, a...)
	}
	if f.OrganizationID != nil {
		add("organization_id = ?", *f.OrganizationID)
	}
	if f.ActorID != nil {
		add("actor_id = ?", *f.ActorID)
	}
	if f.Action != "" {
		add("action = ?", f.Action)
	}
	if f.ActionPrefix != "" {
		add(`action LIKE ? ESCAPE '\'`, escapeLike(f.ActionPrefix)+"%")
	}
	if f.EntityType != "" {
		add("entity_type = ?", f.EntityType)
	}
	if f.EntityID != nil {
		add("entity_id = ?", *f.EntityID)
	}
	if f.From != nil {
		add("created_at >= ?", ts(*f.From))
	}
	if f.To != nil {
		add("created_at <= ?", ts(*f.To))
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// List devuelve una página de entradas que cumplen el filtro, ordenadas por
// fecha (la de entrada es el identificador, que crece con el tiempo), y el total.
func (r *AuditRepository) List(ctx context.Context, f models.AuditFilter) ([]*models.AuditEvent, int, error) {
	cond, args := auditWhere(f)
	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events`+cond, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("contar entradas de auditoría: %w", err)
	}
	dir := "ASC"
	if f.Desc {
		dir = "DESC"
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+auditColumns+` FROM audit_events`+cond+` ORDER BY id `+dir+` LIMIT ? OFFSET ?`,
		append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("listar entradas de auditoría: %w", err)
	}
	defer rows.Close()

	events := []*models.AuditEvent{}
	for rows.Next() {
		e, err := scanAudit(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("leer entrada de auditoría: %w", err)
		}
		events = append(events, e)
	}
	return events, total, rows.Err()
}
