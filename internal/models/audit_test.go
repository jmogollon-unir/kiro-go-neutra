package models

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAuditActionsAreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, a := range AuditActions {
		if seen[a.Code] {
			t.Errorf("acción repetida: %s", a.Code)
		}
		seen[a.Code] = true
		cat, name, ok := strings.Cut(a.Code, ".")
		if !ok || name == "" || !IsAuditCategory(cat) {
			t.Errorf("%q debe tener la forma categoría.acción con una categoría conocida", a.Code)
		}
		if a.Label == "" || a.Label == a.Code {
			t.Errorf("%q necesita un nombre para el panel", a.Code)
		}
		if !IsAuditAction(a.Code) || AuditActionLabel(a.Code) != a.Label {
			t.Errorf("%q: IsAuditAction/AuditActionLabel inconsistentes", a.Code)
		}
	}
	// Todas las categorías tienen al menos una acción.
	for _, c := range AuditCategories {
		found := false
		for _, a := range AuditActions {
			found = found || strings.HasPrefix(a.Code, c.Code+".")
		}
		if !found {
			t.Errorf("la categoría %q no tiene acciones", c.Code)
		}
	}
}

func TestAuditLookups(t *testing.T) {
	for _, code := range []string{"", "ticket", "ticket.", "ticket.explode", "TICKET.CREATE", "ticket.*", "x.create", "ticket.create "} {
		if IsAuditAction(code) {
			t.Errorf("IsAuditAction(%q) debe ser falso", code)
		}
	}
	for _, c := range []string{"", "tickets", "TICKET", "ticket.", "*"} {
		if IsAuditCategory(c) {
			t.Errorf("IsAuditCategory(%q) debe ser falso", c)
		}
	}
	if got := AuditActionLabel("no.existe"); got != "no.existe" {
		t.Errorf("una acción desconocida se muestra con su código: %q", got)
	}
	e := &AuditEvent{Action: ActionTicketAssign}
	if e.ActionLabel() != "Ticket asignado" || e.Category() != "ticket" {
		t.Errorf("ActionLabel=%q Category=%q", e.ActionLabel(), e.Category())
	}
	if (&AuditEvent{Action: "sinpunto"}).Category() != "sinpunto" {
		t.Error("sin punto, la categoría es la acción entera")
	}
}

func TestAuditEventJSON(t *testing.T) {
	actor, entity := int64(3), int64(9)
	raw, err := json.Marshal(AuditEvent{
		ID: 1, CreatedAt: time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC), ActorID: &actor, ActorEmail: "a@x.test", ActorName: "Ana",
		Action: ActionTicketStatus, EntityType: EntityTicket, EntityID: &entity, Details: json.RawMessage(`{"from":"open","to":"closed"}`),
		IP: "10.0.0.1", RequestID: "abc",
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(raw, &got)
	if got["created_at"] != "2025-03-01T10:00:00Z" || got["actor_id"] != float64(3) || got["entity_id"] != float64(9) ||
		got["organization_id"] != nil || got["action"] != "ticket.status_change" || got["ip"] != "10.0.0.1" || got["request_id"] != "abc" {
		t.Errorf("JSON: %s", raw)
	}
	// Los datos del cambio se incrustan como objeto, no como texto escapado.
	if d, ok := got["details"].(map[string]any); !ok || d["to"] != "closed" {
		t.Errorf("details debe ser un objeto: %v", got["details"])
	}
}

func TestNotificationJSONHidesRecipientData(t *testing.T) {
	user, ticket := int64(5), int64(7)
	raw, _ := json.Marshal(Notification{
		ID: 1, UserID: &user, Email: "secreto@x.test", Kind: NotifyTicketAssign, Subject: "Asunto", Body: "Cuerpo",
		TicketID: &ticket, Status: NotifySent, CreatedAt: time.Unix(0, 0).UTC(),
	})
	if strings.Contains(string(raw), "secreto@x.test") || strings.Contains(string(raw), "user_id") || strings.Contains(string(raw), "email") {
		t.Errorf("la notificación no debe exponer destinatario: %s", raw)
	}
	for _, want := range []string{`"kind":"ticket_assigned"`, `"ticket_id":7`, `"status":"sent"`, `"subject":"Asunto"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("falta %s en %s", want, raw)
		}
	}
	if len(NotificationKinds) != 3 {
		t.Errorf("tipos de notificación: %v", NotificationKinds)
	}
}
