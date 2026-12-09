package services

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"ticketflow/internal/mailer"
	"ticketflow/internal/models"
)

func (a *audited) notifications(t *testing.T, u *models.User, q NotificationQuery) *models.Page[*models.Notification] {
	t.Helper()
	page, err := a.notify.List(context.Background(), u, q)
	if err != nil {
		t.Fatalf("notificaciones de %s: %v", u.Email, err)
	}
	return page
}

func (a *audited) subjectsOf(t *testing.T, u *models.User) []string {
	t.Helper()
	var out []string
	for _, n := range a.notifications(t, u, NotificationQuery{}).Items {
		out = append(out, n.Subject)
	}
	return out
}

// mailTo devuelve los correos enviados a la dirección de un usuario, sin contar los de otros flujos.
func (a *audited) mailTo(u *models.User) []mailer.Message { return a.mail.SentTo(u.Email) }

// ticketFor crea un ticket del cliente (con el reloj parado) y limpia el correo enviado.
func (a *audited) ticketFor(t *testing.T, creator *models.User, title string) *models.Ticket {
	t.Helper()
	tk := a.create(t, creator, title)
	a.mail.Clear()
	return tk
}

// ---------- Asignación ----------

func TestAssigningATicketNotifiesTheAssigneeAndTheCreator(t *testing.T) {
	a := newAudited(t)
	tk := a.ticketFor(t, a.acmeCustomer, "VPN caída")

	if _, err := a.tickets.Assign(context.Background(), a.acmeAdmin, tk.ID, a.acmeAgent.ID); err != nil {
		t.Fatal(err)
	}

	// El agente recibe el aviso de asignación.
	msgs := a.mailTo(a.acmeAgent)
	if len(msgs) != 1 {
		t.Fatalf("el agente debe recibir 1 correo, recibió %d", len(msgs))
	}
	link := fmt.Sprintf("https://tickets.example.com/app/tickets/%d", tk.ID)
	m := msgs[0]
	if m.Subject != fmt.Sprintf("Ticket #%d asignado: VPN caída", tk.ID) {
		t.Errorf("asunto: %q", m.Subject)
	}
	for _, want := range []string{a.acmeAgent.Name, a.acmeAdmin.Name + " te ha asignado", "«VPN caída»", "prioridad media", "estado abierto", link} {
		if !strings.Contains(m.Body, want) {
			t.Errorf("falta %q en el correo del agente:\n%s", want, m.Body)
		}
	}

	// El creador recibe el aviso de que su ticket ya tiene agente.
	msgs = a.mailTo(a.acmeCustomer)
	if len(msgs) != 1 || msgs[0].Subject != fmt.Sprintf("Tu ticket #%d tiene un agente asignado", tk.ID) ||
		!strings.Contains(msgs[0].Body, "ha sido asignado a "+a.acmeAgent.Name) || !strings.Contains(msgs[0].Body, link) {
		t.Errorf("correo del creador: %+v", msgs)
	}
	// Quien hizo la asignación no recibe nada, ni nadie más.
	if got := a.mailTo(a.acmeAdmin); len(got) != 0 {
		t.Errorf("el administrador que asignó no debe recibir correo: %v", got)
	}
	if n := len(a.mail.Sent()); n != 2 {
		t.Errorf("solo dos correos: %d", n)
	}

	// Cada uno puede ver el suyo en sus notificaciones.
	for _, u := range []*models.User{a.acmeAgent, a.acmeCustomer} {
		page := a.notifications(t, u, NotificationQuery{})
		if page.Total != 1 || page.Items[0].Kind != "ticket_assigned" || page.Items[0].Status != "sent" ||
			page.Items[0].TicketID == nil || *page.Items[0].TicketID != tk.ID || !page.Items[0].CreatedAt.Equal(a.clock.Now()) {
			t.Errorf("notificaciones de %s: %+v", u.Email, page.Items)
		}
		if page.Items[0].Subject != a.mailTo(u)[0].Subject || page.Items[0].Body != a.mailTo(u)[0].Body {
			t.Errorf("la notificación guardada es el correo enviado a %s", u.Email)
		}
	}
	if a.notifications(t, a.acmeAdmin, NotificationQuery{}).Total != 0 {
		t.Error("el administrador no tiene notificaciones")
	}
}

func TestAssignmentNeverNotifiesTheActorOrTheSamePersonTwice(t *testing.T) {
	ctx := context.Background()
	t.Run("el agente se asigna a sí mismo", func(t *testing.T) {
		a := newAudited(t)
		tk := a.ticketFor(t, a.acmeCustomer, "T")
		_, _ = a.tickets.Assign(ctx, a.acmeAgent, tk.ID, a.acmeAgent.ID)
		if got := a.mailTo(a.acmeAgent); len(got) != 0 {
			t.Errorf("no se avisa a quien se asigna a sí mismo: %v", got)
		}
		if got := a.mailTo(a.acmeCustomer); len(got) != 1 {
			t.Errorf("el creador sí: %d", len(got))
		}
	})
	t.Run("el creador es el agente asignado", func(t *testing.T) {
		a := newAudited(t)
		tk := a.ticketFor(t, a.acmeAgent, "T")
		_, _ = a.tickets.Assign(ctx, a.acmeAdmin, tk.ID, a.acmeAgent.ID)
		if got := a.mailTo(a.acmeAgent); len(got) != 1 {
			t.Errorf("un solo correo para quien es creador y agente: %d", len(got))
		}
	})
	t.Run("el creador es quien asigna", func(t *testing.T) {
		a := newAudited(t)
		tk := a.ticketFor(t, a.acmeAgent, "T")
		_, _ = a.tickets.Assign(ctx, a.acmeAgent, tk.ID, a.acmeAdmin.ID)
		if got := a.mailTo(a.acmeAgent); len(got) != 0 {
			t.Errorf("el creador que asigna no recibe aviso: %v", got)
		}
		if got := a.mailTo(a.acmeAdmin); len(got) != 1 {
			t.Errorf("el agente asignado sí: %d", len(got))
		}
	})
	t.Run("reasignar avisa al nuevo agente y no al anterior", func(t *testing.T) {
		a := newAudited(t)
		tk := a.ticketFor(t, a.acmeCustomer, "T")
		_, _ = a.tickets.Assign(ctx, a.global, tk.ID, a.acmeAgent.ID)
		a.mail.Clear()
		_, _ = a.tickets.Assign(ctx, a.global, tk.ID, a.acmeAdmin.ID)
		if len(a.mailTo(a.acmeAdmin)) != 1 || len(a.mailTo(a.acmeAgent)) != 0 {
			t.Errorf("nuevo=%d anterior=%d", len(a.mailTo(a.acmeAdmin)), len(a.mailTo(a.acmeAgent)))
		}
	})
}

func TestAssignmentOperationsWithoutANewAgentSendNothing(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	tk := a.ticketFor(t, a.acmeCustomer, "T")
	_, _ = a.tickets.Unassign(ctx, a.acmeAgent, tk.ID) // ya sin agente
	a.mustAssign(t, a.acmeAdmin, tk.ID, a.acmeAgent)
	a.mail.Clear()

	_, _ = a.tickets.Assign(ctx, a.acmeAdmin, tk.ID, a.acmeAgent.ID) // el mismo agente
	_, _ = a.tickets.Unassign(ctx, a.acmeAdmin, tk.ID)               // quitar no avisa
	_, _ = a.tickets.Assign(ctx, a.acmeCustomer, tk.ID, a.acmeAgent.ID)
	_, _ = a.tickets.Assign(ctx, a.acmeAdmin, tk.ID, a.globexAgent.ID) // inválido
	if n := len(a.mail.Sent()); n != 0 {
		t.Errorf("no debe salir ningún correo: %d", n)
	}
}

func TestDeactivatedUsersAreNotNotified(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	tk := a.ticketFor(t, a.acmeCustomer, "T")
	_ = a.users.SetActive(ctx, a.acmeCustomer.ID, false)
	_, _ = a.tickets.Assign(ctx, a.acmeAdmin, tk.ID, a.acmeAgent.ID)
	if len(a.mailTo(a.acmeCustomer)) != 0 || a.notifications(t, a.acmeCustomer, NotificationQuery{}).Total != 0 {
		t.Error("una cuenta desactivada no recibe avisos")
	}
	if len(a.mailTo(a.acmeAgent)) != 1 {
		t.Error("el agente sí")
	}
	// Tampoco si se desactiva toda su organización.
	a.mail.Clear()
	_ = a.users.SetActive(ctx, a.acmeCustomer.ID, true)
	if _, err := a.orgs.Deactivate(ctx, a.global, a.acme.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = a.tickets.ChangeStatus(ctx, a.global, tk.ID, models.StatusResolved)
	if n := len(a.mail.Sent()); n != 0 {
		t.Errorf("los usuarios de una organización desactivada no reciben correo: %d", n)
	}
}

// ---------- Cambio de estado ----------

func TestStatusChangeNotifiesCreatorAndAssigneeExceptTheActor(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*audited, *models.Ticket) {
		a := newAudited(t)
		tk := a.create(t, a.acmeCustomer, "Sin red")
		a.mustAssign(t, a.acmeAdmin, tk.ID, a.acmeAgent)
		a.mail.Clear()
		return a, tk
	}

	t.Run("el agente cambia el estado: se avisa al creador", func(t *testing.T) {
		a, tk := setup(t)
		if _, err := a.tickets.ChangeStatus(ctx, a.acmeAgent, tk.ID, models.StatusResolved); err != nil {
			t.Fatal(err)
		}
		msgs := a.mailTo(a.acmeCustomer)
		if len(msgs) != 1 {
			t.Fatalf("el creador recibe 1 correo: %d", len(msgs))
		}
		link := fmt.Sprintf("https://tickets.example.com/app/tickets/%d", tk.ID)
		if msgs[0].Subject != fmt.Sprintf("Ticket #%d: ahora está resuelto", tk.ID) {
			t.Errorf("asunto: %q", msgs[0].Subject)
		}
		for _, want := range []string{a.acmeCustomer.Name, a.acmeAgent.Name + " ha cambiado el estado", "«Sin red»", "de «Abierto» a «Resuelto»", link} {
			if !strings.Contains(msgs[0].Body, want) {
				t.Errorf("falta %q:\n%s", want, msgs[0].Body)
			}
		}
		if len(a.mailTo(a.acmeAgent)) != 0 || len(a.mail.Sent()) != 1 {
			t.Error("quien cambia el estado no recibe aviso")
		}
		page := a.notifications(t, a.acmeCustomer, NotificationQuery{Kind: "ticket_status_changed"})
		if page.Total != 1 || *page.Items[0].TicketID != tk.ID || page.Items[0].Status != "sent" {
			t.Errorf("notificación: %+v", page.Items)
		}
	})
	t.Run("el administrador cambia el estado: se avisa al creador y al agente", func(t *testing.T) {
		a, tk := setup(t)
		_, _ = a.tickets.ChangeStatus(ctx, a.acmeAdmin, tk.ID, models.StatusInProgress)
		if len(a.mailTo(a.acmeCustomer)) != 1 || len(a.mailTo(a.acmeAgent)) != 1 || len(a.mailTo(a.acmeAdmin)) != 0 || len(a.mail.Sent()) != 2 {
			t.Errorf("creador=%d agente=%d administrador=%d total=%d", len(a.mailTo(a.acmeCustomer)), len(a.mailTo(a.acmeAgent)), len(a.mailTo(a.acmeAdmin)), len(a.mail.Sent()))
		}
	})
	t.Run("el cliente cierra su ticket: se avisa al agente", func(t *testing.T) {
		a, tk := setup(t)
		_, _ = a.tickets.ChangeStatus(ctx, a.acmeCustomer, tk.ID, models.StatusClosed)
		msgs := a.mailTo(a.acmeAgent)
		if len(msgs) != 1 || !strings.Contains(msgs[0].Body, a.acmeCustomer.Name+" ha cambiado") || !strings.Contains(msgs[0].Subject, "cerrado") {
			t.Errorf("correo del agente: %+v", msgs)
		}
		if len(a.mailTo(a.acmeCustomer)) != 0 {
			t.Error("el cliente que cierra no recibe aviso")
		}
	})
	t.Run("sin agente solo se avisa al creador", func(t *testing.T) {
		a := newAudited(t)
		tk := a.ticketFor(t, a.acmeCustomer, "T")
		_, _ = a.tickets.ChangeStatus(ctx, a.acmeAgent, tk.ID, models.StatusOnHold)
		if n := len(a.mail.Sent()); n != 1 || len(a.mailTo(a.acmeCustomer)) != 1 {
			t.Errorf("correos: %d", n)
		}
	})
	t.Run("si el creador es el agente, un solo aviso", func(t *testing.T) {
		a := newAudited(t)
		tk := a.create(t, a.acmeAgent, "T")
		a.mustAssign(t, a.acmeAdmin, tk.ID, a.acmeAgent)
		a.mail.Clear()
		_, _ = a.tickets.ChangeStatus(ctx, a.acmeAdmin, tk.ID, models.StatusResolved)
		if n := len(a.mail.Sent()); n != 1 {
			t.Errorf("correos: %d", n)
		}
	})
	t.Run("sin cambio real o sin permiso no se avisa", func(t *testing.T) {
		a, tk := setup(t)
		_, _ = a.tickets.ChangeStatus(ctx, a.acmeAgent, tk.ID, models.StatusOpen)        // mismo estado
		_, _ = a.tickets.ChangeStatus(ctx, a.acmeCustomer, tk.ID, models.StatusResolved) // prohibido
		_, _ = a.tickets.ChangeStatus(ctx, a.globexAgent, tk.ID, models.StatusClosed)    // otra organización
		_, _ = a.tickets.ChangeStatus(ctx, a.acmeAgent, tk.ID, "inventado")              // inválido
		if n := len(a.mail.Sent()); n != 0 {
			t.Errorf("correos: %d", n)
		}
	})
}

func TestTicketUpdatesAndDeletionsDoNotSendNotifications(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	tk := a.create(t, a.acmeCustomer, "T")
	a.mustAssign(t, a.acmeAdmin, tk.ID, a.acmeAgent)
	a.mail.Clear()
	title := "Otro título"
	_, _ = a.tickets.Update(ctx, a.acmeAgent, tk.ID, UpdateTicketInput{Title: &title})
	_ = a.tickets.Delete(ctx, a.acmeAdmin, tk.ID)
	if n := len(a.mail.Sent()); n != 0 {
		t.Errorf("solo la asignación y el cambio de estado avisan: %d correos", n)
	}
}

// ---------- Contenido y fallos ----------

func TestOneLineMakesSafeSingleLineText(t *testing.T) {
	cases := map[string]string{
		"normal":                      "normal",
		"  muchos   espacios  ":       "muchos espacios",
		"con\nsalto\r\nde línea":      "con salto de línea",
		"Subject: x\r\nBcc: a@b.test": "Subject: x Bcc: a@b.test",
		"tab\ty\x00nulo":              "tab y nulo",
		"invertido\u202etexto":        "invertido texto",
		"ancho\u200bcero":             "ancho cero",
		"":                            "",
	}
	for in, want := range cases {
		got := oneLine(in, 100)
		if got != want || strings.ContainsAny(got, "\r\n\x00\t") {
			t.Errorf("oneLine(%q) = %q, se esperaba %q", in, got, want)
		}
	}
	if got := oneLine(strings.Repeat("ñ", 300), 10); got != strings.Repeat("ñ", 10)+"…" {
		t.Errorf("recorte: %q", got)
	}
}

func TestNotificationSubjectsStayOnOneLineAndBounded(t *testing.T) {
	a := newAudited(t)
	long := strings.Repeat("palabra ", 24) // 191 caracteres: válido pero más largo que lo que cabe en un asunto
	tk := a.create(t, a.acmeCustomer, long)
	a.mail.Clear()
	_, _ = a.tickets.Assign(context.Background(), a.acmeAdmin, tk.ID, a.acmeAgent.ID)
	for _, m := range a.mail.Sent() {
		if strings.ContainsAny(m.Subject, "\r\n") || len([]rune(m.Subject)) > 140 {
			t.Errorf("asunto de una línea y acotado: %d caracteres: %q", len([]rune(m.Subject)), m.Subject)
		}
		if strings.Contains(m.Subject, "palabra") && !strings.Contains(m.Subject, "…") {
			t.Errorf("el título largo debe acortarse en el asunto: %q", m.Subject)
		}
	}
}

func TestMailFailureIsRecordedAndDoesNotBreakTheAction(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	tk := a.ticketFor(t, a.acmeCustomer, "T")
	a.notify.mail = failingMailer{}

	got, err := a.tickets.Assign(ctx, a.acmeAdmin, tk.ID, a.acmeAgent.ID)
	if err != nil || got.AssigneeID == nil || *got.AssigneeID != a.acmeAgent.ID {
		t.Fatalf("la asignación debe hacerse aunque falle el correo: (%+v, %v)", got, err)
	}
	if _, err := a.tickets.ChangeStatus(ctx, a.acmeAgent, tk.ID, models.StatusClosed); err != nil {
		t.Fatalf("el cambio de estado también: %v", err)
	}
	for _, u := range []*models.User{a.acmeAgent, a.acmeCustomer} {
		for _, n := range a.notifications(t, u, NotificationQuery{}).Items {
			if n.Status != "failed" {
				t.Errorf("la notificación de %s debe constar como fallida: %+v", u.Email, n)
			}
		}
	}
	if a.notifications(t, a.acmeAgent, NotificationQuery{}).Total != 1 || a.notifications(t, a.acmeCustomer, NotificationQuery{}).Total != 2 {
		t.Error("las notificaciones se guardan aunque el correo falle")
	}
	if !strings.Contains(a.logs.String(), "no se pudo enviar la notificación") || !strings.Contains(a.logs.String(), "smtp caído") {
		t.Errorf("el fallo debe quedar en el log:\n%s", a.logs.String())
	}
}

type failingNotificationStore struct{ NotificationStore }

func (failingNotificationStore) Create(context.Context, *models.Notification) error {
	return errors.New("base de datos llena")
}

func TestNotificationStoreFailureIsLoggedAndDoesNotBreakTheAction(t *testing.T) {
	a := newAudited(t)
	tk := a.ticketFor(t, a.acmeCustomer, "T")
	a.notify.store = failingNotificationStore{a.notify.store}

	if _, err := a.tickets.Assign(context.Background(), a.acmeAdmin, tk.ID, a.acmeAgent.ID); err != nil {
		t.Fatalf("la asignación debe hacerse: %v", err)
	}
	if len(a.mailTo(a.acmeAgent)) != 1 {
		t.Error("el correo sale aunque no se pueda guardar la notificación")
	}
	if !strings.Contains(a.logs.String(), "no se pudo guardar la notificación") || !strings.Contains(a.logs.String(), "base de datos llena") {
		t.Errorf("log:\n%s", a.logs.String())
	}
}

// ---------- Invitaciones ----------

func TestInvitationLeavesANotificationWithoutTheSecretLink(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	a.mail.Clear()

	if _, err := a.members.Invite(ctx, a.acmeAdmin, a.acme.ID, "nuevo@example.com", models.RoleAgent); err != nil {
		t.Fatal(err)
	}
	// El correo con el enlace sale como siempre.
	token := a.inviteToken(t, "nuevo@example.com")
	if len(token) < 40 {
		t.Fatalf("el correo debe llevar el enlace: %q", token)
	}

	// La notificación guardada no lleva el enlace: ni el token ni la ruta de aceptación.
	var stored []*models.Notification
	if err := func() error {
		rows, err := a.db.Query(`SELECT id, user_id, email, kind, subject, body, status FROM notifications`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n models.Notification
			var uid *int64
			if err := rows.Scan(&n.ID, &uid, &n.Email, &n.Kind, &n.Subject, &n.Body, &n.Status); err != nil {
				return err
			}
			n.UserID = uid
			stored = append(stored, &n)
		}
		return rows.Err()
	}(); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 {
		t.Fatalf("debe haber 1 notificación: %d", len(stored))
	}
	n := stored[0]
	if n.Kind != "invitation" || n.Status != "sent" || n.Email != "nuevo@example.com" || n.UserID != nil {
		t.Errorf("notificación: %+v", n)
	}
	for _, want := range []string{a.acmeAdmin.Name, "«Acme»", "agente de soporte"} {
		if !strings.Contains(n.Body, want) {
			t.Errorf("falta %q en la notificación: %s", want, n.Body)
		}
	}
	for _, secret := range []string{token, "invitations/accept", "token=", "https://"} {
		if strings.Contains(n.Body, secret) || strings.Contains(n.Subject, secret) {
			t.Errorf("la notificación guardada contiene %q", secret)
		}
	}

	// Cuando la persona crea su cuenta, ve la invitación entre sus notificaciones.
	user, err := a.members.AcceptInvitation(ctx, token, "Nora Nueva", pw)
	if err != nil {
		t.Fatal(err)
	}
	page := a.notifications(t, user, NotificationQuery{})
	if page.Total != 1 || page.Items[0].Kind != "invitation" || page.Items[0].TicketID != nil {
		t.Errorf("notificaciones del invitado: %+v", page.Items)
	}
	// Otros usuarios no la ven, ni siquiera el administrador que invitó.
	if a.notifications(t, a.acmeAdmin, NotificationQuery{}).Total != 0 || a.notifications(t, a.acmeAgent, NotificationQuery{}).Total != 0 {
		t.Error("la invitación es de quien la recibe")
	}
}

func TestInvitationMailFailureIsRecordedAsFailed(t *testing.T) {
	a := newAudited(t)
	a.members.mail = failingMailer{}
	if _, err := a.members.Invite(context.Background(), a.acmeAdmin, a.acme.ID, "nuevo@example.com", models.RoleCustomer); !errors.Is(err, ErrMailFailed) {
		t.Fatalf("got %v", err)
	}
	var status string
	if err := a.db.QueryRow(`SELECT status FROM notifications WHERE email = 'nuevo@example.com'`).Scan(&status); err != nil || status != "failed" {
		t.Errorf("estado: %q (%v)", status, err)
	}
}

func TestRejectedInvitationsLeaveNoNotification(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	_, _ = a.members.Invite(ctx, a.acmeAgent, a.acme.ID, "a@example.com", models.RoleAgent)       // sin permiso
	_, _ = a.members.Invite(ctx, a.acmeAdmin, a.globex.ID, "b@example.com", models.RoleAgent)     // otra organización
	_, _ = a.members.Invite(ctx, a.acmeAdmin, a.acme.ID, "agent@acme.test", models.RoleAgent)     // ya tiene cuenta
	_, _ = a.members.Invite(ctx, a.acmeAdmin, a.acme.ID, "no-es-correo", models.RoleAgent)        // inválido
	_, _ = a.members.Invite(ctx, a.acmeAdmin, a.acme.ID, "c@example.com", models.RoleGlobalAdmin) // rol inválido
	var n int
	_ = a.db.QueryRow(`SELECT COUNT(*) FROM notifications`).Scan(&n)
	if n != 0 {
		t.Errorf("notificaciones: %d", n)
	}
}

func TestPasswordResetCodesAreNeverStoredAsNotifications(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	_ = a.svc.RequestPasswordReset(ctx, "agent@acme.test")
	code := a.lastCode(t, "agent@acme.test")

	if page := a.notifications(t, a.acmeAgent, NotificationQuery{}); page.Total != 0 {
		t.Errorf("el correo de recuperación no es una notificación: %+v", page.Items)
	}
	var n int
	_ = a.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE body LIKE ?`, "%"+code+"%").Scan(&n)
	if n != 0 {
		t.Error("el código de recuperación no debe guardarse en ninguna notificación")
	}
}

// ---------- Listado ----------

func TestEveryoneOnlySeesTheirOwnNotifications(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	tk := a.create(t, a.acmeCustomer, "T")
	a.mustAssign(t, a.acmeAdmin, tk.ID, a.acmeAgent)
	_, _ = a.tickets.ChangeStatus(ctx, a.acmeAgent, tk.ID, models.StatusResolved)

	cases := map[*models.User]int{a.acmeAgent: 1, a.acmeCustomer: 2, a.acmeAdmin: 0, a.global: 0, a.globexAgent: 0, a.globexCustomer: 0, a.selfAdded: 0}
	for u, want := range cases {
		if got := a.notifications(t, u, NotificationQuery{}).Total; got != want {
			t.Errorf("%s: %d notificaciones, se esperaban %d", u.Email, got, want)
		}
	}
	if _, err := a.notify.List(ctx, nil, NotificationQuery{}); !errors.Is(err, ErrForbidden) {
		t.Errorf("sin usuario: %v", err)
	}
}

func TestNotificationListKindFilterOrderAndPagination(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	// Seis eventos para el cliente: una asignación y cinco cambios de estado.
	tk := a.create(t, a.acmeCustomer, "T")
	a.mustAssign(t, a.acmeAdmin, tk.ID, a.acmeAgent)
	for _, st := range []models.TicketStatus{models.StatusInProgress, models.StatusOnHold, models.StatusResolved, models.StatusOpen, models.StatusClosed} {
		_, _ = a.tickets.ChangeStatus(ctx, a.acmeAgent, tk.ID, st)
	}

	all := a.notifications(t, a.acmeCustomer, NotificationQuery{})
	if all.Total != 6 || all.Items[0].Subject != fmt.Sprintf("Ticket #%d: ahora está cerrado", tk.ID) || all.Items[5].Kind != "ticket_assigned" {
		t.Errorf("de la más reciente a la más antigua: %v", a.subjectsOf(t, a.acmeCustomer))
	}
	if st := a.notifications(t, a.acmeCustomer, NotificationQuery{Kind: " ticket_status_changed "}); st.Total != 5 {
		t.Errorf("filtro por tipo: %d", st.Total)
	}
	if st := a.notifications(t, a.acmeCustomer, NotificationQuery{Kind: "invitation"}); st.Total != 0 || st.Items == nil {
		t.Errorf("tipo sin notificaciones: %+v", st)
	}
	page := a.notifications(t, a.acmeCustomer, NotificationQuery{Limit: 2, Offset: 2})
	if page.Total != 6 || len(page.Items) != 2 || page.Limit != 2 || page.Offset != 2 {
		t.Errorf("página: %+v", page)
	}
	if def := a.notifications(t, a.acmeCustomer, NotificationQuery{}); def.Limit != 50 || def.Offset != 0 {
		t.Errorf("por defecto: %d/%d", def.Limit, def.Offset)
	}
	if capped := a.notifications(t, a.acmeCustomer, NotificationQuery{Limit: 99999, Offset: -4}); capped.Limit != 200 || capped.Offset != 0 {
		t.Errorf("límites: %d/%d", capped.Limit, capped.Offset)
	}
	for _, bad := range []string{"spam", "TICKET_ASSIGNED", "x' OR 1=1 --", "ticket_assigned,invitation"} {
		if _, err := a.notify.List(ctx, a.acmeCustomer, NotificationQuery{Kind: bad}); fieldsOf(t, err)["kind"] == "" {
			t.Errorf("tipo %q: se esperaba un error de validación: %v", bad, err)
		}
	}
}

func TestSeededDataSendsNoNotifications(t *testing.T) {
	a := newAudited(t)
	a.mail.Clear()
	ctx := context.Background()
	if _, err := a.tickets.ImportTicket(ctx, ImportTicketInput{
		OrganizationID: a.acme.ID, Title: "I", Description: "d", CreatorEmail: "customer@acme.test", AssigneeEmail: "agent@acme.test", Status: models.StatusResolved,
	}); err != nil {
		t.Fatal(err)
	}
	if n := len(a.mail.Sent()); n != 0 {
		t.Errorf("la carga de datos de prueba no envía correo: %d", n)
	}
	if got := a.subjectsOf(t, a.acmeAgent); len(got) != 0 {
		t.Errorf("ni crea notificaciones: %v", got)
	}
}

func TestNotificationLinksUseTheConfiguredBaseURL(t *testing.T) {
	a := newAudited(t)
	a.notify.baseURL = "https://soporte.empresa.example"
	tk := a.ticketFor(t, a.acmeCustomer, "T")
	_, _ = a.tickets.Assign(context.Background(), a.acmeAdmin, tk.ID, a.acmeAgent.ID)
	re := regexp.MustCompile(`https://[^\s]+`)
	for _, m := range a.mail.Sent() {
		if link := re.FindString(m.Body); link != fmt.Sprintf("https://soporte.empresa.example/app/tickets/%d", tk.ID) {
			t.Errorf("enlace: %q", link)
		}
	}
	// Una barra final en la URL base no duplica la barra.
	n := NewNotificationService(a.notify.store, a.users, a.mail, "https://x.example/", nil, nil)
	if n.baseURL != "https://x.example" {
		t.Errorf("baseURL: %q", n.baseURL)
	}
}
