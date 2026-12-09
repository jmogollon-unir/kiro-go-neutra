package models

import (
	"encoding/json"
	"strings"
	"time"
)

// Acciones del registro de auditoría. El prefijo antes del punto es la categoría.
const (
	ActionRegister         = "auth.register"
	ActionLogin            = "auth.login"
	ActionLogout           = "auth.logout"
	ActionPasswordReset    = "auth.password_reset"
	ActionOrgCreate        = "org.create"
	ActionOrgDeactivate    = "org.deactivate"
	ActionUserInvite       = "user.invite"
	ActionInvitationAccept = "user.invitation_accepted"
	ActionUserRoleChange   = "user.role_change"
	ActionUserDeactivate   = "user.deactivate"
	ActionUserReactivate   = "user.reactivate"
	ActionTicketCreate     = "ticket.create"
	ActionTicketUpdate     = "ticket.update"
	ActionTicketStatus     = "ticket.status_change"
	ActionTicketAssign     = "ticket.assign"
	ActionTicketUnassign   = "ticket.unassign"
	ActionTicketDelete     = "ticket.delete"
	ActionExportTickets    = "export.tickets"
	ActionExportMonthly    = "export.monthly_report"
)

// Tipos de entidad sobre los que actúan los eventos.
const (
	EntityTicket       = "ticket"
	EntityUser         = "user"
	EntityOrganization = "organization"
	EntityInvitation   = "invitation"
)

// EntityTypes son los tipos de entidad que pueden aparecer en un evento.
var EntityTypes = []string{EntityTicket, EntityUser, EntityOrganization, EntityInvitation}

// AuditActionInfo describe una acción auditable.
type AuditActionInfo struct {
	Code  string
	Label string
}

// AuditActions son todas las acciones que se registran, agrupadas por categoría.
var AuditActions = []AuditActionInfo{
	{ActionRegister, "Registro de usuario"},
	{ActionLogin, "Inicio de sesión"},
	{ActionLogout, "Cierre de sesión"},
	{ActionPasswordReset, "Contraseña restablecida"},
	{ActionOrgCreate, "Organización creada"},
	{ActionOrgDeactivate, "Organización desactivada"},
	{ActionUserInvite, "Invitación enviada"},
	{ActionInvitationAccept, "Invitación aceptada"},
	{ActionUserRoleChange, "Cambio de rol"},
	{ActionUserDeactivate, "Usuario desactivado"},
	{ActionUserReactivate, "Usuario reactivado"},
	{ActionTicketCreate, "Ticket creado"},
	{ActionTicketUpdate, "Ticket modificado"},
	{ActionTicketStatus, "Cambio de estado"},
	{ActionTicketAssign, "Ticket asignado"},
	{ActionTicketUnassign, "Agente retirado"},
	{ActionTicketDelete, "Ticket eliminado"},
	{ActionExportTickets, "Exportación de tickets"},
	{ActionExportMonthly, "Exportación del informe mensual"},
}

// AuditCategories son las categorías de acciones, con el nombre para el panel.
var AuditCategories = []AuditActionInfo{
	{"auth", "Autenticación"},
	{"org", "Organizaciones"},
	{"user", "Usuarios"},
	{"ticket", "Tickets"},
	{"export", "Exportaciones"},
}

// IsAuditAction indica si el código es una acción conocida.
func IsAuditAction(code string) bool {
	for _, a := range AuditActions {
		if a.Code == code {
			return true
		}
	}
	return false
}

// IsAuditCategory indica si el nombre es una categoría conocida.
func IsAuditCategory(name string) bool {
	for _, c := range AuditCategories {
		if c.Code == name {
			return true
		}
	}
	return false
}

// AuditActionLabel devuelve el nombre de una acción para mostrarlo; si no es
// conocida, devuelve el propio código.
func AuditActionLabel(code string) string {
	for _, a := range AuditActions {
		if a.Code == code {
			return a.Label
		}
	}
	return code
}

// AuditEvent es una entrada del registro de auditoría. Una vez escrita no se
// modifica. El usuario se guarda como identificador y como copia de su correo y
// nombre en ese momento.
type AuditEvent struct {
	ID             int64     `json:"id"`
	CreatedAt      time.Time `json:"created_at"`
	ActorID        *int64    `json:"actor_id"`
	ActorEmail     string    `json:"actor_email"`
	ActorName      string    `json:"actor_name"`
	OrganizationID *int64    `json:"organization_id"`
	Action         string    `json:"action"`
	EntityType     string    `json:"entity_type"`
	EntityID       *int64    `json:"entity_id"`
	// Details son los datos del cambio, como un objeto JSON.
	Details   json.RawMessage `json:"details"`
	IP        string          `json:"ip"`
	RequestID string          `json:"request_id"`
}

// ActionLabel es el nombre de la acción para el panel.
func (e *AuditEvent) ActionLabel() string { return AuditActionLabel(e.Action) }

// Category es la categoría de la acción (la parte anterior al punto).
func (e *AuditEvent) Category() string {
	cat, _, _ := strings.Cut(e.Action, ".")
	return cat
}

// AuditFilter son las condiciones de búsqueda del registro de auditoría.
type AuditFilter struct {
	OrganizationID *int64
	ActorID        *int64
	// Action es una acción exacta; ActionPrefix, el prefijo de una categoría
	// (por ejemplo "ticket."). Se pueden combinar.
	Action       string
	ActionPrefix string
	EntityType   string
	EntityID     *int64
	// From y To delimitan la fecha del evento, ambos incluidos.
	From, To *time.Time
	Desc     bool
	Limit    int
	Offset   int
}

// Tipos de notificación.
const (
	NotifyInvitation   = "invitation"
	NotifyTicketAssign = "ticket_assigned"
	NotifyTicketStatus = "ticket_status_changed"
)

// NotificationKinds son los tipos de notificación.
var NotificationKinds = []string{NotifyInvitation, NotifyTicketAssign, NotifyTicketStatus}

// Estados de entrega de una notificación.
const (
	NotifySent   = "sent"
	NotifyFailed = "failed"
)

// Notification es un correo que la aplicación envió a un usuario (o a una
// dirección invitada). Se guarda para que el destinatario pueda consultarlo.
type Notification struct {
	ID int64 `json:"id"`
	// UserID es el destinatario si tenía cuenta al enviarse; nil para los
	// invitados que todavía no la tienen.
	UserID    *int64    `json:"-"`
	Email     string    `json:"-"`
	Kind      string    `json:"kind"`
	Subject   string    `json:"subject"`
	Body      string    `json:"body"`
	TicketID  *int64    `json:"ticket_id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}
