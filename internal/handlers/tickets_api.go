package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
)

// TicketService es lo que los handlers necesitan del servicio de tickets.
type TicketService interface {
	Create(ctx context.Context, actor *models.User, in services.CreateTicketInput) (*models.Ticket, error)
	Get(ctx context.Context, actor *models.User, id int64) (*models.Ticket, error)
	List(ctx context.Context, actor *models.User, q services.TicketQuery) (*models.Page[*models.Ticket], error)
	Stats(ctx context.Context, actor *models.User, q services.TicketQuery) (*models.TicketStats, error)
	Update(ctx context.Context, actor *models.User, id int64, in services.UpdateTicketInput) (*models.Ticket, error)
	ChangeStatus(ctx context.Context, actor *models.User, id int64, status models.TicketStatus) (*models.Ticket, error)
	Assign(ctx context.Context, actor *models.User, id, assigneeID int64) (*models.Ticket, error)
	Unassign(ctx context.Context, actor *models.User, id int64) (*models.Ticket, error)
	Delete(ctx context.Context, actor *models.User, id int64) error
	AssignableAgents(ctx context.Context, actor *models.User, orgID int64) ([]*models.User, error)
}

// ticketAPI agrupa los endpoints /api/v1/tickets. Todos requieren un token
// Bearer; los permisos los decide el servicio.
type ticketAPI struct {
	tickets TicketService
	log     *slog.Logger
}

type createTicketRequest struct {
	Title          string                `json:"title"`
	Description    string                `json:"description"`
	Priority       models.TicketPriority `json:"priority"`
	Category       string                `json:"category"`
	Tags           []string              `json:"tags"`
	OrganizationID *int64                `json:"organization_id"`
}

type updateTicketRequest struct {
	Title       *string                `json:"title"`
	Description *string                `json:"description"`
	Priority    *models.TicketPriority `json:"priority"`
	Category    *string                `json:"category"`
	Tags        *[]string              `json:"tags"`
}

type ticketStatusRequest struct {
	Status models.TicketStatus `json:"status"`
}

type assignTicketRequest struct {
	AssigneeID *int64 `json:"assignee_id"`
}

func (a *ticketAPI) actor(r *http.Request) *models.User {
	u, _ := UserFromContext(r.Context())
	return u
}

// writeQueryError responde 400 a los parámetros de búsqueda no válidos y
// delega cualquier otro error en la traducción habitual.
func (a *ticketAPI) writeQueryError(w http.ResponseWriter, err error) {
	var (
		qe *queryError
		ve *services.ValidationError
	)
	switch {
	case errors.As(err, &qe):
		writeError(w, http.StatusBadRequest, "invalid_query", "parámetro de búsqueda no válido", map[string]string{qe.Param: qe.Message})
	case errors.As(err, &ve):
		writeError(w, http.StatusBadRequest, "invalid_query", "parámetros de búsqueda no válidos", ve.Fields)
	default:
		writeServiceError(w, a.log, err)
	}
}

func (a *ticketAPI) create(w http.ResponseWriter, r *http.Request) {
	var req createTicketRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	t, err := a.tickets.Create(r.Context(), a.actor(r), services.CreateTicketInput{
		Title: req.Title, Description: req.Description, Priority: req.Priority,
		Category: req.Category, Tags: req.Tags, OrganizationID: req.OrganizationID,
	})
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (a *ticketAPI) list(w http.ResponseWriter, r *http.Request) {
	q, err := parseTicketQuery(r.URL.Query())
	if err != nil {
		a.writeQueryError(w, err)
		return
	}
	page, err := a.tickets.List(r.Context(), a.actor(r), q)
	if err != nil {
		a.writeQueryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *ticketAPI) stats(w http.ResponseWriter, r *http.Request) {
	q, err := parseTicketQuery(r.URL.Query())
	if err != nil {
		a.writeQueryError(w, err)
		return
	}
	stats, err := a.tickets.Stats(r.Context(), a.actor(r), q)
	if err != nil {
		a.writeQueryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (a *ticketAPI) get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	t, err := a.tickets.Get(r.Context(), a.actor(r), id)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (a *ticketAPI) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var req updateTicketRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	t, err := a.tickets.Update(r.Context(), a.actor(r), id, services.UpdateTicketInput{
		Title: req.Title, Description: req.Description, Priority: req.Priority,
		Category: req.Category, Tags: req.Tags,
	})
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (a *ticketAPI) changeStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var req ticketStatusRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	t, err := a.tickets.ChangeStatus(r.Context(), a.actor(r), id, req.Status)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (a *ticketAPI) assign(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var req assignTicketRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.AssigneeID == nil {
		writeError(w, http.StatusUnprocessableEntity, "validation_error", "hay campos no válidos",
			map[string]string{"assignee_id": "es obligatorio; para quitar al agente usa DELETE"})
		return
	}
	t, err := a.tickets.Assign(r.Context(), a.actor(r), id, *req.AssigneeID)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (a *ticketAPI) unassign(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	t, err := a.tickets.Unassign(r.Context(), a.actor(r), id)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (a *ticketAPI) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if err := a.tickets.Delete(r.Context(), a.actor(r), id); err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
