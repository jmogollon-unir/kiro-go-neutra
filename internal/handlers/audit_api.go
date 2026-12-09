package handlers

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
)

// AuditService es lo que los handlers necesitan del servicio de auditoría.
type AuditService interface {
	List(ctx context.Context, actor *models.User, q services.AuditQuery) (*models.Page[*models.AuditEvent], error)
}

// NotificationService es lo que los handlers necesitan del servicio de notificaciones.
type NotificationService interface {
	List(ctx context.Context, user *models.User, q services.NotificationQuery) (*models.Page[*models.Notification], error)
}

// auditQueryParams son los únicos parámetros que acepta la consulta de auditoría.
var auditQueryParams = map[string]bool{
	"action": true, "user_id": true, "entity_type": true, "entity_id": true, "organization_id": true,
	"from": true, "to": true, "dir": true, "limit": true, "offset": true,
}

// parseAuditQuery convierte los parámetros de la URL en una consulta de
// auditoría. Solo comprueba el formato; los valores (acciones, tipos de
// entidad) los valida el servicio. Los parámetros vacíos se ignoran.
func parseAuditQuery(values url.Values) (services.AuditQuery, error) {
	var q services.AuditQuery
	for name, vals := range values {
		if !auditQueryParams[name] {
			return q, &queryError{name, "parámetro desconocido"}
		}
		if len(vals) > 1 {
			return q, &queryError{name, "no puede repetirse"}
		}
	}
	one := func(name string) string { return strings.TrimSpace(values.Get(name)) }

	q.Action, q.EntityType, q.Dir = one("action"), one("entity_type"), one("dir")
	var err error
	for _, p := range []struct {
		name string
		dst  **int64
	}{{"user_id", &q.ActorID}, {"entity_id", &q.EntityID}, {"organization_id", &q.OrganizationID}} {
		if v := one(p.name); v != "" {
			if *p.dst, err = parseID(v); err != nil {
				return q, &queryError{p.name, "debe ser un identificador numérico"}
			}
		}
	}
	if v := one("from"); v != "" {
		t, err := parseQueryTime(v, false)
		if err != nil {
			return q, &queryError{"from", "debe ser una fecha AAAA-MM-DD o RFC 3339"}
		}
		q.From = &t
	}
	if v := one("to"); v != "" {
		t, err := parseQueryTime(v, true)
		if err != nil {
			return q, &queryError{"to", "debe ser una fecha AAAA-MM-DD o RFC 3339"}
		}
		q.To = &t
	}
	if q.Limit, err = parseCount(one("limit")); err != nil {
		return q, &queryError{"limit", "debe ser un entero no negativo"}
	}
	if q.Offset, err = parseCount(one("offset")); err != nil {
		return q, &queryError{"offset", "debe ser un entero no negativo"}
	}
	return q, nil
}

// parseNotificationQuery convierte los parámetros de la URL en una consulta de notificaciones.
func parseNotificationQuery(values url.Values) (services.NotificationQuery, error) {
	var q services.NotificationQuery
	for name, vals := range values {
		if name != "kind" && name != "limit" && name != "offset" {
			return q, &queryError{name, "parámetro desconocido"}
		}
		if len(vals) > 1 {
			return q, &queryError{name, "no puede repetirse"}
		}
	}
	var err error
	q.Kind = strings.TrimSpace(values.Get("kind"))
	if q.Limit, err = parseCount(strings.TrimSpace(values.Get("limit"))); err != nil {
		return q, &queryError{"limit", "debe ser un entero no negativo"}
	}
	if q.Offset, err = parseCount(strings.TrimSpace(values.Get("offset"))); err != nil {
		return q, &queryError{"offset", "debe ser un entero no negativo"}
	}
	return q, nil
}

// auditAPI agrupa GET /api/v1/audit y GET /api/v1/notifications. Los permisos
// los decide el servicio: la auditoría es solo para administradores y cada
// usuario ve únicamente sus notificaciones.
type auditAPI struct {
	audit         AuditService
	notifications NotificationService
	log           *slog.Logger
}

func (a *auditAPI) listAudit(w http.ResponseWriter, r *http.Request) {
	q, err := parseAuditQuery(r.URL.Query())
	if err != nil {
		writeQueryError(w, a.log, err)
		return
	}
	user, _ := UserFromContext(r.Context())
	page, err := a.audit.List(r.Context(), user, q)
	if err != nil {
		writeQueryError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *auditAPI) listNotifications(w http.ResponseWriter, r *http.Request) {
	q, err := parseNotificationQuery(r.URL.Query())
	if err != nil {
		writeQueryError(w, a.log, err)
		return
	}
	user, _ := UserFromContext(r.Context())
	page, err := a.notifications.List(r.Context(), user, q)
	if err != nil {
		writeQueryError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}
