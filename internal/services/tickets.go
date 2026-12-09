package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ticketflow/internal/models"
	"ticketflow/internal/repositories"
)

const (
	maxTitleLen       = 200
	maxDescriptionLen = 5000
	maxCategoryLen    = 50
	maxTagLen         = 30
	maxTags           = 10
	maxSearchLen      = 200
	maxSearchTerms    = 10
	maxSearchTermLen  = 100

	// DefaultCategory es la categoría de un ticket cuando no se indica ninguna.
	DefaultCategory = "general"
)

// TicketStore es el acceso a tickets que necesita TicketService.
type TicketStore interface {
	Create(ctx context.Context, t *models.Ticket) error
	FindByID(ctx context.Context, id int64) (*models.Ticket, error)
	List(ctx context.Context, f models.TicketFilter) ([]*models.Ticket, int, error)
	CountByStatus(ctx context.Context, f models.TicketFilter) (map[models.TicketStatus]int, error)
	CountByAssigneeAndStatus(ctx context.Context, f models.TicketFilter) ([]models.AssigneeStatusCount, error)
	Update(ctx context.Context, id int64, p models.TicketPatch, now time.Time) error
	SetStatus(ctx context.Context, id int64, status models.TicketStatus, now time.Time) error
	SetAssignee(ctx context.Context, id int64, assignee *int64, now time.Time) error
	Delete(ctx context.Context, id int64) error
}

// TicketUserStore es el acceso a usuarios que necesita TicketService.
type TicketUserStore interface {
	FindByID(ctx context.Context, id int64) (*models.User, error)
	FindByEmail(ctx context.Context, email string) (*models.User, error)
	ListAssignable(ctx context.Context, orgID int64) ([]*models.User, error)
}

// TicketService gestiona los tickets y decide qué puede hacer cada rol:
//
//   - Administrador global: todo, en cualquier organización.
//   - Administrador de organización: todo en su organización, incluido eliminar.
//   - Agente: ver, crear, editar, cambiar estado y asignar los tickets de su
//     organización. No puede eliminarlos.
//   - Cliente: ver solo los tickets que creó; crearlos, editarlos y pasarlos a
//     "abierto" o "cerrado". No puede asignarlos ni eliminarlos.
type TicketService struct {
	tickets  TicketStore
	users    TicketUserStore
	orgs     OrganizationStore
	now      func() time.Time
	audit    Auditor
	notifier TicketNotifier
}

// nopNotifier no avisa a nadie. Es el notificador por defecto de TicketService.
type nopNotifier struct{}

func (nopNotifier) TicketAssigned(context.Context, *models.User, *models.Ticket) {}
func (nopNotifier) TicketStatusChanged(context.Context, *models.User, *models.Ticket, models.TicketStatus) {
}

// WithAudit hace que el servicio registre en la auditoría la creación y los
// cambios de los tickets. Devuelve el propio servicio.
func (s *TicketService) WithAudit(a Auditor) *TicketService {
	s.audit = a
	return s
}

// WithNotifier hace que el servicio avise por correo de las asignaciones y de
// los cambios de estado. Devuelve el propio servicio.
func (s *TicketService) WithNotifier(n TicketNotifier) *TicketService {
	s.notifier = n
	return s
}

// NewTicketService crea el servicio. Si now es nil usa time.Now.
func NewTicketService(tickets TicketStore, users TicketUserStore, orgs OrganizationStore, now func() time.Time) *TicketService {
	if now == nil {
		now = time.Now
	}
	return &TicketService{tickets: tickets, users: users, orgs: orgs, now: now, audit: nopAuditor{}, notifier: nopNotifier{}}
}

// ---------- Permisos ----------

func isStaff(actor *models.User) bool {
	return actor != nil && (actor.Role == models.RoleGlobalAdmin || actor.Role == models.RoleOrgAdmin || actor.Role == models.RoleAgent)
}

func canView(actor *models.User, t *models.Ticket) bool {
	if actor == nil {
		return false
	}
	switch actor.Role {
	case models.RoleGlobalAdmin:
		return true
	case models.RoleOrgAdmin, models.RoleAgent:
		return actor.BelongsTo(t.OrganizationID)
	case models.RoleCustomer:
		return actor.BelongsTo(t.OrganizationID) && t.CreatorID == actor.ID
	}
	return false
}

// visible carga el ticket y comprueba que el actor puede verlo. Un ticket que
// existe pero queda fuera del ámbito del actor se trata como inexistente.
func (s *TicketService) visible(ctx context.Context, actor *models.User, id int64) (*models.Ticket, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	t, err := s.tickets.FindByID(ctx, id)
	if errors.Is(err, repositories.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !canView(actor, t) {
		return nil, ErrNotFound
	}
	return t, nil
}

// ---------- Validación ----------

func validTitle(s string) (string, bool) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if n == 0 || n > maxTitleLen {
		return s, false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return s, false
		}
	}
	return s, true
}

func validDescription(s string) (string, bool) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if n == 0 || n > maxDescriptionLen {
		return s, false
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return s, false
		}
	}
	return s, true
}

func validCategory(s string) (string, bool) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if n == 0 || n > maxCategoryLen {
		return s, false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return s, false
		}
	}
	return s, true
}

// normalizeTag pasa la etiqueta a minúsculas y comprueba que solo contenga
// letras, números, guion, guion bajo o punto.
func normalizeTag(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	n := utf8.RuneCountInString(s)
	if n == 0 || n > maxTagLen {
		return s, false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '.' {
			return s, false
		}
	}
	return s, true
}

const (
	msgTitleInvalid       = "el título es obligatorio y admite hasta 200 caracteres sin saltos de línea"
	msgDescriptionInvalid = "la descripción es obligatoria y admite hasta 5000 caracteres"
	msgCategoryInvalid    = "la categoría admite de 1 a 50 caracteres sin saltos de línea"
	msgTagsInvalid        = "hasta 10 etiquetas de 1 a 30 caracteres: letras, números, guion, guion bajo y punto"
	msgPriorityInvalid    = "la prioridad debe ser low, medium, high o urgent"
	msgStatusInvalid      = "el estado debe ser open, in_progress, on_hold, resolved o closed"
	msgAssigneeInvalid    = "el agente debe ser un agente o administrador activo de la organización del ticket"
)

// normalizeTags valida y deduplica las etiquetas conservando el orden.
func normalizeTags(in []string) ([]string, bool) {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		tag, ok := normalizeTag(raw)
		if !ok {
			return nil, false
		}
		if !seen[tag] {
			seen[tag] = true
			out = append(out, tag)
		}
	}
	return out, len(out) <= maxTags
}

// ---------- Crear ----------

// CreateTicketInput son los datos para crear un ticket.
type CreateTicketInput struct {
	Title       string
	Description string
	// Priority vacía equivale a "medium".
	Priority models.TicketPriority
	// Category vacía equivale a "general".
	Category string
	Tags     []string
	// OrganizationID solo es obligatorio para el administrador global. Los
	// demás usuarios crean siempre en su organización.
	OrganizationID *int64
}

// Create crea un ticket abierto y sin asignar cuyo creador es el actor.
func (s *TicketService) Create(ctx context.Context, actor *models.User, in CreateTicketInput) (*models.Ticket, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	orgID, err := s.creationOrganization(actor, in.OrganizationID)
	if err != nil {
		return nil, err
	}
	org, err := s.orgs.FindByID(ctx, orgID)
	if errors.Is(err, repositories.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	t, err := s.buildTicket(in.Title, in.Description, in.Priority, in.Category, in.Tags)
	if err != nil {
		return nil, err
	}
	if !org.Active {
		return nil, ErrOrganizationInactive
	}
	now := s.now().UTC()
	t.OrganizationID, t.CreatorID, t.Status = orgID, actor.ID, models.StatusOpen
	t.CreatedAt, t.UpdatedAt = now, now
	if err := s.tickets.Create(ctx, t); err != nil {
		return nil, err
	}
	created, err := s.tickets.FindByID(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{
		Actor: actor, OrganizationID: idPtr(created.OrganizationID), Action: models.ActionTicketCreate,
		EntityType: models.EntityTicket, EntityID: idPtr(created.ID),
		Details: map[string]any{
			"title": clip(created.Title, 200), "priority": string(created.Priority),
			"category": created.Category, "tags": created.Tags,
		},
	})
	return created, nil
}

// creationOrganization decide en qué organización se crea el ticket.
func (s *TicketService) creationOrganization(actor *models.User, requested *int64) (int64, error) {
	if actor.IsGlobalAdmin() {
		if requested == nil {
			return 0, &ValidationError{Fields: map[string]string{"organization_id": "el administrador global debe indicar la organización"}}
		}
		return *requested, nil
	}
	if actor.OrganizationID == nil {
		return 0, ErrOrganizationRequired
	}
	if requested != nil && *requested != *actor.OrganizationID {
		return 0, ErrNotFound
	}
	return *actor.OrganizationID, nil
}

// buildTicket valida los campos de un ticket nuevo.
func (s *TicketService) buildTicket(title, description string, priority models.TicketPriority, category string, tags []string) (*models.Ticket, error) {
	v := validation{}
	t := &models.Ticket{Tags: []string{}}
	var ok bool
	if t.Title, ok = validTitle(title); !ok {
		v.add("title", msgTitleInvalid)
	}
	if t.Description, ok = validDescription(description); !ok {
		v.add("description", msgDescriptionInvalid)
	}
	t.Priority = priority
	if t.Priority == "" {
		t.Priority = models.PriorityMedium
	}
	if !t.Priority.Valid() {
		v.add("priority", msgPriorityInvalid)
	}
	t.Category = DefaultCategory
	if strings.TrimSpace(category) != "" {
		if t.Category, ok = validCategory(category); !ok {
			v.add("category", msgCategoryInvalid)
		}
	}
	if tags != nil {
		if t.Tags, ok = normalizeTags(tags); !ok {
			v.add("tags", msgTagsInvalid)
		}
	}
	if err := v.err(); err != nil {
		return nil, err
	}
	return t, nil
}

// ---------- Consultar ----------

// Get devuelve un ticket visible para el actor.
func (s *TicketService) Get(ctx context.Context, actor *models.User, id int64) (*models.Ticket, error) {
	return s.visible(ctx, actor, id)
}

// TicketQuery son los criterios del listado y del recuento por estado.
type TicketQuery struct {
	// OrganizationID acota a una organización. Los usuarios de una
	// organización solo pueden indicar la suya.
	OrganizationID *int64
	// Q es texto libre: cada palabra debe aparecer en el título o la descripción.
	Q          string
	Statuses   []models.TicketStatus
	Priorities []models.TicketPriority
	Category   string
	// Tags son etiquetas que el ticket debe tener todas.
	Tags       []string
	AssigneeID *int64
	Unassigned bool
	// Rangos de fechas inclusivos.
	CreatedFrom, CreatedTo *time.Time
	UpdatedFrom, UpdatedTo *time.Time
	// Sort es uno de models.TicketSortFields (por defecto created_at) y Dir
	// es "asc" o "desc". Si no se indica Dir, el orden es descendente cuando
	// tampoco se indica Sort y ascendente cuando sí.
	Sort   string
	Dir    string
	Limit  int
	Offset int
}

// scope devuelve el filtro base que limita los resultados a lo que el actor puede ver.
func scope(actor *models.User, requestedOrg *int64) (models.TicketFilter, error) {
	var f models.TicketFilter
	if actor == nil {
		return f, ErrForbidden
	}
	switch actor.Role {
	case models.RoleGlobalAdmin:
		f.OrganizationID = requestedOrg
		return f, nil
	case models.RoleOrgAdmin, models.RoleAgent, models.RoleCustomer:
		if requestedOrg != nil && !actor.BelongsTo(*requestedOrg) {
			return f, ErrNotFound
		}
		f.OrganizationID = actor.OrganizationID
		if actor.Role == models.RoleCustomer {
			id := actor.ID
			f.CreatorID = &id
		}
		if f.OrganizationID == nil && actor.Role != models.RoleCustomer {
			return f, ErrForbidden
		}
		return f, nil
	}
	return f, ErrForbidden
}

// filter valida la consulta y la combina con el ámbito del actor.
func (s *TicketService) filter(actor *models.User, q TicketQuery) (models.TicketFilter, error) {
	f, err := scope(actor, q.OrganizationID)
	if err != nil {
		return f, err
	}
	v := validation{}

	for _, st := range q.Statuses {
		if !st.Valid() {
			v.add("status", msgStatusInvalid)
		}
	}
	for _, p := range q.Priorities {
		if !p.Valid() {
			v.add("priority", msgPriorityInvalid)
		}
	}
	f.Statuses, f.Priorities = q.Statuses, q.Priorities

	if strings.TrimSpace(q.Category) != "" {
		cat, ok := validCategory(q.Category)
		if !ok {
			v.add("category", msgCategoryInvalid)
		}
		f.Category = cat
	}
	if len(q.Tags) > 0 {
		tags, ok := normalizeTags(q.Tags)
		if !ok {
			v.add("tag", msgTagsInvalid)
		}
		f.Tags = tags
	}

	f.AssigneeID, f.Unassigned = q.AssigneeID, q.Unassigned
	if q.Unassigned && q.AssigneeID != nil {
		v.add("assignee_id", "no se puede combinar un agente con «sin asignar»")
	}

	if utf8.RuneCountInString(q.Q) > maxSearchLen {
		v.add("q", "la búsqueda admite hasta 200 caracteres")
	}
	f.Terms = strings.Fields(strings.ToLower(q.Q))
	if len(f.Terms) > maxSearchTerms {
		v.add("q", "la búsqueda admite hasta 10 palabras")
	}
	for _, term := range f.Terms {
		if utf8.RuneCountInString(term) > maxSearchTermLen {
			v.add("q", "cada palabra de la búsqueda admite hasta 100 caracteres")
		}
	}

	f.CreatedFrom, f.CreatedTo = q.CreatedFrom, q.CreatedTo
	f.UpdatedFrom, f.UpdatedTo = q.UpdatedFrom, q.UpdatedTo
	if q.CreatedFrom != nil && q.CreatedTo != nil && q.CreatedFrom.After(*q.CreatedTo) {
		v.add("created_from", "no puede ser posterior a created_to")
	}
	if q.UpdatedFrom != nil && q.UpdatedTo != nil && q.UpdatedFrom.After(*q.UpdatedTo) {
		v.add("updated_from", "no puede ser posterior a updated_to")
	}

	f.Sort = q.Sort
	dir := strings.ToLower(q.Dir)
	if f.Sort == "" {
		f.Sort = "created_at"
		if dir == "" {
			dir = "desc"
		}
	} else if !validSort(f.Sort) {
		v.add("sort", "campo de ordenación no válido; usa uno de: "+strings.Join(models.TicketSortFields, ", "))
	}
	switch dir {
	case "", "asc":
		f.Desc = false
	case "desc":
		f.Desc = true
	default:
		v.add("dir", "el orden debe ser asc o desc")
	}

	if err := v.err(); err != nil {
		return f, err
	}
	f.Limit, f.Offset = normalizePage(q.Limit, q.Offset)
	return f, nil
}

func validSort(field string) bool {
	for _, f := range models.TicketSortFields {
		if f == field {
			return true
		}
	}
	return false
}

// List devuelve una página de los tickets visibles para el actor que cumplen la consulta.
func (s *TicketService) List(ctx context.Context, actor *models.User, q TicketQuery) (*models.Page[*models.Ticket], error) {
	f, err := s.filter(actor, q)
	if err != nil {
		return nil, err
	}
	items, total, err := s.tickets.List(ctx, f)
	if err != nil {
		return nil, err
	}
	return &models.Page[*models.Ticket]{Items: items, Total: total, Limit: f.Limit, Offset: f.Offset}, nil
}

// Stats cuenta por estado los tickets visibles para el actor. Aplica los mismos
// criterios que List salvo el estado, el orden y la paginación.
func (s *TicketService) Stats(ctx context.Context, actor *models.User, q TicketQuery) (*models.TicketStats, error) {
	q.Statuses, q.Sort, q.Dir = nil, "", ""
	f, err := s.filter(actor, q)
	if err != nil {
		return nil, err
	}
	counts, err := s.tickets.CountByStatus(ctx, f)
	if err != nil {
		return nil, err
	}
	stats := &models.TicketStats{ByStatus: counts}
	for _, n := range counts {
		stats.Total += n
	}
	return stats, nil
}

// ---------- Modificar ----------

// UpdateTicketInput son los cambios parciales de un ticket. Los campos nil no se modifican.
type UpdateTicketInput struct {
	Title       *string
	Description *string
	Priority    *models.TicketPriority
	Category    *string
	Tags        *[]string
}

// Update modifica título, descripción, prioridad, categoría o etiquetas. Pueden
// hacerlo el personal de la organización y el cliente que creó el ticket.
func (s *TicketService) Update(ctx context.Context, actor *models.User, id int64, in UpdateTicketInput) (*models.Ticket, error) {
	before, err := s.visible(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	v := validation{}
	var (
		patch models.TicketPatch
		ok    bool
	)
	if in.Title == nil && in.Description == nil && in.Priority == nil && in.Category == nil && in.Tags == nil {
		v.add("body", "indica al menos un campo que modificar")
	}
	if in.Title != nil {
		var title string
		if title, ok = validTitle(*in.Title); !ok {
			v.add("title", msgTitleInvalid)
		}
		patch.Title = &title
	}
	if in.Description != nil {
		var desc string
		if desc, ok = validDescription(*in.Description); !ok {
			v.add("description", msgDescriptionInvalid)
		}
		patch.Description = &desc
	}
	if in.Priority != nil {
		if !in.Priority.Valid() {
			v.add("priority", msgPriorityInvalid)
		}
		patch.Priority = in.Priority
	}
	if in.Category != nil {
		var cat string
		if cat, ok = validCategory(*in.Category); !ok {
			v.add("category", msgCategoryInvalid)
		}
		patch.Category = &cat
	}
	if in.Tags != nil {
		tags, ok := normalizeTags(*in.Tags)
		if !ok {
			v.add("tags", msgTagsInvalid)
		}
		patch.Tags = &tags
	}
	if err := v.err(); err != nil {
		return nil, err
	}

	if err := s.tickets.Update(ctx, id, patch, s.now().UTC()); err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	after, err := s.tickets.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if changes := ticketChanges(before, after); len(changes) > 0 {
		s.audit.Record(ctx, AuditEntry{
			Actor: actor, OrganizationID: idPtr(after.OrganizationID), Action: models.ActionTicketUpdate,
			EntityType: models.EntityTicket, EntityID: idPtr(id), Details: map[string]any{"changes": changes},
		})
	}
	return after, nil
}

// ticketChanges describe qué campos cambiaron entre dos versiones de un ticket,
// con el valor anterior y el nuevo. Los textos largos se acortan, y de la
// descripción solo se indica que cambió.
func ticketChanges(before, after *models.Ticket) map[string]any {
	changes := map[string]any{}
	change := func(from, to any) map[string]any { return map[string]any{"from": from, "to": to} }
	if before.Title != after.Title {
		changes["title"] = change(clip(before.Title, 200), clip(after.Title, 200))
	}
	if before.Description != after.Description {
		changes["description"] = map[string]any{"changed": true}
	}
	if before.Priority != after.Priority {
		changes["priority"] = change(string(before.Priority), string(after.Priority))
	}
	if before.Category != after.Category {
		changes["category"] = change(before.Category, after.Category)
	}
	if !slices.Equal(before.Tags, after.Tags) {
		changes["tags"] = change(before.Tags, after.Tags)
	}
	return changes
}

// ChangeStatus cambia el estado. El personal puede pasar a cualquier estado.
// El cliente solo puede abrir o cerrar sus propios tickets.
func (s *TicketService) ChangeStatus(ctx context.Context, actor *models.User, id int64, status models.TicketStatus) (*models.Ticket, error) {
	t, err := s.visible(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if !status.Valid() {
		return nil, &ValidationError{Fields: map[string]string{"status": msgStatusInvalid}}
	}
	if !isStaff(actor) && status != models.StatusOpen && status != models.StatusClosed {
		return nil, ErrForbidden
	}
	if t.Status == status {
		return t, nil
	}
	if err := s.tickets.SetStatus(ctx, id, status, s.now().UTC()); err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	updated, err := s.tickets.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{
		Actor: actor, OrganizationID: idPtr(updated.OrganizationID), Action: models.ActionTicketStatus,
		EntityType: models.EntityTicket, EntityID: idPtr(id),
		Details: map[string]any{"from": string(t.Status), "to": string(status)},
	})
	s.notifier.TicketStatusChanged(ctx, actor, updated, t.Status)
	return updated, nil
}

// Assign asigna el ticket a un agente de su organización. Solo el personal.
func (s *TicketService) Assign(ctx context.Context, actor *models.User, id, assigneeID int64) (*models.Ticket, error) {
	t, err := s.visible(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if !isStaff(actor) {
		return nil, ErrForbidden
	}
	assignee, err := s.users.FindByID(ctx, assigneeID)
	switch {
	case errors.Is(err, repositories.ErrNotFound):
		return nil, &ValidationError{Fields: map[string]string{"assignee_id": msgAssigneeInvalid}}
	case err != nil:
		return nil, err
	}
	assignable := assignee.CanSignIn() && assignee.BelongsTo(t.OrganizationID) &&
		(assignee.Role == models.RoleAgent || assignee.Role == models.RoleOrgAdmin)
	if !assignable {
		return nil, &ValidationError{Fields: map[string]string{"assignee_id": msgAssigneeInvalid}}
	}
	if t.AssigneeID != nil && *t.AssigneeID == assignee.ID {
		return t, nil // ya estaba asignado a ese agente: no hay cambio que registrar ni avisar
	}
	updated, err := s.setAssignee(ctx, id, &assignee.ID)
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{
		Actor: actor, OrganizationID: idPtr(updated.OrganizationID), Action: models.ActionTicketAssign,
		EntityType: models.EntityTicket, EntityID: idPtr(id),
		Details: map[string]any{"from": t.AssigneeID, "to": assignee.ID, "to_name": assignee.Name},
	})
	s.notifier.TicketAssigned(ctx, actor, updated)
	return updated, nil
}

// Unassign deja el ticket sin agente. Solo el personal.
func (s *TicketService) Unassign(ctx context.Context, actor *models.User, id int64) (*models.Ticket, error) {
	t, err := s.visible(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if !isStaff(actor) {
		return nil, ErrForbidden
	}
	if t.AssigneeID == nil {
		return t, nil // ya estaba sin agente
	}
	updated, err := s.setAssignee(ctx, id, nil)
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{
		Actor: actor, OrganizationID: idPtr(updated.OrganizationID), Action: models.ActionTicketUnassign,
		EntityType: models.EntityTicket, EntityID: idPtr(id),
		Details: map[string]any{"from": t.AssigneeID, "from_name": t.AssigneeName},
	})
	return updated, nil
}

func (s *TicketService) setAssignee(ctx context.Context, id int64, assignee *int64) (*models.Ticket, error) {
	if err := s.tickets.SetAssignee(ctx, id, assignee, s.now().UTC()); err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return s.tickets.FindByID(ctx, id)
}

// Delete elimina el ticket. Solo el administrador de la organización y el global.
func (s *TicketService) Delete(ctx context.Context, actor *models.User, id int64) error {
	t, err := s.visible(ctx, actor, id)
	if err != nil {
		return err
	}
	if actor.Role != models.RoleGlobalAdmin && actor.Role != models.RoleOrgAdmin {
		return ErrForbidden
	}
	if err := s.tickets.Delete(ctx, id); err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	// El ticket ya no existe: la entrada guarda lo necesario para saber qué se borró.
	s.audit.Record(ctx, AuditEntry{
		Actor: actor, OrganizationID: idPtr(t.OrganizationID), Action: models.ActionTicketDelete,
		EntityType: models.EntityTicket, EntityID: idPtr(id),
		Details: map[string]any{
			"title": clip(t.Title, 200), "status": string(t.Status), "priority": string(t.Priority),
			"creator_id": t.CreatorID, "assignee_id": t.AssigneeID,
		},
	})
	return nil
}

// ---------- Apoyo para el panel ----------

// AssignableAgents devuelve los usuarios de la organización a los que se puede
// asignar un ticket. Solo el personal de esa organización (o el administrador global).
func (s *TicketService) AssignableAgents(ctx context.Context, actor *models.User, orgID int64) ([]*models.User, error) {
	if !isStaff(actor) {
		return nil, ErrForbidden
	}
	if !actor.IsGlobalAdmin() && !actor.BelongsTo(orgID) {
		return nil, ErrNotFound
	}
	return s.users.ListAssignable(ctx, orgID)
}

// ---------- Fixtures ----------

// ImportTicketInput describe un ticket de los datos de prueba.
type ImportTicketInput struct {
	OrganizationID int64
	Title          string
	Description    string
	Priority       models.TicketPriority
	Status         models.TicketStatus
	Category       string
	Tags           []string
	// CreatorEmail es obligatorio y debe ser de un usuario de la organización.
	CreatorEmail string
	// AssigneeEmail es opcional y debe ser de un agente de la organización.
	AssigneeEmail string
	// CreatedAt vacío equivale a ahora. UpdatedAt toma el mismo valor.
	CreatedAt time.Time
}

// ImportTicket crea un ticket con el estado, el creador y la fecha indicados,
// sin comprobar permisos. Lo usa la carga de fixtures; el resto del código debe usar Create.
func (s *TicketService) ImportTicket(ctx context.Context, in ImportTicketInput) (*models.Ticket, error) {
	t, err := s.buildTicket(in.Title, in.Description, in.Priority, in.Category, in.Tags)
	if err != nil {
		return nil, err
	}
	t.Status = in.Status
	if t.Status == "" {
		t.Status = models.StatusOpen
	}
	if !t.Status.Valid() {
		return nil, &ValidationError{Fields: map[string]string{"status": msgStatusInvalid}}
	}

	creator, err := s.users.FindByEmail(ctx, NormalizeEmail(in.CreatorEmail))
	if err != nil || !creator.BelongsTo(in.OrganizationID) {
		return nil, &ValidationError{Fields: map[string]string{"creator": "el creador debe ser un usuario de la organización"}}
	}
	t.OrganizationID, t.CreatorID = in.OrganizationID, creator.ID
	if in.AssigneeEmail != "" {
		assignee, err := s.users.FindByEmail(ctx, NormalizeEmail(in.AssigneeEmail))
		if err != nil || !assignee.BelongsTo(in.OrganizationID) ||
			(assignee.Role != models.RoleAgent && assignee.Role != models.RoleOrgAdmin) {
			return nil, &ValidationError{Fields: map[string]string{"assignee": msgAssigneeInvalid}}
		}
		t.AssigneeID = &assignee.ID
	}
	t.CreatedAt = in.CreatedAt.UTC()
	if in.CreatedAt.IsZero() {
		t.CreatedAt = s.now().UTC()
	}
	t.UpdatedAt = t.CreatedAt
	if err := s.tickets.Create(ctx, t); err != nil {
		return nil, fmt.Errorf("importar ticket %q: %w", t.Title, err)
	}
	return s.tickets.FindByID(ctx, t.ID)
}
