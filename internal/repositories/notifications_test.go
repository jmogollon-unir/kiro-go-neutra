package repositories

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"ticketflow/internal/models"
)

func newNotification(user *int64, email, kind, subject string) *models.Notification {
	return &models.Notification{UserID: user, Email: email, Kind: kind, Subject: subject, Body: "cuerpo de " + subject, Status: models.NotifySent, CreatedAt: t0}
}

func addNotification(t *testing.T, r *NotificationRepository, n *models.Notification) {
	t.Helper()
	if err := r.Create(context.Background(), n); err != nil {
		t.Fatalf("crear %q: %v", n.Subject, err)
	}
}

func subjects(t *testing.T, r *NotificationRepository, user *models.User, kind string, limit, offset int) ([]string, int) {
	t.Helper()
	list, total, err := r.ListForUser(context.Background(), user.ID, user.Email, kind, limit, offset)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(list))
	for i, n := range list {
		out[i] = n.Subject
	}
	return out, total
}

func TestNotificationCreateAndList(t *testing.T) {
	db := newDB(t)
	users := NewUserRepository(db)
	ana := createUser(t, users, "ana@x.test", models.RoleCustomer)
	r := NewNotificationRepository(db, 0)
	ticket := int64(12)
	n := newNotification(&ana.ID, ana.Email, models.NotifyTicketAssign, "Asignado")
	n.TicketID, n.CreatedAt = &ticket, t0.Add(time.Hour)
	addNotification(t, r, n)
	if n.ID == 0 {
		t.Fatal("Create no rellenó el ID")
	}

	list, total, err := r.ListForUser(context.Background(), ana.ID, ana.Email, "", 10, 0)
	if err != nil || total != 1 || len(list) != 1 {
		t.Fatalf("(%d, %d, %v)", len(list), total, err)
	}
	got := list[0]
	if got.ID != n.ID || got.UserID == nil || *got.UserID != ana.ID || got.Email != ana.Email || got.Kind != "ticket_assigned" ||
		got.Subject != "Asignado" || got.Body != "cuerpo de Asignado" || got.TicketID == nil || *got.TicketID != 12 ||
		got.Status != "sent" || !got.CreatedAt.Equal(t0.Add(time.Hour)) {
		t.Errorf("notificación: %+v", got)
	}
}

func TestNotificationsAreIsolatedPerUser(t *testing.T) {
	db := newDB(t)
	users := NewUserRepository(db)
	ana := createUser(t, users, "ana@x.test", models.RoleCustomer)
	luis := createUser(t, users, "luis@x.test", models.RoleCustomer)
	r := NewNotificationRepository(db, 0)

	addNotification(t, r, newNotification(&ana.ID, ana.Email, models.NotifyTicketAssign, "Para Ana 1"))
	addNotification(t, r, newNotification(&luis.ID, luis.Email, models.NotifyTicketAssign, "Para Luis"))
	addNotification(t, r, newNotification(&ana.ID, ana.Email, models.NotifyTicketStatus, "Para Ana 2"))

	if got, total := subjects(t, r, ana, "", 10, 0); total != 2 || !slices.Equal(got, []string{"Para Ana 2", "Para Ana 1"}) {
		t.Errorf("Ana: %v (%d)", got, total)
	}
	if got, total := subjects(t, r, luis, "", 10, 0); total != 1 || !slices.Equal(got, []string{"Para Luis"}) {
		t.Errorf("Luis: %v (%d)", got, total)
	}
	// Un usuario nuevo no hereda nada, ni siquiera con el mismo identificador de otro.
	nobody := createUser(t, users, "nadie@x.test", models.RoleCustomer)
	if got, total := subjects(t, r, nobody, "", 10, 0); total != 0 || len(got) != 0 {
		t.Errorf("sin notificaciones: %v", got)
	}
}

func TestInvitationNotificationReachesTheInvitedEmailOnceTheyHaveAnAccount(t *testing.T) {
	db := newDB(t)
	users := NewUserRepository(db)
	r := NewNotificationRepository(db, 0)
	// La invitación se envió a una dirección sin cuenta: no hay user_id.
	addNotification(t, r, newNotification(nil, "nuevo@x.test", models.NotifyInvitation, "Invitación"))
	addNotification(t, r, newNotification(nil, "otro@x.test", models.NotifyInvitation, "Invitación de otro"))

	nuevo := createUser(t, users, "nuevo@x.test", models.RoleCustomer)
	if got, total := subjects(t, r, nuevo, "", 10, 0); total != 1 || got[0] != "Invitación" {
		t.Errorf("el invitado ve la invitación enviada a su dirección: %v", got)
	}
	// Otro usuario no la ve aunque exista una notificación sin user_id.
	other := createUser(t, users, "tercero@x.test", models.RoleCustomer)
	if _, total := subjects(t, r, other, "", 10, 0); total != 0 {
		t.Error("un tercero no debe ver invitaciones ajenas")
	}
	// La coincidencia por correo no aplica a las notificaciones con destinatario.
	addNotification(t, r, newNotification(&other.ID, "nuevo@x.test", models.NotifyTicketStatus, "Con otro destinatario"))
	if _, total := subjects(t, r, nuevo, "", 10, 0); total != 1 {
		t.Errorf("el correo solo cuenta si no hay destinatario: %d", total)
	}
}

func TestNotificationListFiltersByKindOrdersAndPaginates(t *testing.T) {
	db := newDB(t)
	ana := createUser(t, NewUserRepository(db), "ana@x.test", models.RoleCustomer)
	r := NewNotificationRepository(db, 0)
	kinds := []string{models.NotifyTicketAssign, models.NotifyTicketStatus, models.NotifyTicketAssign, models.NotifyTicketStatus, models.NotifyTicketAssign}
	for i, k := range kinds {
		addNotification(t, r, newNotification(&ana.ID, ana.Email, k, fmt.Sprintf("n%d", i+1)))
	}
	if got, _ := subjects(t, r, ana, "", 10, 0); !slices.Equal(got, []string{"n5", "n4", "n3", "n2", "n1"}) {
		t.Errorf("de la más reciente a la más antigua: %v", got)
	}
	if got, total := subjects(t, r, ana, models.NotifyTicketAssign, 10, 0); total != 3 || !slices.Equal(got, []string{"n5", "n3", "n1"}) {
		t.Errorf("filtro por tipo: %v (%d)", got, total)
	}
	if got, total := subjects(t, r, ana, models.NotifyInvitation, 10, 0); total != 0 || len(got) != 0 {
		t.Errorf("tipo sin notificaciones: %v", got)
	}
	if got, total := subjects(t, r, ana, "", 2, 2); total != 5 || !slices.Equal(got, []string{"n3", "n2"}) {
		t.Errorf("página: %v (%d)", got, total)
	}
	if got, total := subjects(t, r, ana, "", 5, 50); total != 5 || got == nil || len(got) != 0 {
		t.Errorf("fuera de rango: %v (%d)", got, total)
	}
	if got, _ := subjects(t, r, ana, "x' OR 1=1 --", 10, 0); len(got) != 0 {
		t.Errorf("el tipo es un parámetro, no SQL: %v", got)
	}
}

func TestNotificationRetentionKeepsOnlyTheLatest(t *testing.T) {
	db := newDB(t)
	ana := createUser(t, NewUserRepository(db), "ana@x.test", models.RoleCustomer)
	r := NewNotificationRepository(db, 4)
	for i := 1; i <= 10; i++ {
		addNotification(t, r, newNotification(&ana.ID, ana.Email, models.NotifyTicketStatus, fmt.Sprintf("n%d", i)))
	}
	if got, total := subjects(t, r, ana, "", 10, 0); total != 4 || !slices.Equal(got, []string{"n10", "n9", "n8", "n7"}) {
		t.Errorf("deben quedar las cuatro últimas: %v (%d)", got, total)
	}
}

func TestNotificationConstraints(t *testing.T) {
	db := newDB(t)
	r := NewNotificationRepository(db, 0)
	bad := map[string]*models.Notification{
		"tipo desconocido":    newNotification(nil, "a@x.test", "spam", "x"),
		"estado desconocido":  {Email: "a@x.test", Kind: models.NotifyInvitation, Subject: "x", Body: "y", Status: "pending", CreatedAt: t0},
		"usuario inexistente": newNotification(ptr64(9999), "a@x.test", models.NotifyInvitation, "x"),
	}
	for name, n := range bad {
		if err := r.Create(context.Background(), n); err == nil {
			t.Errorf("%s: se esperaba un error", name)
		} else if errors.Is(err, ErrNotFound) {
			t.Errorf("%s: error inesperado %v", name, err)
		}
	}
	var count int
	_ = db.QueryRow(`SELECT COUNT(*) FROM notifications`).Scan(&count)
	if count != 0 {
		t.Errorf("las notificaciones rechazadas no deben guardarse: %d", count)
	}
}
