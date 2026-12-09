package models

import "time"

// TicketPriority es la prioridad de un ticket.
type TicketPriority string

const (
	PriorityLow    TicketPriority = "low"
	PriorityMedium TicketPriority = "medium"
	PriorityHigh   TicketPriority = "high"
	PriorityUrgent TicketPriority = "urgent"
)

// TicketPriorities son las prioridades de menor a mayor.
var TicketPriorities = []TicketPriority{PriorityLow, PriorityMedium, PriorityHigh, PriorityUrgent}

// Valid indica si es una de las cuatro prioridades.
func (p TicketPriority) Valid() bool {
	for _, v := range TicketPriorities {
		if p == v {
			return true
		}
	}
	return false
}

// Label es el nombre de la prioridad para mostrarlo en el panel.
func (p TicketPriority) Label() string {
	switch p {
	case PriorityLow:
		return "Baja"
	case PriorityMedium:
		return "Media"
	case PriorityHigh:
		return "Alta"
	case PriorityUrgent:
		return "Urgente"
	}
	return string(p)
}

// TicketStatus es el estado de un ticket.
type TicketStatus string

const (
	StatusOpen       TicketStatus = "open"
	StatusInProgress TicketStatus = "in_progress"
	StatusOnHold     TicketStatus = "on_hold"
	StatusResolved   TicketStatus = "resolved"
	StatusClosed     TicketStatus = "closed"
)

// TicketStatuses son los estados en el orden del flujo de trabajo.
var TicketStatuses = []TicketStatus{StatusOpen, StatusInProgress, StatusOnHold, StatusResolved, StatusClosed}

// Valid indica si es uno de los cinco estados.
func (s TicketStatus) Valid() bool {
	for _, v := range TicketStatuses {
		if s == v {
			return true
		}
	}
	return false
}

// Label es el nombre del estado para mostrarlo en el panel.
func (s TicketStatus) Label() string {
	switch s {
	case StatusOpen:
		return "Abierto"
	case StatusInProgress:
		return "En progreso"
	case StatusOnHold:
		return "En espera"
	case StatusResolved:
		return "Resuelto"
	case StatusClosed:
		return "Cerrado"
	}
	return string(s)
}

// Ticket es una incidencia de soporte de una organización.
type Ticket struct {
	ID               int64          `json:"id"`
	OrganizationID   int64          `json:"organization_id"`
	OrganizationName string         `json:"organization_name"`
	Title            string         `json:"title"`
	Description      string         `json:"description"`
	Priority         TicketPriority `json:"priority"`
	Status           TicketStatus   `json:"status"`
	Category         string         `json:"category"`
	Tags             []string       `json:"tags"`
	CreatorID        int64          `json:"creator_id"`
	CreatorName      string         `json:"creator_name"`
	AssigneeID       *int64         `json:"assignee_id"`
	AssigneeName     string         `json:"assignee_name,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
}

// TicketStats es el número de tickets por estado.
type TicketStats struct {
	Total    int                  `json:"total"`
	ByStatus map[TicketStatus]int `json:"by_status"`
}

// TicketSortFields son los campos por los que se puede ordenar el listado.
var TicketSortFields = []string{
	"id", "title", "description", "priority", "status", "category",
	"organization_id", "creator_id", "assignee_id", "created_at", "updated_at",
}

// TicketFilter son las condiciones de búsqueda que aplica el repositorio.
// Las condiciones se combinan con AND. Dentro de Statuses y Priorities basta
// con que se cumpla una; con Tags deben cumplirse todas.
type TicketFilter struct {
	OrganizationID *int64
	CreatorID      *int64
	Statuses       []TicketStatus
	Priorities     []TicketPriority
	Category       string
	Tags           []string
	AssigneeID     *int64
	Unassigned     bool
	// Terms son palabras en minúsculas que deben aparecer en el título o la descripción.
	Terms []string
	// Los rangos de fechas son inclusivos.
	CreatedFrom, CreatedTo *time.Time
	UpdatedFrom, UpdatedTo *time.Time

	// Sort es una de TicketSortFields; Desc invierte el orden.
	Sort   string
	Desc   bool
	Limit  int
	Offset int
}

// TicketPatch son los cambios parciales de un ticket. Los campos nil no se modifican.
type TicketPatch struct {
	Title       *string
	Description *string
	Priority    *TicketPriority
	Category    *string
	Tags        *[]string
}
