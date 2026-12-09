package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
	"ticketflow/internal/templates"
)

// webTickets agrupa las páginas del panel para gestionar tickets.
type webTickets struct {
	*webAuth
	tickets TicketService
	orgs    OrganizationService
}

var (
	ticketNotices = map[string]string{
		"created":    "Ticket creado.",
		"updated":    "Cambios guardados.",
		"status":     "Estado actualizado.",
		"assigned":   "Agente asignado.",
		"unassigned": "El ticket ya no tiene agente asignado.",
	}
	ticketErrors = map[string]string{
		"status":   "El estado seleccionado no es válido.",
		"assignee": "El agente seleccionado no es válido para este ticket.",
	}
	listNotices = map[string]string{"deleted": "Ticket eliminado."}

	sortLabels = map[string]string{
		"id": "Número", "title": "Título", "description": "Descripción", "priority": "Prioridad",
		"status": "Estado", "category": "Categoría", "organization_id": "Organización",
		"creator_id": "Creador", "assignee_id": "Agente", "created_at": "Fecha de creación",
		"updated_at": "Última actualización",
	}
	// sortableColumns son las columnas de la tabla cuya cabecera ordena el listado.
	sortableColumns = []string{"id", "title", "status", "priority", "category", "created_at", "updated_at"}
)

func isStaffRole(u *models.User) bool {
	return u.Role == models.RoleGlobalAdmin || u.Role == models.RoleOrgAdmin || u.Role == models.RoleAgent
}

func canDeleteTickets(u *models.User) bool {
	return u.Role == models.RoleGlobalAdmin || u.Role == models.RoleOrgAdmin
}

// statusChoices son los estados a los que el usuario puede cambiar un ticket.
func statusChoices(u *models.User) []models.TicketStatus {
	if isStaffRole(u) {
		return models.TicketStatuses
	}
	return []models.TicketStatus{models.StatusOpen, models.StatusClosed}
}

func splitTags(s string) []string {
	tags := []string{}
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			tags = append(tags, part)
		}
	}
	return tags
}

// urlWith construye una URL de listado a partir de los parámetros actuales,
// tras aplicarles mutate. La base es la ruta, por ejemplo "/app/tickets".
func urlWith(base string, values url.Values, mutate func(url.Values)) string {
	v := url.Values{}
	for k, vals := range values {
		v[k] = append([]string(nil), vals...)
	}
	mutate(v)
	if len(v) == 0 {
		return base
	}
	return base + "?" + v.Encode()
}

// ticketsURL es urlWith para el listado de tickets.
func ticketsURL(values url.Values, mutate func(url.Values)) string {
	return urlWith("/app/tickets", values, mutate)
}

// ---------- Lista ----------

// fillTicketFilters rellena los datos del formulario de búsqueda a partir de los
// parámetros de la URL: valores escritos, estados y prioridades marcados y opciones de orden.
func fillTicketFilters(p *templates.Page, values url.Values) {
	p.Statuses, p.Priorities = models.TicketStatuses, models.TicketPriorities
	p.SelectedStatus = map[models.TicketStatus]bool{}
	p.SelectedPriority = map[models.TicketPriority]bool{}
	for _, f := range models.TicketSortFields {
		p.SortOptions = append(p.SortOptions, templates.SortOption{Value: f, Label: sortLabels[f]})
	}
	p.Filters = map[string]string{
		"q": values.Get("q"), "category": values.Get("category"), "assignee_id": values.Get("assignee_id"),
		"tag": strings.Join(values["tag"], ", "), "created_from": values.Get("created_from"),
		"created_to": values.Get("created_to"), "sort": values.Get("sort"), "dir": values.Get("dir"),
	}
	if p.Filters["sort"] == "" {
		p.Filters["sort"] = "created_at"
		if p.Filters["dir"] == "" {
			p.Filters["dir"] = "desc"
		}
	} else if p.Filters["dir"] == "" {
		p.Filters["dir"] = "asc"
	}
	for _, v := range values["status"] {
		for _, part := range strings.Split(v, ",") {
			p.SelectedStatus[models.TicketStatus(strings.TrimSpace(part))] = true
		}
	}
	for _, v := range values["priority"] {
		for _, part := range strings.Split(v, ",") {
			p.SelectedPriority[models.TicketPriority(strings.TrimSpace(part))] = true
		}
	}
}

// loadAssignees carga los agentes para el filtro por agente. Solo el personal de
// una organización (no el administrador global, que ve varias) tiene ese filtro.
func (h *webTickets) loadAssignees(r *http.Request, user *models.User, p *templates.Page) error {
	if !isStaffRole(user) || user.IsGlobalAdmin() || user.OrganizationID == nil {
		return nil
	}
	agents, err := h.tickets.AssignableAgents(r.Context(), user, *user.OrganizationID)
	if err != nil {
		return err
	}
	p.Assignees = agents
	return nil
}

func (h *webTickets) list(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	values := r.URL.Query()
	// "notice" no es un criterio de búsqueda: lo añaden las redirecciones.
	notice := listNotices[values.Get("notice")]
	values.Del("notice")
	page := templates.Page{
		Title:            "Tickets",
		User:             user,
		Notice:           notice,
		ShowOrganization: user.IsGlobalAdmin(),
	}
	fillTicketFilters(&page, values)
	page.ExportURL = exportLink(values)
	if err := h.loadAssignees(r, user, &page); err != nil {
		h.fail(w, user, err)
		return
	}

	q, err := parseTicketQuery(values)
	var result *models.Page[*models.Ticket]
	var stats *models.TicketStats
	if err == nil {
		if result, err = h.tickets.List(r.Context(), user, q); err == nil {
			stats, err = h.tickets.Stats(r.Context(), user, q)
		}
	}
	if err != nil {
		var (
			qe *queryError
			ve *services.ValidationError
		)
		switch {
		case errors.As(err, &qe):
			page.Error = "Búsqueda no válida: " + qe.Error() + "."
		case errors.As(err, &ve):
			page.Error = "Búsqueda no válida: " + ve.Error() + "."
		default:
			h.fail(w, user, err)
			return
		}
		h.render(w, http.StatusBadRequest, "tickets", page)
		return
	}

	page.Tickets, page.Total, page.Offset = result.Items, result.Total, result.Offset
	for _, s := range models.TicketStatuses {
		status := s
		page.StatusCounts = append(page.StatusCounts, templates.StatusCount{
			Status: status, Count: stats.ByStatus[status],
			URL: ticketsURL(values, func(v url.Values) { v.Del("offset"); v.Del("status"); v.Set("status", string(status)) }),
		})
	}
	if result.Offset > 0 {
		prev := max(result.Offset-result.Limit, 0)
		page.PrevURL = ticketsURL(values, func(v url.Values) { v.Set("offset", fmt.Sprint(prev)) })
	}
	if result.Offset+result.Limit < result.Total {
		next := result.Offset + result.Limit
		page.NextURL = ticketsURL(values, func(v url.Values) { v.Set("offset", fmt.Sprint(next)) })
	}

	curSort, curDir := page.Filters["sort"], page.Filters["dir"]
	page.SortLinks = map[string]string{}
	for _, col := range sortableColumns {
		col := col
		dir := "asc"
		if col == curSort && curDir == "asc" {
			dir = "desc"
		}
		page.SortLinks[col] = ticketsURL(values, func(v url.Values) { v.Del("offset"); v.Set("sort", col); v.Set("dir", dir) })
	}
	h.render(w, http.StatusOK, "tickets", page)
}

// ---------- Crear ----------

// renderForm muestra el formulario de creación con los datos auxiliares que necesita.
func (h *webTickets) renderForm(w http.ResponseWriter, r *http.Request, user *models.User, status int, p templates.Page) {
	p.User = user
	p.Priorities = models.TicketPriorities
	if user.IsGlobalAdmin() {
		list, err := h.orgs.List(r.Context(), user, 200, 0)
		if err != nil {
			h.fail(w, user, err)
			return
		}
		p.Organizations = list.Items
	}
	h.render(w, status, "ticket_form", p)
}

func (h *webTickets) newPage(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	h.renderForm(w, r, user, http.StatusOK, templates.Page{
		Title: "Nuevo ticket",
		Form:  map[string]string{"priority": string(models.PriorityMedium)},
	})
}

func (h *webTickets) create(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if !parseForm(w, r) {
		return
	}
	form := map[string]string{
		"title": r.PostFormValue("title"), "description": r.PostFormValue("description"),
		"priority": r.PostFormValue("priority"), "category": r.PostFormValue("category"),
		"tags": r.PostFormValue("tags"), "organization_id": r.PostFormValue("organization_id"),
	}
	page := templates.Page{Title: "Nuevo ticket", Form: form}

	in := services.CreateTicketInput{
		Title: form["title"], Description: form["description"],
		Priority: models.TicketPriority(form["priority"]), Category: form["category"], Tags: splitTags(form["tags"]),
	}
	if form["organization_id"] != "" {
		id, err := parseID(form["organization_id"])
		if err != nil {
			page.FieldErrors = map[string]string{"organization_id": "selecciona una organización"}
			h.renderForm(w, r, user, http.StatusUnprocessableEntity, page)
			return
		}
		in.OrganizationID = id
	}

	t, err := h.tickets.Create(r.Context(), user, in)
	var ve *services.ValidationError
	switch {
	case errors.As(err, &ve):
		page.FieldErrors = ve.Fields
		h.renderForm(w, r, user, http.StatusUnprocessableEntity, page)
	case errors.Is(err, services.ErrOrganizationRequired):
		page.Error = "Tu cuenta no pertenece a ninguna organización, por lo que no puedes crear tickets."
		h.renderForm(w, r, user, http.StatusForbidden, page)
	case errors.Is(err, services.ErrOrganizationInactive):
		page.Error = "La organización está desactivada y no admite tickets nuevos."
		h.renderForm(w, r, user, http.StatusConflict, page)
	case err != nil:
		h.fail(w, user, err)
	default:
		http.Redirect(w, r, fmt.Sprintf("/app/tickets/%d?notice=created", t.ID), http.StatusSeeOther)
	}
}

// ---------- Ver y editar ----------

// renderEdit carga el ticket y muestra su página de edición. Si form es nil,
// el formulario se rellena con los valores del ticket.
func (h *webTickets) renderEdit(w http.ResponseWriter, r *http.Request, user *models.User, id int64, status int, form, fieldErrors map[string]string, notice, errMsg string) {
	t, err := h.tickets.Get(r.Context(), user, id)
	if err != nil {
		h.fail(w, user, err)
		return
	}
	if form == nil {
		form = map[string]string{
			"title": t.Title, "description": t.Description, "priority": string(t.Priority),
			"category": t.Category, "tags": strings.Join(t.Tags, ", "),
		}
	}
	p := templates.Page{
		Title:         fmt.Sprintf("Ticket #%d", t.ID),
		User:          user,
		Ticket:        t,
		Form:          form,
		FieldErrors:   fieldErrors,
		Notice:        notice,
		Error:         errMsg,
		Priorities:    models.TicketPriorities,
		StatusChoices: statusChoices(user),
		CanAssign:     isStaffRole(user),
		CanDelete:     canDeleteTickets(user),
	}
	if t.AssigneeID != nil {
		p.CurrentAssignee = *t.AssigneeID
	}
	if p.CanAssign {
		agents, err := h.tickets.AssignableAgents(r.Context(), user, t.OrganizationID)
		if err != nil {
			h.fail(w, user, err)
			return
		}
		p.Assignees = agents
	}
	h.render(w, status, "ticket_form", p)
}

func (h *webTickets) editPage(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.webID(w, r, user, "id")
	if !ok {
		return
	}
	q := r.URL.Query()
	h.renderEdit(w, r, user, id, http.StatusOK, nil, nil, ticketNotices[q.Get("notice")], ticketErrors[q.Get("error")])
}

func (h *webTickets) update(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.webID(w, r, user, "id")
	if !ok {
		return
	}
	if !parseForm(w, r) {
		return
	}
	form := map[string]string{
		"title": r.PostFormValue("title"), "description": r.PostFormValue("description"),
		"priority": r.PostFormValue("priority"), "category": r.PostFormValue("category"),
		"tags": r.PostFormValue("tags"),
	}
	title, description, category := form["title"], form["description"], form["category"]
	priority, tags := models.TicketPriority(form["priority"]), splitTags(form["tags"])
	in := services.UpdateTicketInput{Title: &title, Description: &description, Priority: &priority, Tags: &tags}
	if strings.TrimSpace(category) != "" {
		in.Category = &category
	}

	_, err := h.tickets.Update(r.Context(), user, id, in)
	var ve *services.ValidationError
	switch {
	case errors.As(err, &ve):
		h.renderEdit(w, r, user, id, http.StatusUnprocessableEntity, form, ve.Fields, "", "")
	case err != nil:
		h.fail(w, user, err)
	default:
		http.Redirect(w, r, fmt.Sprintf("/app/tickets/%d?notice=updated", id), http.StatusSeeOther)
	}
}

// ---------- Estado, asignación y eliminación ----------

func (h *webTickets) changeStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.webID(w, r, user, "id")
	if !ok {
		return
	}
	if !parseForm(w, r) {
		return
	}
	_, err := h.tickets.ChangeStatus(r.Context(), user, id, models.TicketStatus(r.PostFormValue("status")))
	var ve *services.ValidationError
	switch {
	case errors.As(err, &ve):
		http.Redirect(w, r, fmt.Sprintf("/app/tickets/%d?error=status", id), http.StatusSeeOther)
	case err != nil:
		h.fail(w, user, err)
	default:
		http.Redirect(w, r, fmt.Sprintf("/app/tickets/%d?notice=status", id), http.StatusSeeOther)
	}
}

func (h *webTickets) assign(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.webID(w, r, user, "id")
	if !ok {
		return
	}
	if !parseForm(w, r) {
		return
	}
	back := fmt.Sprintf("/app/tickets/%d", id)

	value := strings.TrimSpace(r.PostFormValue("assignee_id"))
	if value == "" {
		if _, err := h.tickets.Unassign(r.Context(), user, id); err != nil {
			h.fail(w, user, err)
			return
		}
		http.Redirect(w, r, back+"?notice=unassigned", http.StatusSeeOther)
		return
	}
	assignee, err := parseID(value)
	if err != nil {
		http.Redirect(w, r, back+"?error=assignee", http.StatusSeeOther)
		return
	}
	_, err = h.tickets.Assign(r.Context(), user, id, *assignee)
	var ve *services.ValidationError
	switch {
	case errors.As(err, &ve):
		http.Redirect(w, r, back+"?error=assignee", http.StatusSeeOther)
	case err != nil:
		h.fail(w, user, err)
	default:
		http.Redirect(w, r, back+"?notice=assigned", http.StatusSeeOther)
	}
}

func (h *webTickets) delete(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.webID(w, r, user, "id")
	if !ok {
		return
	}
	if err := h.tickets.Delete(r.Context(), user, id); err != nil {
		h.fail(w, user, err)
		return
	}
	http.Redirect(w, r, "/app/tickets?notice=deleted", http.StatusSeeOther)
}
