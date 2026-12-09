package services

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"ticketflow/internal/mailer"
	"ticketflow/internal/models"
	"ticketflow/internal/reqctx"
)

// TicketNotifier avisa a los usuarios de los cambios en sus tickets. Las
// implementaciones no devuelven error: un fallo al avisar se escribe en el log
// pero no deshace el cambio.
type TicketNotifier interface {
	// TicketAssigned avisa de que el ticket se asignó a un agente.
	TicketAssigned(ctx context.Context, actor *models.User, t *models.Ticket)
	// TicketStatusChanged avisa de que el ticket pasó del estado from al que tiene ahora.
	TicketStatusChanged(ctx context.Context, actor *models.User, t *models.Ticket, from models.TicketStatus)
}

// InvitationNotifier deja constancia de una invitación enviada por correo.
type InvitationNotifier interface {
	// InvitationSent guarda la notificación de la invitación; sent indica si el
	// correo salió. El texto guardado no incluye el enlace de un solo uso.
	InvitationSent(ctx context.Context, actor *models.User, org *models.Organization, email string, role models.Role, sent bool)
}

// NotificationStore es el acceso a notificaciones que necesita NotificationService.
type NotificationStore interface {
	Create(ctx context.Context, n *models.Notification) error
	ListForUser(ctx context.Context, userID int64, email, kind string, limit, offset int) ([]*models.Notification, int, error)
}

// NotificationUsers es el acceso a usuarios que necesita NotificationService.
type NotificationUsers interface {
	FindByID(ctx context.Context, id int64) (*models.User, error)
}

// NotificationService envía los correos de aviso, los guarda para que cada
// destinatario pueda consultarlos y los lista.
type NotificationService struct {
	store   NotificationStore
	users   NotificationUsers
	mail    mailer.Mailer
	baseURL string
	now     func() time.Time
	log     *slog.Logger
}

// NewNotificationService crea el servicio. baseURL es la URL pública usada en
// los enlaces a los tickets. Si now es nil usa time.Now y si log es nil, slog.Default().
func NewNotificationService(store NotificationStore, users NotificationUsers, mail mailer.Mailer, baseURL string, now func() time.Time, log *slog.Logger) *NotificationService {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	return &NotificationService{
		store: store, users: users, mail: mail, baseURL: strings.TrimRight(baseURL, "/"), now: now, log: log,
	}
}

// oneLine deja un texto en una sola línea y lo acorta. Se usa para el asunto de
// los correos, que no puede llevar saltos de línea (permitirían añadir cabeceras).
func oneLine(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
	return clip(strings.Join(strings.Fields(s), " "), max)
}

func (s *NotificationService) ticketLink(t *models.Ticket) string {
	return fmt.Sprintf("%s/app/tickets/%d", s.baseURL, t.ID)
}

// recipient carga al destinatario de un aviso. Devuelve nil si es la propia
// persona que hizo el cambio (no necesita que se lo cuenten), si no existe o si
// su cuenta (o su organización) está desactivada.
func (s *NotificationService) recipient(ctx context.Context, id int64, actor *models.User) *models.User {
	if actor != nil && actor.ID == id {
		return nil
	}
	u, err := s.users.FindByID(ctx, id)
	if err != nil || !u.CanSignIn() {
		return nil
	}
	return u
}

// deliver envía el correo y guarda la notificación. Si el envío falla se guarda
// igualmente, marcada como fallida, y se escribe en el log.
func (s *NotificationService) deliver(ctx context.Context, user *models.User, email, kind, subject, body string, ticketID *int64) {
	status := models.NotifySent
	if err := s.mail.Send(ctx, mailer.Message{To: email, Subject: subject, Body: body}); err != nil {
		status = models.NotifyFailed
		s.log.Error("no se pudo enviar la notificación", append([]any{"kind", kind, "error", err}, reqctx.Attrs(ctx)...)...)
	}
	s.record(ctx, user, email, kind, subject, body, ticketID, status)
}

func (s *NotificationService) record(ctx context.Context, user *models.User, email, kind, subject, body string, ticketID *int64, status string) {
	n := &models.Notification{
		Email: email, Kind: kind, Subject: subject, Body: body, TicketID: ticketID, Status: status, CreatedAt: s.now().UTC(),
	}
	if user != nil {
		n.UserID = idPtr(user.ID)
	}
	if err := s.store.Create(ctx, n); err != nil {
		s.log.Error("no se pudo guardar la notificación", append([]any{"kind", kind, "error", err}, reqctx.Attrs(ctx)...)...)
	}
}

// TicketAssigned avisa al agente asignado y al creador del ticket, salvo a
// quien hizo la asignación. Un ticket sin agente no genera avisos.
func (s *NotificationService) TicketAssigned(ctx context.Context, actor *models.User, t *models.Ticket) {
	if t.AssigneeID == nil {
		return
	}
	title := oneLine(t.Title, 100)
	by := "Un compañero"
	if actor != nil {
		by = oneLine(actor.Name, 60)
	}
	ticket := idPtr(t.ID)

	if agent := s.recipient(ctx, *t.AssigneeID, actor); agent != nil {
		s.deliver(ctx, agent, agent.Email, models.NotifyTicketAssign,
			fmt.Sprintf("Ticket #%d asignado: %s", t.ID, title),
			fmt.Sprintf("Hola %s,\n\n%s te ha asignado el ticket #%d «%s» (prioridad %s, estado %s).\n\nVer el ticket: %s\n",
				oneLine(agent.Name, 60), by, t.ID, title, strings.ToLower(t.Priority.Label()), strings.ToLower(t.Status.Label()), s.ticketLink(t)),
			ticket)
	}
	if t.CreatorID != *t.AssigneeID {
		if creator := s.recipient(ctx, t.CreatorID, actor); creator != nil {
			s.deliver(ctx, creator, creator.Email, models.NotifyTicketAssign,
				fmt.Sprintf("Tu ticket #%d tiene un agente asignado", t.ID),
				fmt.Sprintf("Hola %s,\n\nTu ticket #%d «%s» ha sido asignado a %s.\n\nVer el ticket: %s\n",
					oneLine(creator.Name, 60), t.ID, title, oneLine(t.AssigneeName, 60), s.ticketLink(t)),
				ticket)
		}
	}
}

// TicketStatusChanged avisa al creador y al agente asignado del ticket, salvo a
// quien hizo el cambio.
func (s *NotificationService) TicketStatusChanged(ctx context.Context, actor *models.User, t *models.Ticket, from models.TicketStatus) {
	title := oneLine(t.Title, 100)
	by := "Un compañero"
	if actor != nil {
		by = oneLine(actor.Name, 60)
	}
	ids := []int64{t.CreatorID}
	if t.AssigneeID != nil && *t.AssigneeID != t.CreatorID {
		ids = append(ids, *t.AssigneeID)
	}
	for _, id := range ids {
		u := s.recipient(ctx, id, actor)
		if u == nil {
			continue
		}
		s.deliver(ctx, u, u.Email, models.NotifyTicketStatus,
			fmt.Sprintf("Ticket #%d: ahora está %s", t.ID, strings.ToLower(t.Status.Label())),
			fmt.Sprintf("Hola %s,\n\n%s ha cambiado el estado del ticket #%d «%s» de «%s» a «%s».\n\nVer el ticket: %s\n",
				oneLine(u.Name, 60), by, t.ID, title, from.Label(), t.Status.Label(), s.ticketLink(t)),
			idPtr(t.ID))
	}
}

// InvitationSent guarda la notificación de una invitación. El correo con el
// enlace ya lo envió MembershipService; aquí solo se deja constancia, sin el
// enlace, para que la persona invitada pueda ver que la recibió y de quién.
func (s *NotificationService) InvitationSent(ctx context.Context, actor *models.User, org *models.Organization, email string, role models.Role, sent bool) {
	by := "Un administrador"
	if actor != nil {
		by = oneLine(actor.Name, 60)
	}
	status := models.NotifySent
	if !sent {
		status = models.NotifyFailed
	}
	s.record(ctx, nil, email, models.NotifyInvitation,
		fmt.Sprintf("Invitación para unirte a %s en TicketFlow", oneLine(org.Name, 100)),
		fmt.Sprintf("%s te ha invitado a unirte a la organización «%s» en TicketFlow con el rol de %s. "+
			"El enlace de un solo uso para aceptar la invitación se envía por correo y no se guarda aquí.",
			by, oneLine(org.Name, 100), strings.ToLower(role.Label())),
		nil, status)
}

// NotificationQuery son los criterios del listado de notificaciones.
type NotificationQuery struct {
	// Kind filtra por tipo (invitation, ticket_assigned o ticket_status_changed).
	Kind   string
	Limit  int
	Offset int
}

// List devuelve las notificaciones del usuario, las más recientes primero. Cada
// usuario solo ve las suyas.
func (s *NotificationService) List(ctx context.Context, user *models.User, q NotificationQuery) (*models.Page[*models.Notification], error) {
	if user == nil {
		return nil, ErrForbidden
	}
	kind := strings.TrimSpace(q.Kind)
	if kind != "" {
		known := false
		for _, k := range models.NotificationKinds {
			known = known || k == kind
		}
		if !known {
			return nil, &ValidationError{Fields: map[string]string{"kind": "el tipo debe ser " + strings.Join(models.NotificationKinds, ", ")}}
		}
	}
	limit, offset := normalizePage(q.Limit, q.Offset)
	items, total, err := s.store.ListForUser(ctx, user.ID, user.Email, kind, limit, offset)
	if err != nil {
		return nil, err
	}
	return &models.Page[*models.Notification]{Items: items, Total: total, Limit: limit, Offset: offset}, nil
}
