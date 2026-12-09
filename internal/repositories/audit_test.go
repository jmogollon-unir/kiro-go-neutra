package repositories

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"ticketflow/internal/models"
)

func newEvent(action string, at time.Time, mutate func(*models.AuditEvent)) *models.AuditEvent {
	actor := int64(3)
	e := &models.AuditEvent{
		CreatedAt: at, ActorID: &actor, ActorEmail: "ana@x.test", ActorName: "Ana", Action: action,
		Details: json.RawMessage(`{"k":"v"}`), IP: "10.0.0.1", RequestID: "req-1",
	}
	if mutate != nil {
		mutate(e)
	}
	return e
}

func addEvent(t *testing.T, r *AuditRepository, e *models.AuditEvent) *models.AuditEvent {
	t.Helper()
	if err := r.Create(context.Background(), e); err != nil {
		t.Fatalf("crear %s: %v", e.Action, err)
	}
	return e
}

func auditActions(t *testing.T, r *AuditRepository, f models.AuditFilter) []string {
	t.Helper()
	if f.Limit == 0 {
		f.Limit = 100
	}
	list, _, err := r.List(context.Background(), f)
	if err != nil {
		t.Fatalf("List(%+v): %v", f, err)
	}
	out := make([]string, len(list))
	for i, e := range list {
		out[i] = e.Action
	}
	return out
}

func TestAuditCreateAndRead(t *testing.T) {
	r := NewAuditRepository(newDB(t), 0)
	org, entity := int64(2), int64(77)
	e := addEvent(t, r, newEvent(models.ActionTicketAssign, t0, func(e *models.AuditEvent) {
		e.OrganizationID, e.EntityType, e.EntityID = &org, models.EntityTicket, &entity
	}))
	if e.ID == 0 {
		t.Fatal("Create no rellenó el ID")
	}

	list, total, err := r.List(context.Background(), models.AuditFilter{Limit: 10, Desc: true})
	if err != nil || total != 1 || len(list) != 1 {
		t.Fatalf("(%d, %d, %v)", len(list), total, err)
	}
	got := list[0]
	if got.ID != e.ID || !got.CreatedAt.Equal(t0) || got.ActorID == nil || *got.ActorID != 3 || got.ActorEmail != "ana@x.test" ||
		got.ActorName != "Ana" || got.OrganizationID == nil || *got.OrganizationID != 2 || got.Action != "ticket.assign" ||
		got.EntityType != "ticket" || got.EntityID == nil || *got.EntityID != 77 || got.IP != "10.0.0.1" || got.RequestID != "req-1" {
		t.Errorf("entrada: %+v", got)
	}
	var details map[string]string
	if err := json.Unmarshal(got.Details, &details); err != nil || details["k"] != "v" {
		t.Errorf("datos del cambio: %s (%v)", got.Details, err)
	}
}

func TestAuditCreateAcceptsEventsWithoutActorOrEntity(t *testing.T) {
	r := NewAuditRepository(newDB(t), 0)
	addEvent(t, r, &models.AuditEvent{CreatedAt: t0, Action: models.ActionLogin})
	list, _, _ := r.List(context.Background(), models.AuditFilter{Limit: 10})
	got := list[0]
	if got.ActorID != nil || got.OrganizationID != nil || got.EntityID != nil || got.EntityType != "" || string(got.Details) != "{}" {
		t.Errorf("valores por defecto: %+v (%s)", got, got.Details)
	}
}

func TestAuditEntriesCannotBeModified(t *testing.T) {
	db := newDB(t)
	r := NewAuditRepository(db, 0)
	e := addEvent(t, r, newEvent(models.ActionLogin, t0, nil))

	for _, stmt := range []string{
		`UPDATE audit_events SET action = 'ticket.delete' WHERE id = ?`,
		`UPDATE audit_events SET actor_id = 99, actor_email = 'otro@x.test' WHERE id = ?`,
		`UPDATE audit_events SET details = '{}' WHERE id = ?`,
		`UPDATE audit_events SET created_at = 0 WHERE id = ?`,
	} {
		if _, err := db.Exec(stmt, e.ID); err == nil {
			t.Errorf("%s: la base de datos debe rechazar la modificación", stmt)
		}
	}
	list, _, _ := r.List(context.Background(), models.AuditFilter{Limit: 10})
	if len(list) != 1 || list[0].Action != "auth.login" || list[0].ActorEmail != "ana@x.test" || string(list[0].Details) != `{"k":"v"}` {
		t.Errorf("la entrada debe seguir intacta: %+v", list[0])
	}
}

func TestAuditRetentionKeepsOnlyTheLatestEntries(t *testing.T) {
	db := newDB(t)
	r := NewAuditRepository(db, 5)
	for i := 1; i <= 12; i++ {
		addEvent(t, r, newEvent(models.ActionLogin, t0.Add(time.Duration(i)*time.Minute), func(e *models.AuditEvent) {
			e.Details = json.RawMessage(fmt.Sprintf(`{"n":%d}`, i))
		}))
		var count int
		_ = db.QueryRow(`SELECT COUNT(*) FROM audit_events`).Scan(&count)
		if want := min(i, 5); count != want {
			t.Fatalf("tras %d entradas hay %d, se esperaban %d", i, count, want)
		}
	}
	list, total, _ := r.List(context.Background(), models.AuditFilter{Limit: 10, Desc: true})
	if total != 5 || len(list) != 5 {
		t.Fatalf("(%d, %d)", len(list), total)
	}
	var ns []string
	for _, e := range list {
		ns = append(ns, string(e.Details))
	}
	if !slices.Equal(ns, []string{`{"n":12}`, `{"n":11}`, `{"n":10}`, `{"n":9}`, `{"n":8}`}) {
		t.Errorf("deben quedar las cinco últimas: %v", ns)
	}

	// Sin límite no se borra nada.
	free := NewAuditRepository(newDB(t), 0)
	for range 30 {
		addEvent(t, free, newEvent(models.ActionLogin, t0, nil))
	}
	if _, total, _ := free.List(context.Background(), models.AuditFilter{Limit: 1}); total != 30 {
		t.Errorf("sin límite: %d", total)
	}
}

func TestAuditListFilters(t *testing.T) {
	r := NewAuditRepository(newDB(t), 0)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	one, two, three := int64(1), int64(2), int64(3)
	ticket7, ticket8 := int64(7), int64(8)
	with := func(f func(*models.AuditEvent)) func(*models.AuditEvent) { return f }

	addEvent(t, r, newEvent(models.ActionLogin, at(0), with(func(e *models.AuditEvent) { e.ActorID, e.OrganizationID = &one, &one })))
	addEvent(t, r, newEvent(models.ActionTicketCreate, at(1), with(func(e *models.AuditEvent) {
		e.ActorID, e.OrganizationID, e.EntityType, e.EntityID = &two, &one, "ticket", &ticket7
	})))
	addEvent(t, r, newEvent(models.ActionTicketAssign, at(2), with(func(e *models.AuditEvent) {
		e.ActorID, e.OrganizationID, e.EntityType, e.EntityID = &two, &one, "ticket", &ticket7
	})))
	addEvent(t, r, newEvent(models.ActionTicketDelete, at(3), with(func(e *models.AuditEvent) {
		e.ActorID, e.OrganizationID, e.EntityType, e.EntityID = &three, &two, "ticket", &ticket8
	})))
	addEvent(t, r, newEvent(models.ActionUserRoleChange, at(4), with(func(e *models.AuditEvent) {
		e.ActorID, e.OrganizationID, e.EntityType, e.EntityID = &three, &two, "user", &one
	})))
	addEvent(t, r, newEvent(models.ActionLogout, at(5), with(func(e *models.AuditEvent) { e.ActorID, e.OrganizationID = &one, nil })))

	cases := []struct {
		name string
		f    models.AuditFilter
		want []string
	}{
		{"sin filtros", models.AuditFilter{}, []string{"auth.login", "ticket.create", "ticket.assign", "ticket.delete", "user.role_change", "auth.logout"}},
		{"organización 1", models.AuditFilter{OrganizationID: &one}, []string{"auth.login", "ticket.create", "ticket.assign"}},
		{"organización 2", models.AuditFilter{OrganizationID: &two}, []string{"ticket.delete", "user.role_change"}},
		{"usuario", models.AuditFilter{ActorID: &two}, []string{"ticket.create", "ticket.assign"}},
		{"acción exacta", models.AuditFilter{Action: "ticket.assign"}, []string{"ticket.assign"}},
		{"categoría", models.AuditFilter{ActionPrefix: "ticket."}, []string{"ticket.create", "ticket.assign", "ticket.delete"}},
		{"categoría y organización", models.AuditFilter{ActionPrefix: "ticket.", OrganizationID: &one}, []string{"ticket.create", "ticket.assign"}},
		{"tipo de entidad", models.AuditFilter{EntityType: "user"}, []string{"user.role_change"}},
		{"entidad concreta", models.AuditFilter{EntityType: "ticket", EntityID: &ticket7}, []string{"ticket.create", "ticket.assign"}},
		{"desde (inclusivo)", models.AuditFilter{From: ptrTime(at(3))}, []string{"ticket.delete", "user.role_change", "auth.logout"}},
		{"hasta (inclusivo)", models.AuditFilter{To: ptrTime(at(1))}, []string{"auth.login", "ticket.create"}},
		{"rango", models.AuditFilter{From: ptrTime(at(1)), To: ptrTime(at(3))}, []string{"ticket.create", "ticket.assign", "ticket.delete"}},
		{"combinados", models.AuditFilter{ActorID: &three, ActionPrefix: "ticket.", From: ptrTime(at(0))}, []string{"ticket.delete"}},
		{"sin coincidencias", models.AuditFilter{Action: "export.tickets"}, nil},
		{"organización sin entradas", models.AuditFilter{OrganizationID: ptr64(99)}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := auditActions(t, r, c.f)
			if !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
			f := c.f
			f.Limit = 1
			if _, total, err := r.List(context.Background(), f); err != nil || total != len(c.want) {
				t.Errorf("total = %d (%v), want %d", total, err, len(c.want))
			}
		})
	}

	// Orden y paginación.
	desc := auditActions(t, r, models.AuditFilter{Desc: true})
	if desc[0] != "auth.logout" || desc[5] != "auth.login" {
		t.Errorf("orden descendente: %v", desc)
	}
	page, total, _ := r.List(context.Background(), models.AuditFilter{Desc: true, Limit: 2, Offset: 2})
	if total != 6 || len(page) != 2 || page[0].Action != "ticket.delete" || page[1].Action != "ticket.assign" {
		t.Errorf("página: %d, %v", total, page)
	}
	if empty, total, err := r.List(context.Background(), models.AuditFilter{Limit: 5, Offset: 50}); err != nil || total != 6 || empty == nil || len(empty) != 0 {
		t.Errorf("fuera de rango: (%v, %d, %v)", empty, total, err)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }
func ptr64(v int64) *int64           { return &v }

func TestAuditActionPrefixTreatsWildcardsLiterally(t *testing.T) {
	r := NewAuditRepository(newDB(t), 0)
	addEvent(t, r, newEvent("ticket.create", t0, nil))
	addEvent(t, r, newEvent("tickeXcreate", t0, nil)) // «_» sería un comodín de un carácter
	for _, prefix := range []string{"%", "tick_t.", "ticket._", `ticket\`, "%.", "_"} {
		if got := auditActions(t, r, models.AuditFilter{ActionPrefix: prefix}); len(got) != 0 {
			t.Errorf("el prefijo %q debe buscarse literalmente, devolvió %v", prefix, got)
		}
	}
	if got := auditActions(t, r, models.AuditFilter{ActionPrefix: "ticket."}); !slices.Equal(got, []string{"ticket.create"}) {
		t.Errorf("prefijo normal: %v", got)
	}
}

func TestAuditFiltersCannotInjectSQL(t *testing.T) {
	db := newDB(t)
	r := NewAuditRepository(db, 0)
	addEvent(t, r, newEvent(models.ActionLogin, t0, nil))
	for _, evil := range []string{`' OR 1=1 --`, `x'; DROP TABLE audit_events; --`, `" OR ""="`} {
		for name, f := range map[string]models.AuditFilter{
			"acción": {Action: evil}, "prefijo": {ActionPrefix: evil}, "entidad": {EntityType: evil},
		} {
			if got := auditActions(t, r, f); len(got) != 0 {
				t.Errorf("%s %q devolvió %v", name, evil, got)
			}
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_events`).Scan(&n); err != nil || n != 1 {
		t.Errorf("la tabla debe seguir intacta: n=%d err=%v", n, err)
	}
}

func TestAuditEntriesKeepWhoDidItEvenIfTheAccountChanges(t *testing.T) {
	db := newDB(t)
	users := NewUserRepository(db)
	u := createUser(t, users, "ana@x.test", models.RoleCustomer)
	r := NewAuditRepository(db, 0)
	addEvent(t, r, newEvent(models.ActionLogin, t0, func(e *models.AuditEvent) { e.ActorID, e.ActorEmail, e.ActorName = &u.ID, u.Email, "Ana Original" }))

	if _, err := db.Exec(`UPDATE users SET name = 'Ana Renombrada', active = 0 WHERE id = ?`, u.ID); err != nil {
		t.Fatal(err)
	}
	list, _, _ := r.List(context.Background(), models.AuditFilter{Limit: 5})
	if list[0].ActorName != "Ana Original" || list[0].ActorEmail != "ana@x.test" {
		t.Errorf("la entrada conserva el nombre de entonces: %+v", list[0])
	}
}
