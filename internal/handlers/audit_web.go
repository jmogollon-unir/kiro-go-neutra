package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
	"ticketflow/internal/templates"
)

// webAudit es la página de auditoría del panel, solo para administradores.
type webAudit struct {
	*webAuth
	audit AuditService
}

// auditOptions son las opciones del filtro por acción: todas, cada categoría y cada acción.
func auditOptions() []templates.Option {
	opts := []templates.Option{}
	for _, c := range models.AuditCategories {
		opts = append(opts, templates.Option{Value: c.Code + ".*", Label: "Todas las de " + c.Label})
	}
	for _, a := range models.AuditActions {
		opts = append(opts, templates.Option{Value: a.Code, Label: a.Label})
	}
	return opts
}

func (h *webAudit) page(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	values := r.URL.Query()
	p := templates.Page{
		Title:            "Auditoría",
		User:             user,
		ShowOrganization: user.IsGlobalAdmin(),
		AuditOptions:     auditOptions(),
		Filters: map[string]string{
			"action": values.Get("action"), "user_id": values.Get("user_id"), "entity_type": values.Get("entity_type"),
			"entity_id": values.Get("entity_id"), "from": values.Get("from"), "to": values.Get("to"), "dir": values.Get("dir"),
		},
	}
	if p.Filters["dir"] == "" {
		p.Filters["dir"] = "desc"
	}
	p.EntityTypes = models.EntityTypes

	q, err := parseAuditQuery(values)
	var result *models.Page[*models.AuditEvent]
	if err == nil {
		result, err = h.audit.List(r.Context(), user, q)
	}
	if err != nil {
		var (
			qe *queryError
			ve *services.ValidationError
		)
		switch {
		case errors.As(err, &qe):
			p.Error = "Búsqueda no válida: " + qe.Error() + "."
		case errors.As(err, &ve):
			p.Error = "Búsqueda no válida: " + ve.Error() + "."
		default:
			h.fail(w, user, err) // un usuario que no es administrador recibe aquí la página de acceso denegado
			return
		}
		h.render(w, http.StatusBadRequest, "audit", p)
		return
	}

	p.AuditEvents, p.Total, p.Offset = result.Items, result.Total, result.Offset
	if result.Offset > 0 {
		prev := max(result.Offset-result.Limit, 0)
		p.PrevURL = urlWith("/app/audit", values, func(v url.Values) { v.Set("offset", fmt.Sprint(prev)) })
	}
	if result.Offset+result.Limit < result.Total {
		next := result.Offset + result.Limit
		p.NextURL = urlWith("/app/audit", values, func(v url.Values) { v.Set("offset", fmt.Sprint(next)) })
	}
	h.render(w, http.StatusOK, "audit", p)
}
