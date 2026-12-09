package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ticketflow/internal/mailer"
)

// ---------- Utilidades ----------

// auditList consulta /api/v1/audit y devuelve las entradas de la página y el total.
func (a *testApp) auditList(token, query string) ([]m, int) {
	a.t.Helper()
	status, raw := a.api("GET", "/api/v1/audit?"+query, token, nil)
	if status != http.StatusOK {
		a.t.Fatalf("GET /audit?%s: estado %d: %s", query, status, raw)
	}
	body := decode(a.t, raw)
	items := []m{}
	for _, it := range body["items"].([]any) {
		items = append(items, it.(m))
	}
	return items, int(body["total"].(float64))
}

func actionsOf(items []m) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it["action"].(string))
	}
	return out
}

func details(ev m) m {
	d, _ := ev["details"].(m)
	if d == nil {
		return m{}
	}
	return d
}

func num(v any) int {
	f, _ := v.(float64)
	return int(f)
}

// notifications lista las notificaciones del usuario del token.
func (a *testApp) notifications(token, query string) []m {
	a.t.Helper()
	status, raw := a.api("GET", "/api/v1/notifications?"+query, token, nil)
	if status != http.StatusOK {
		a.t.Fatalf("GET /notifications?%s: estado %d: %s", query, status, raw)
	}
	items := []m{}
	for _, it := range decode(a.t, raw)["items"].([]any) {
		items = append(items, it.(m))
	}
	return items
}

// apiWith es como api pero permite enviar cabeceras propias y devuelve la respuesta.
func (a *testApp) apiWith(method, path, token string, body any, headers map[string]string) (*http.Response, []byte) {
	a.t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rdr = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, a.srv.URL+path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

// flakyMailer falla cuando se le indica, para probar el comportamiento ante un envío fallido.
type flakyMailer struct {
	*mailer.MemoryMailer
	fail atomic.Bool
}

func (f *flakyMailer) Send(ctx context.Context, msg mailer.Message) error {
	if f.fail.Load() {
		return errors.New("smtp caído: conexión rechazada")
	}
	return f.MemoryMailer.Send(ctx, msg)
}

// ---------- Inicio y cierre de sesión ----------

func TestAuditRecordsLoginAndLogout(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.token(global)
	cust := a.token(acmeCustomer)
	if status, _ := a.api("POST", "/api/v1/auth/logout", cust, nil); status != http.StatusNoContent {
		t.Fatalf("logout: %d", status)
	}
	custID := a.userID(a.token(acmeAdmin), acmeID, acmeCustomer.email)
	items, total := a.auditList(admin, fmt.Sprintf("user_id=%d&dir=asc", custID))
	if total != 2 || !slices.Equal(actionsOf(items), []string{"auth.login", "auth.logout"}) {
		t.Fatalf("entradas del cliente: %v (total %d)", actionsOf(items), total)
	}
	for _, ev := range items {
		if num(ev["actor_id"]) != custID || ev["actor_email"] != acmeCustomer.email || ev["actor_name"] != "Carlos Cliente" ||
			num(ev["organization_id"]) != acmeID || ev["ip"] != "127.0.0.1" || len(ev["request_id"].(string)) != 16 {
			t.Errorf("entrada incompleta: %v", ev)
		}
		at, err := time.Parse(time.RFC3339, ev["created_at"].(string))
		if err != nil || time.Since(at) > time.Minute || time.Until(at) > time.Minute {
			t.Errorf("created_at = %v (%v)", ev["created_at"], err)
		}
	}
	// El token cerrado ya no sirve y no genera más entradas.
	a.api("GET", "/api/v1/auth/me", cust, nil)
	if _, total = a.auditList(admin, fmt.Sprintf("user_id=%d", custID)); total != 2 {
		t.Errorf("total tras usar un token cerrado: %d", total)
	}
}

func TestAuditDoesNotRecordFailedLogins(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.token(global)
	_, before := a.auditList(admin, "")
	for i := 0; i < 5; i++ {
		a.api("POST", "/api/v1/auth/login", "", m{"email": acmeCustomer.email, "password": "incorrecta-" + fmt.Sprint(i)})
		a.api("POST", "/api/v1/auth/login", "", m{"email": "intruso@example.com", "password": "da-igual-1234"})
	}
	if _, after := a.auditList(admin, ""); after != before {
		t.Errorf("los inicios fallidos no se auditan (un atacante llenaría el registro): %d → %d", before, after)
	}
	// Se registran en el log, sin el correo escrito.
	out := a.logs.String()
	if strings.Count(out, "inicio de sesión fallido") != 10 {
		t.Errorf("faltan avisos en el log:\n%s", out)
	}
	if strings.Contains(out, "intruso@example.com") || strings.Contains(out, "da-igual-1234") || strings.Contains(out, "incorrecta-") {
		t.Errorf("el log contiene datos escritos por el usuario:\n%s", out)
	}
}

// ---------- Quién puede consultar ----------

func TestAuditAccessByRole(t *testing.T) {
	a := newTestApp(t, testConfig())
	for _, c := range []cred{global, acmeAdmin} {
		if status, raw := a.api("GET", "/api/v1/audit", a.token(c), nil); status != http.StatusOK {
			t.Errorf("%s: estado %d: %s", c.email, status, raw)
		}
	}
	for _, c := range []cred{acmeAgent, acmeCustomer, globexAgent, globexCustomer} {
		status, raw := a.api("GET", "/api/v1/audit", a.token(c), nil)
		expect(t, c.email, status, raw, http.StatusForbidden, "forbidden")
	}
	status, raw := a.api("GET", "/api/v1/audit", "", nil)
	expect(t, "sin token", status, raw, http.StatusUnauthorized, "missing_token")
	status, raw = a.api("GET", "/api/v1/audit", "token-inventado", nil)
	expect(t, "token inválido", status, raw, http.StatusUnauthorized, "invalid_token")
}

func TestAuditOrganizationAdminSeesOnlyItsOrganization(t *testing.T) {
	a := newTestApp(t, testConfig())
	// Actividad en las dos organizaciones y del administrador global (sin organización).
	g, ga, aa := a.token(global), a.token(globexAgent), a.token(acmeAgent)
	a.api("PUT", a.tpath(1, "/status"), aa, m{"status": "in_progress"})
	a.api("PUT", a.tpath(9, "/status"), ga, m{"status": "in_progress"})
	acme := a.token(acmeAdmin)
	globalID := num(decode(t, mustGet(a, "/api/v1/auth/me", g))["id"])
	globexAgentID := a.userID(g, globexID, globexAgent.email)

	all, totalAll := a.auditList(g, "limit=100")
	mine, totalMine := a.auditList(acme, "limit=100")
	if totalMine == 0 || totalMine >= totalAll {
		t.Fatalf("el administrador de organización debe ver solo una parte: %d de %d", totalMine, totalAll)
	}
	for _, ev := range mine {
		if ev["organization_id"] == nil || num(ev["organization_id"]) != acmeID {
			t.Errorf("entrada de otra organización: %v", ev)
		}
	}
	seenOrgs := map[int]bool{}
	for _, ev := range all {
		if ev["organization_id"] != nil {
			seenOrgs[num(ev["organization_id"])] = true
		}
	}
	if !seenOrgs[acmeID] || !seenOrgs[globexID] {
		t.Errorf("el administrador global debe ver ambas organizaciones: %v", seenOrgs)
	}
	// Ni las entradas del administrador global ni las de Globex son visibles por filtro.
	if _, n := a.auditList(acme, fmt.Sprintf("user_id=%d", globalID)); n != 0 {
		t.Errorf("las entradas del administrador global no deben verse: %d", n)
	}
	if _, n := a.auditList(acme, fmt.Sprintf("user_id=%d", globexAgentID)); n != 0 {
		t.Errorf("las entradas de Globex no deben verse: %d", n)
	}
	if _, n := a.auditList(acme, "entity_type=ticket&entity_id=9"); n != 0 {
		t.Errorf("el ticket 9 es de Globex: %d", n)
	}
	// Pedir otra organización es como pedir algo que no existe.
	status, raw := a.api("GET", fmt.Sprintf("/api/v1/audit?organization_id=%d", globexID), acme, nil)
	expect(t, "organización ajena", status, raw, http.StatusNotFound, "not_found")
	if _, n := a.auditList(acme, fmt.Sprintf("organization_id=%d", acmeID)); n != totalMine {
		t.Errorf("filtrar por la propia organización: %d, se esperaban %d", n, totalMine)
	}
	// El administrador global puede acotar por organización.
	items, _ := a.auditList(g, fmt.Sprintf("organization_id=%d&limit=100", globexID))
	if len(items) == 0 {
		t.Fatal("el administrador global debe ver la actividad de Globex")
	}
	for _, ev := range items {
		if num(ev["organization_id"]) != globexID {
			t.Errorf("entrada fuera de Globex: %v", ev)
		}
	}
}

func mustGet(a *testApp, path, token string) []byte {
	a.t.Helper()
	status, raw := a.api("GET", path, token, nil)
	if status != http.StatusOK {
		a.t.Fatalf("GET %s: %d %s", path, status, raw)
	}
	return raw
}

func TestAuditLosesAccessWhenTheAdminIsDeactivated(t *testing.T) {
	a := newTestApp(t, testConfig())
	g, acme := a.token(global), a.token(acmeAdmin)
	adminID := a.userID(g, acmeID, acmeAdmin.email)
	if status, raw := a.api("POST", a.orgPath(acmeID, fmt.Sprintf("/users/%d/deactivate", adminID)), g, nil); status != http.StatusOK {
		t.Fatalf("desactivar: %d %s", status, raw)
	}
	if status, _ := a.api("GET", "/api/v1/audit", acme, nil); status != http.StatusUnauthorized && status != http.StatusForbidden {
		t.Errorf("un administrador desactivado no debe consultar la auditoría: estado %d", status)
	}
}

// ---------- Tickets ----------

func TestAuditRecordsTicketLifecycle(t *testing.T) {
	a := newTestApp(t, testConfig())
	cust, agent, admin := a.token(acmeCustomer), a.token(acmeAgent), a.token(acmeAdmin)
	custID, agentID, adminID := a.userID(admin, acmeID, acmeCustomer.email), a.userID(admin, acmeID, acmeAgent.email), a.userID(admin, acmeID, acmeAdmin.email)

	status, raw := a.api("POST", "/api/v1/tickets", cust, m{"title": "Monitor parpadea", "description": "Parpadea cada pocos segundos.", "priority": "high", "category": "Hardware", "tags": []string{"monitor"}})
	if status != http.StatusCreated {
		t.Fatalf("crear: %d %s", status, raw)
	}
	id := num(decode(t, raw)["id"])
	steps := []struct {
		method, path, tok string
		body              any
	}{
		{"PUT", a.tpath(id, "/status"), agent, m{"status": "in_progress"}},
		{"PUT", a.tpath(id, "/assignee"), agent, m{"assignee_id": agentID}},
		{"PATCH", a.tpath(id, ""), admin, m{"title": "Monitor parpadea (cambiado)", "priority": "urgent"}},
		{"DELETE", a.tpath(id, "/assignee"), agent, nil},
		{"DELETE", a.tpath(id, ""), admin, nil},
	}
	for _, s := range steps {
		if status, raw = a.api(s.method, s.path, s.tok, s.body); status >= 300 {
			t.Fatalf("%s %s: %d %s", s.method, s.path, status, raw)
		}
	}
	items, total := a.auditList(a.token(global), fmt.Sprintf("entity_type=ticket&entity_id=%d&dir=asc", id))
	want := []string{"ticket.create", "ticket.status_change", "ticket.assign", "ticket.update", "ticket.unassign", "ticket.delete"}
	if total != len(want) || !slices.Equal(actionsOf(items), want) {
		t.Fatalf("acciones: %v (total %d)", actionsOf(items), total)
	}
	actors := []int{custID, agentID, agentID, adminID, agentID, adminID}
	for i, ev := range items {
		if num(ev["actor_id"]) != actors[i] || num(ev["entity_id"]) != id || ev["entity_type"] != "ticket" || num(ev["organization_id"]) != acmeID {
			t.Errorf("%s: actor/entidad incorrectos: %v", want[i], ev)
		}
	}
	d := details(items[0])
	if d["title"] != "Monitor parpadea" || d["priority"] != "high" || d["category"] != "Hardware" || fmt.Sprint(d["tags"]) != "[monitor]" {
		t.Errorf("detalles de la creación: %v", d)
	}
	if d = details(items[1]); d["from"] != "open" || d["to"] != "in_progress" {
		t.Errorf("detalles del cambio de estado: %v", d)
	}
	if d = details(items[2]); d["from"] != nil || num(d["to"]) != agentID || d["to_name"] != "Alicia Agente de Soporte" {
		t.Errorf("detalles de la asignación: %v", d)
	}
	changes, _ := details(items[3])["changes"].(m)
	if title, _ := changes["title"].(m); title["from"] != "Monitor parpadea" || title["to"] != "Monitor parpadea (cambiado)" {
		t.Errorf("cambio de título: %v", changes)
	}
	if prio, _ := changes["priority"].(m); prio["from"] != "high" || prio["to"] != "urgent" {
		t.Errorf("cambio de prioridad: %v", changes)
	}
	if len(changes) != 2 {
		t.Errorf("solo debe constar lo que cambió: %v", changes)
	}
	if d = details(items[4]); num(d["from"]) != agentID || d["from_name"] != "Alicia Agente de Soporte" {
		t.Errorf("detalles de la retirada: %v", d)
	}
	if d = details(items[5]); d["title"] != "Monitor parpadea (cambiado)" || d["status"] != "in_progress" || d["priority"] != "urgent" || num(d["creator_id"]) != custID {
		t.Errorf("detalles del borrado: %v", d)
	}
}

func TestAuditSkipsNoOpsAndRejectedActions(t *testing.T) {
	a := newTestApp(t, testConfig())
	g, cust, agent := a.token(global), a.token(acmeCustomer), a.token(acmeAgent)
	agentID := a.userID(g, acmeID, acmeAgent.email)
	count := func() int { _, n := a.auditList(g, "entity_type=ticket&entity_id=1"); return n }
	if n := count(); n != 0 {
		t.Fatalf("los tickets de los fixtures no tienen historial: %d", n)
	}
	do := func(what string, want int, method, path, tok string, body any) {
		t.Helper()
		before := count()
		status, raw := a.api(method, path, tok, body)
		if status >= 300 {
			t.Fatalf("%s: %d %s", what, status, raw)
		}
		if got := count() - before; got != want {
			t.Errorf("%s: %d entradas nuevas, se esperaban %d", what, got, want)
		}
	}
	do("mismo estado", 0, "PUT", a.tpath(1, "/status"), agent, m{"status": "open"})
	do("otro estado", 1, "PUT", a.tpath(1, "/status"), agent, m{"status": "on_hold"})
	do("asignar", 1, "PUT", a.tpath(1, "/assignee"), agent, m{"assignee_id": agentID})
	do("asignar al mismo agente", 0, "PUT", a.tpath(1, "/assignee"), agent, m{"assignee_id": agentID})
	do("modificar sin cambios", 0, "PATCH", a.tpath(1, ""), agent, m{"title": "No puedo conectarme a la VPN", "priority": "high"})
	do("modificar descripción", 1, "PATCH", a.tpath(1, ""), agent, m{"description": "Texto nuevo y distinto para la descripción."})
	do("quitar al agente", 1, "DELETE", a.tpath(1, "/assignee"), agent, nil)
	do("quitar sin agente", 0, "DELETE", a.tpath(1, "/assignee"), agent, nil)

	// La descripción no se copia en la auditoría, solo consta que cambió.
	items, _ := a.auditList(g, "entity_type=ticket&entity_id=1&action=ticket.update")
	if c := details(items[0])["changes"].(m); c["description"].(m)["changed"] != true || strings.Contains(fmt.Sprint(items[0]), "Texto nuevo") {
		t.Errorf("la descripción no debe guardarse: %v", items[0])
	}

	// Las acciones rechazadas no dejan rastro.
	_, before := a.auditList(g, "")
	rejected := []struct {
		what, method, path, tok string
		body                    any
	}{
		{"cliente asigna", "PUT", a.tpath(1, "/assignee"), cust, m{"assignee_id": agentID}},
		{"cliente cambia a en curso", "PUT", a.tpath(1, "/status"), cust, m{"status": "in_progress"}},
		{"cliente en ticket ajeno", "PUT", a.tpath(3, "/status"), cust, m{"status": "closed"}},
		{"estado inválido", "PUT", a.tpath(1, "/status"), agent, m{"status": "hecho"}},
		{"agente borra", "DELETE", a.tpath(1, ""), agent, nil},
		{"agente de otra organización", "PUT", a.tpath(1, "/status"), a.token(globexAgent), m{"status": "closed"}},
		{"ticket inexistente", "DELETE", a.tpath(999, ""), g, nil},
		{"crear sin título", "POST", "/api/v1/tickets", cust, m{"title": "", "description": "x"}},
	}
	// Los inicios de sesión de las llamadas anteriores ya constan; se compara tras ellos.
	_, before = a.auditList(g, "")
	for _, r := range rejected {
		if status, _ := a.api(r.method, r.path, r.tok, r.body); status < 400 {
			t.Errorf("%s: se esperaba un error, estado %d", r.what, status)
		}
	}
	if _, after := a.auditList(g, ""); after != before {
		t.Errorf("las acciones rechazadas dejaron %d entradas", after-before)
	}
}

func TestAuditAssigningYourselfToYourOwnTicketSendsNoMail(t *testing.T) {
	a := newTestApp(t, testConfig())
	agent := a.token(acmeAgent)
	agentID := a.userID(a.token(global), acmeID, acmeAgent.email)
	// El ticket 7 lo creó el agente y no tiene agente asignado.
	if status, raw := a.api("PUT", a.tpath(7, "/assignee"), agent, m{"assignee_id": agentID}); status != http.StatusOK {
		t.Fatalf("asignar: %d %s", status, raw)
	}
	if n := len(a.mail.Sent()); n != 0 {
		t.Errorf("el creador, el agente y quien lo hace son la misma persona: %d correos", n)
	}
	if items, _ := a.auditList(a.token(global), "action=ticket.assign"); len(items) != 1 {
		t.Errorf("la asignación sí se audita: %v", items)
	}
	if n := len(a.notifications(agent, "")); n != 0 {
		t.Errorf("notificaciones: %d", n)
	}
}

// ---------- Usuarios, organizaciones e invitaciones ----------

func TestAuditRecordsUserOrganizationAndInvitationChanges(t *testing.T) {
	a := newTestApp(t, testConfig())
	g, admin := a.token(global), a.token(acmeAdmin)
	agentID := a.userID(admin, acmeID, acmeAgent.email)
	userPath := func(rest string) string { return a.orgPath(acmeID, fmt.Sprintf("/users/%d%s", agentID, rest)) }
	must := func(what string, status int, raw []byte, want int) {
		t.Helper()
		if status != want {
			t.Fatalf("%s: estado %d (%s), se esperaba %d", what, status, raw, want)
		}
	}
	status, raw := a.api("PUT", userPath("/role"), admin, m{"role": "customer"})
	must("cambiar rol", status, raw, 200)
	status, raw = a.api("PUT", userPath("/role"), admin, m{"role": "customer"})
	must("mismo rol", status, raw, 200)
	status, raw = a.api("POST", userPath("/deactivate"), admin, nil)
	must("desactivar", status, raw, 200)
	status, raw = a.api("POST", userPath("/reactivate"), admin, nil)
	must("reactivar", status, raw, 200)
	status, raw = a.api("POST", a.orgPath(acmeID, "/invitations"), admin, m{"email": "nueva@example.com", "role": "agent"})
	must("invitar", status, raw, 201)
	invitationID := num(decode(t, raw)["id"])
	status, raw = a.api("POST", "/api/v1/invitations/accept", "", m{"token": a.inviteToken("nueva@example.com"), "name": "Nora Nueva", "password": "clave-de-nora-1"})
	must("aceptar", status, raw, 201)
	newID := num(decode(t, raw)["id"])

	items, total := a.auditList(admin, "action=user.*&dir=asc")
	want := []string{"user.role_change", "user.deactivate", "user.reactivate", "user.invite", "user.invitation_accepted"}
	if total != len(want) || !slices.Equal(actionsOf(items), want) {
		t.Fatalf("acciones de usuarios: %v", actionsOf(items))
	}
	for _, ev := range items {
		if num(ev["organization_id"]) != acmeID {
			t.Errorf("organización: %v", ev)
		}
	}
	// Con el mismo rol no hubo una segunda entrada, y la primera guarda de qué a qué se cambió.
	if d := details(items[0]); d["from"] != "agent" || d["to"] != "customer" || d["email"] != acmeAgent.email || items[0]["entity_type"] != "user" || num(items[0]["entity_id"]) != agentID {
		t.Errorf("cambio de rol: %v", items[0])
	}
	if d := details(items[1]); d["email"] != acmeAgent.email || items[1]["entity_type"] != "user" {
		t.Errorf("desactivar: %v", items[1])
	}
	if d := details(items[3]); d["email"] != "nueva@example.com" || d["role"] != "agent" || d["mail_sent"] != true || items[3]["entity_type"] != "invitation" || num(items[3]["entity_id"]) != invitationID {
		t.Errorf("invitar: %v", items[3])
	}
	if items[4]["entity_type"] != "user" || num(items[4]["entity_id"]) != newID || num(items[4]["actor_id"]) != newID || details(items[4])["role"] != "agent" {
		t.Errorf("aceptar: %v", items[4])
	}
	// Ni el token ni la contraseña constan.
	if s := fmt.Sprint(items); strings.Contains(s, a.inviteToken("nueva@example.com")) || strings.Contains(s, "clave-de-nora-1") {
		t.Errorf("la auditoría contiene secretos: %s", s)
	}

	// Organizaciones: solo las ve el administrador global (el de organización no tiene acceso a las de otras).
	status, raw = a.api("POST", "/api/v1/organizations", g, m{"name": "Initech"})
	must("crear organización", status, raw, 201)
	orgID := num(decode(t, raw)["id"])
	status, raw = a.api("POST", a.orgPath(orgID, "/deactivate"), g, nil)
	must("desactivar organización", status, raw, 200)
	a.api("POST", a.orgPath(orgID, "/deactivate"), g, nil) // ya inactiva: no vuelve a constar
	items, _ = a.auditList(g, "action=org.*&dir=asc")
	if !slices.Equal(actionsOf(items), []string{"org.create", "org.deactivate"}) {
		t.Fatalf("acciones de organizaciones: %v", actionsOf(items))
	}
	if d := details(items[0]); d["name"] != "Initech" || items[0]["entity_type"] != "organization" || num(items[0]["entity_id"]) != orgID || num(items[0]["organization_id"]) != orgID {
		t.Errorf("crear organización: %v", items[0])
	}
	if got, _ := a.auditList(admin, "action=org.*"); len(got) != 0 {
		t.Errorf("el administrador de Acme no ve las altas de otras organizaciones: %v", got)
	}
}

func TestAuditRecordsPasswordResetAndRegistration(t *testing.T) {
	a := newTestApp(t, testConfig())
	g := a.token(global)
	if status, raw := a.api("POST", "/api/v1/auth/register", "", m{"email": "nuria@example.com", "name": "Nuria", "password": "una-clave-larga"}); status != http.StatusCreated {
		t.Fatalf("registro: %d %s", status, raw)
	}
	a.api("POST", "/api/v1/auth/password/forgot", "", m{"email": acmeCustomer.email})
	code := a.lastCode(acmeCustomer.email)
	if status, raw := a.api("POST", "/api/v1/auth/password/reset", "", m{"email": acmeCustomer.email, "code": code, "new_password": "clave-nueva-123"}); status != http.StatusNoContent {
		t.Fatalf("reset: %d %s", status, raw)
	}
	items, _ := a.auditList(g, "action=auth.*&dir=asc&limit=100")
	got := actionsOf(items)
	if !slices.Contains(got, "auth.register") || !slices.Contains(got, "auth.password_reset") {
		t.Fatalf("acciones: %v", got)
	}
	for _, ev := range items {
		if ev["action"] == "auth.password_reset" && (ev["actor_email"] != acmeCustomer.email || details(ev)["sessions_revoked"] != true) {
			t.Errorf("restablecer contraseña: %v", ev)
		}
		if ev["action"] == "auth.register" && (ev["actor_email"] != "nuria@example.com" || ev["organization_id"] != nil) {
			t.Errorf("registro: %v", ev)
		}
	}
	// Pedir el código no se audita (se puede pedir sin sesión y para cualquier correo), y el código no consta.
	if strings.Contains(fmt.Sprint(items), code) {
		t.Error("el código de recuperación no debe constar")
	}
}

// ---------- Exportaciones ----------

func TestAuditRecordsExports(t *testing.T) {
	a := newTestApp(t, testConfig())
	agent, g := a.token(acmeAgent), a.token(global)
	resp, body := a.raw("/api/v1/tickets/export?format=csv&status=open&filename=nombre-privado", agent)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("exportar: %d", resp.StatusCode)
	}
	rows := len(csvIDs(t, body))
	if resp, _ = a.raw("/api/v1/reports/monthly/export?month=2025-02&format=csv", agent); resp.StatusCode != http.StatusOK {
		t.Fatalf("informe: %d", resp.StatusCode)
	}
	_, before := a.auditList(g, "action=export.*")
	// Las exportaciones rechazadas no se auditan.
	a.raw("/api/v1/tickets/export?format=exe", agent)
	a.raw("/api/v1/tickets/export?foo=1", agent)
	a.raw("/api/v1/reports/monthly/export?month=2025-13", agent)
	a.raw("/api/v1/tickets/export", "")
	items, total := a.auditList(g, "action=export.*&dir=asc")
	if total != before || total != 2 || !slices.Equal(actionsOf(items), []string{"export.tickets", "export.monthly_report"}) {
		t.Fatalf("exportaciones auditadas: %v", actionsOf(items))
	}
	d := details(items[0])
	filters, _ := d["filters"].(m)
	if d["format"] != "csv" || num(d["rows"]) != rows || filters["status"] != "open" || len(filters) != 1 {
		t.Errorf("exportación de tickets: %v", d)
	}
	if strings.Contains(fmt.Sprint(items), "nombre-privado") {
		t.Error("el nombre del archivo no es un criterio de búsqueda y no debe constar")
	}
	if d = details(items[1]); d["format"] != "csv" || d["filters"].(m)["month"] != "2025-02" {
		t.Errorf("informe mensual: %v", d)
	}
	for _, ev := range items {
		if ev["actor_email"] != acmeAgent.email || num(ev["organization_id"]) != acmeID {
			t.Errorf("autor de la exportación: %v", ev)
		}
	}
	// También por el panel.
	w := a.webAs(acmeAgent)
	if resp, _ := w.do("GET", "/app/export/tickets?format=csv&priority=high", nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("descarga web: %d", resp.StatusCode)
	}
	if _, total = a.auditList(g, "action=export.tickets"); total != 2 {
		t.Errorf("la descarga desde el panel también se audita: %d", total)
	}
}

// ---------- Filtros y paginación ----------

func TestAuditFiltersAndPagination(t *testing.T) {
	a := newTestApp(t, testConfig())
	g, agent, admin := a.token(global), a.token(acmeAgent), a.token(acmeAdmin)
	agentID := a.userID(admin, acmeID, acmeAgent.email)
	a.api("PUT", a.tpath(1, "/status"), agent, m{"status": "in_progress"})
	a.api("PUT", a.tpath(1, "/assignee"), admin, m{"assignee_id": agentID})
	a.api("PUT", a.tpath(2, "/status"), agent, m{"status": "closed"})
	all, total := a.auditList(g, "dir=asc&limit=100")
	if total != len(all) || total != 6 { // 3 inicios de sesión y 3 cambios de tickets
		t.Fatalf("total %d, página %d", total, len(all))
	}

	t.Run("orden", func(t *testing.T) {
		desc, _ := a.auditList(g, "limit=100")
		for i := 1; i < len(all); i++ {
			if num(all[i]["id"]) <= num(all[i-1]["id"]) {
				t.Fatalf("asc no es creciente: %v", actionsOf(all))
			}
		}
		if num(desc[0]["id"]) != num(all[len(all)-1]["id"]) {
			t.Error("por defecto, lo más reciente primero")
		}
		if explicit, _ := a.auditList(g, "dir=desc&limit=100"); !slices.Equal(actionsOf(explicit), actionsOf(desc)) {
			t.Error("dir=desc debe ser el orden por defecto")
		}
	})
	t.Run("acción y categoría", func(t *testing.T) {
		items, n := a.auditList(g, "action=ticket.status_change")
		if n != 2 || len(items) != 2 {
			t.Errorf("cambios de estado: %d", n)
		}
		items, n = a.auditList(g, "action=ticket.*&limit=100")
		if n != 3 {
			t.Errorf("acciones de tickets: %v", actionsOf(items))
		}
		for _, ev := range items {
			if !strings.HasPrefix(ev["action"].(string), "ticket.") {
				t.Errorf("fuera de la categoría: %v", ev)
			}
		}
		if _, n = a.auditList(g, "action=auth.*"); n < 3 {
			t.Errorf("inicios de sesión: %d", n)
		}
	})
	t.Run("usuario y entidad", func(t *testing.T) {
		if items, n := a.auditList(g, fmt.Sprintf("user_id=%d&action=ticket.*", agentID)); n != 2 {
			t.Errorf("entradas de tickets del agente: %v", actionsOf(items))
		}
		if _, n := a.auditList(g, "entity_type=ticket&entity_id=1"); n != 2 {
			t.Errorf("ticket 1: %d", n)
		}
		if _, n := a.auditList(g, "entity_type=ticket&entity_id=2"); n != 1 {
			t.Errorf("ticket 2: %d", n)
		}
		if _, n := a.auditList(g, "entity_type=user"); n != 0 {
			t.Errorf("no hubo cambios de usuarios: %d", n)
		}
	})
	t.Run("fechas", func(t *testing.T) {
		day := func(d int) string { return time.Now().UTC().AddDate(0, 0, d).Format("2006-01-02") }
		if _, n := a.auditList(g, "from="+day(-1)+"&to="+day(1)); n != total {
			t.Errorf("rango que incluye hoy: %d de %d", n, total)
		}
		if _, n := a.auditList(g, "from="+day(1)); n != 0 {
			t.Errorf("desde mañana: %d", n)
		}
		if _, n := a.auditList(g, "to="+day(-1)); n != 0 {
			t.Errorf("hasta ayer: %d", n)
		}
		if _, n := a.auditList(g, "from="+time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)); n != total {
			t.Errorf("RFC 3339: %d", n)
		}
		// «to» con solo la fecha incluye todo ese día.
		if _, n := a.auditList(g, "to="+day(0)); n != total {
			t.Errorf("hasta hoy (incluido): %d de %d", n, total)
		}
	})
	t.Run("paginación", func(t *testing.T) {
		page, n := a.auditList(g, "dir=asc&limit=3&offset=2")
		if n != total || len(page) != 3 {
			t.Fatalf("página: %d entradas, total %d", len(page), n)
		}
		for i, ev := range page {
			if num(ev["id"]) != num(all[i+2]["id"]) {
				t.Errorf("posición %d: %v", i, ev["id"])
			}
		}
		if last, _ := a.auditList(g, fmt.Sprintf("dir=asc&limit=5&offset=%d", total-1)); len(last) != 1 {
			t.Errorf("última página: %d", len(last))
		}
		if beyond, n := a.auditList(g, "offset=100000"); len(beyond) != 0 || n != total {
			t.Errorf("más allá del final: %d entradas, total %d", len(beyond), n)
		}
	})
	t.Run("errores", func(t *testing.T) {
		for _, q := range []string{"action=nada", "action=ticket.", "entity_type=nada", "dir=lateral", "user_id=abc", "user_id=0", "from=ayer", "to=2025-13-45",
			"limit=-1", "offset=-1", "foo=1", "action=a&action=b", "limit=x", "organization_id=x"} {
			status, raw := a.api("GET", "/api/v1/audit?"+q, g, nil)
			if status != http.StatusBadRequest || errCode(t, raw) != "invalid_query" {
				t.Errorf("?%s: estado %d (%s)", q, status, raw)
			}
		}
	})
}

// ---------- Notificaciones ----------

func TestNotificationsOnTicketAssignmentAndStatusChange(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin, agent, cust := a.token(acmeAdmin), a.token(acmeAgent), a.token(acmeCustomer)
	agentID := a.userID(admin, acmeID, acmeAgent.email)

	// El administrador asigna el ticket 1 (lo creó el cliente) al agente.
	if status, raw := a.api("PUT", a.tpath(1, "/assignee"), admin, m{"assignee_id": agentID}); status != http.StatusOK {
		t.Fatalf("asignar: %d %s", status, raw)
	}
	toAgent, toCust := a.mail.SentTo(acmeAgent.email), a.mail.SentTo(acmeCustomer.email)
	if len(toAgent) != 1 || len(toCust) != 1 || len(a.mail.SentTo(acmeAdmin.email)) != 0 || len(a.mail.Sent()) != 2 {
		t.Fatalf("correos: agente %d, cliente %d, administrador %d, total %d", len(toAgent), len(toCust), len(a.mail.SentTo(acmeAdmin.email)), len(a.mail.Sent()))
	}
	if toAgent[0].Subject != "Ticket #1 asignado: No puedo conectarme a la VPN" ||
		!strings.Contains(toAgent[0].Body, "Oscar Administrador de Organización") || !strings.Contains(toAgent[0].Body, "http://localhost:8080/app/tickets/1") {
		t.Errorf("correo del agente: %+v", toAgent[0])
	}
	if toCust[0].Subject != "Tu ticket #1 tiene un agente asignado" || !strings.Contains(toCust[0].Body, "Alicia Agente de Soporte") {
		t.Errorf("correo del creador: %+v", toCust[0])
	}

	// Cada uno lista lo suyo, y lo que lista coincide con el correo.
	an, cn := a.notifications(agent, ""), a.notifications(cust, "")
	if len(an) != 1 || len(cn) != 1 || len(a.notifications(admin, "")) != 0 {
		t.Fatalf("notificaciones: agente %d, cliente %d", len(an), len(cn))
	}
	if an[0]["kind"] != "ticket_assigned" || an[0]["status"] != "sent" || num(an[0]["ticket_id"]) != 1 ||
		an[0]["subject"] != toAgent[0].Subject || an[0]["body"] != toAgent[0].Body || an[0]["created_at"] == nil {
		t.Errorf("notificación del agente: %v", an[0])
	}
	for _, k := range []string{"user_id", "email"} {
		if _, ok := an[0][k]; ok {
			t.Errorf("la notificación no debe exponer %q", k)
		}
	}

	// El agente cambia el estado: se avisa al creador, no a quien lo hace.
	if status, raw := a.api("PUT", a.tpath(1, "/status"), agent, m{"status": "in_progress"}); status != http.StatusOK {
		t.Fatalf("estado: %d %s", status, raw)
	}
	if len(a.mail.SentTo(acmeCustomer.email)) != 2 || len(a.mail.SentTo(acmeAgent.email)) != 1 || len(a.mail.SentTo(acmeAdmin.email)) != 0 {
		t.Fatalf("correos tras el cambio de estado: cliente %d, agente %d", len(a.mail.SentTo(acmeCustomer.email)), len(a.mail.SentTo(acmeAgent.email)))
	}
	last := a.mail.SentTo(acmeCustomer.email)[1]
	if !strings.HasPrefix(last.Subject, "Ticket #1: ahora está ") || !strings.Contains(last.Body, "Alicia Agente de Soporte") || !strings.Contains(last.Body, "/app/tickets/1") {
		t.Errorf("correo del cambio de estado: %+v", last)
	}
	cn = a.notifications(cust, "")
	if len(cn) != 2 || cn[0]["kind"] != "ticket_status_changed" || cn[1]["kind"] != "ticket_assigned" {
		t.Fatalf("el cliente debe ver las más recientes primero: %v", cn)
	}
	if got := a.notifications(cust, "kind=ticket_status_changed"); len(got) != 1 || got[0]["kind"] != "ticket_status_changed" {
		t.Errorf("filtro por tipo: %v", got)
	}
	if got := a.notifications(cust, "kind=invitation"); len(got) != 0 {
		t.Errorf("filtro sin resultados: %v", got)
	}
	if got := a.notifications(cust, "limit=1&offset=1"); len(got) != 1 || got[0]["kind"] != "ticket_assigned" {
		t.Errorf("paginación: %v", got)
	}

	// El cliente cierra su ticket: se avisa al agente asignado.
	if status, raw := a.api("PUT", a.tpath(1, "/status"), cust, m{"status": "closed"}); status != http.StatusOK {
		t.Fatalf("cerrar: %d %s", status, raw)
	}
	if len(a.mail.SentTo(acmeAgent.email)) != 2 || len(a.mail.SentTo(acmeCustomer.email)) != 2 {
		t.Errorf("correos tras cerrar: agente %d, cliente %d", len(a.mail.SentTo(acmeAgent.email)), len(a.mail.SentTo(acmeCustomer.email)))
	}

	// Sin cambio real, o con cambios que no avisan, no hay correos.
	total := len(a.mail.Sent())
	a.api("PUT", a.tpath(1, "/status"), cust, m{"status": "closed"})
	a.api("PUT", a.tpath(1, "/assignee"), admin, m{"assignee_id": agentID})
	a.api("PATCH", a.tpath(1, ""), admin, m{"title": "Otro título para el ticket"})
	a.api("DELETE", a.tpath(1, "/assignee"), admin, nil)
	a.api("DELETE", a.tpath(1, "/assignee"), admin, nil)
	a.api("PUT", a.tpath(1, "/status"), cust, m{"status": "hecho"})
	a.api("PUT", a.tpath(3, "/status"), cust, m{"status": "closed"})
	if n := len(a.mail.Sent()); n != total {
		t.Errorf("se enviaron %d correos que no debían salir", n-total)
	}
}

func TestNotificationsAreIsolatedBetweenUsers(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.token(acmeAdmin)
	agentID := a.userID(admin, acmeID, acmeAgent.email)
	a.api("PUT", a.tpath(1, "/assignee"), admin, m{"assignee_id": agentID})
	for _, c := range []cred{global, acmeAdmin, globexAdmin, globexAgent, globexCustomer} {
		if got := a.notifications(a.token(c), "limit=100"); len(got) != 0 {
			t.Errorf("%s ve notificaciones ajenas: %v", c.email, got)
		}
	}
	// No hay forma de pedir las de otro usuario.
	tok := a.token(globexAgent)
	for _, q := range []string{fmt.Sprintf("user_id=%d", agentID), "email=" + url.QueryEscape(acmeAgent.email)} {
		status, raw := a.api("GET", "/api/v1/notifications?"+q, tok, nil)
		expect(t, q, status, raw, http.StatusBadRequest, "invalid_query")
	}
	for _, q := range []string{"kind=nada", "limit=-1", "offset=x", "foo=1", "kind=a&kind=b"} {
		status, raw := a.api("GET", "/api/v1/notifications?"+q, tok, nil)
		expect(t, q, status, raw, http.StatusBadRequest, "invalid_query")
	}
	status, raw := a.api("GET", "/api/v1/notifications", "", nil)
	expect(t, "sin token", status, raw, http.StatusUnauthorized, "missing_token")
	// Las notificaciones las puede listar cualquier rol, también agentes y clientes.
	for _, c := range []cred{acmeAgent, acmeCustomer} {
		if status, raw := a.api("GET", "/api/v1/notifications", a.token(c), nil); status != http.StatusOK {
			t.Errorf("%s: %d %s", c.email, status, raw)
		}
	}
}

func TestNotificationsAreNotSentToDeactivatedUsers(t *testing.T) {
	a := newTestApp(t, testConfig())
	g, agent := a.token(global), a.token(acmeAgent)
	custID := a.userID(g, acmeID, acmeCustomer.email)
	if status, raw := a.api("POST", a.orgPath(acmeID, fmt.Sprintf("/users/%d/deactivate", custID)), g, nil); status != http.StatusOK {
		t.Fatalf("desactivar: %d %s", status, raw)
	}
	// El ticket 1 es del cliente desactivado; el agente (que lo cambia) no es destinatario.
	if status, raw := a.api("PUT", a.tpath(1, "/status"), agent, m{"status": "resolved"}); status != http.StatusOK {
		t.Fatalf("estado: %d %s", status, raw)
	}
	if n := len(a.mail.Sent()); n != 0 {
		t.Errorf("un usuario desactivado no recibe correos: %d", n)
	}
}

func TestInvitationNotificationAppearsWhenTheInviteeHasAnAccountAndHasNoLink(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.token(acmeAdmin)
	if status, raw := a.api("POST", a.orgPath(acmeID, "/invitations"), admin, m{"email": "Invitada@Example.com", "role": "agent"}); status != http.StatusCreated {
		t.Fatalf("invitar: %d %s", status, raw)
	}
	mails := a.mail.SentTo("invitada@example.com")
	token := a.inviteToken("invitada@example.com")
	if len(mails) != 1 || !strings.Contains(mails[0].Body, token) {
		t.Fatalf("el correo real sí lleva el enlace: %+v", mails)
	}
	if got := a.notifications(admin, ""); len(got) != 0 {
		t.Errorf("la invitación no se notifica a quien invita: %v", got)
	}
	// Otra persona que se registre no la ve.
	a.api("POST", "/api/v1/auth/register", "", m{"email": "otra@example.com", "name": "Otra", "password": "una-clave-larga"})
	if got := a.notifications(a.login("otra@example.com", "una-clave-larga"), ""); len(got) != 0 {
		t.Errorf("otra persona ve la invitación: %v", got)
	}
	if status, raw := a.api("POST", "/api/v1/invitations/accept", "", m{"token": token, "name": "Inés Invitada", "password": "clave-de-ines-1"}); status != http.StatusCreated {
		t.Fatalf("aceptar: %d %s", status, raw)
	}
	got := a.notifications(a.login("invitada@example.com", "clave-de-ines-1"), "")
	if len(got) != 1 {
		t.Fatalf("la invitada debe ver su invitación: %v", got)
	}
	n := got[0]
	if n["kind"] != "invitation" || n["status"] != "sent" || n["ticket_id"] != nil || n["subject"] != "Invitación para unirte a Acme Soporte en TicketFlow" {
		t.Errorf("notificación: %v", n)
	}
	body := n["body"].(string)
	if !strings.Contains(body, "Oscar Administrador de Organización") || !strings.Contains(body, "Acme Soporte") || !strings.Contains(body, "agente") {
		t.Errorf("texto: %q", body)
	}
	if strings.Contains(body, token) || strings.Contains(body, "token=") || strings.Contains(body, "http") {
		t.Errorf("la notificación guardada no debe llevar el enlace de un solo uso: %q", body)
	}
}

func TestMailFailureDoesNotBreakTheActionButIsRecorded(t *testing.T) {
	logs := &bytes.Buffer{}
	mem := mailer.NewMemoryMailer()
	flaky := &flakyMailer{MemoryMailer: mem}
	a := buildTestApp(t, testConfig(), mem, flaky, logs, slog.NewTextHandler(logs, nil))
	admin, agent := a.token(acmeAdmin), a.token(acmeAgent)
	agentID := a.userID(admin, acmeID, acmeAgent.email)
	flaky.fail.Store(true)

	// El ticket se asigna igualmente; la notificación queda como fallida.
	if status, raw := a.api("PUT", a.tpath(1, "/assignee"), admin, m{"assignee_id": agentID}); status != http.StatusOK {
		t.Fatalf("asignar con el correo caído: %d %s", status, raw)
	}
	got := a.notifications(agent, "")
	if len(got) != 1 || got[0]["status"] != "failed" || got[0]["kind"] != "ticket_assigned" {
		t.Errorf("notificación fallida: %v", got)
	}
	if !strings.Contains(logs.String(), "no se pudo enviar la notificación") {
		t.Errorf("el fallo debe constar en el log:\n%s", logs.String())
	}
	if items, _ := a.auditList(a.token(global), "action=ticket.assign"); len(items) != 1 {
		t.Errorf("la asignación se audita aunque el correo falle: %v", items)
	}

	// La invitación informa del fallo (502) y lo deja en la auditoría, sin filtrar el motivo.
	status, raw := a.api("POST", a.orgPath(acmeID, "/invitations"), admin, m{"email": "fallida@example.com", "role": "agent"})
	expect(t, "invitar con el correo caído", status, raw, http.StatusBadGateway, "mail_failed")
	if strings.Contains(string(raw), "smtp") {
		t.Errorf("el error del servidor de correo no debe llegar al cliente: %s", raw)
	}
	items, _ := a.auditList(admin, "action=user.invite")
	if len(items) != 1 || details(items[0])["mail_sent"] != false || details(items[0])["email"] != "fallida@example.com" {
		t.Errorf("auditoría de la invitación fallida: %v", items)
	}

	// Al volver el correo, vuelve a funcionar.
	flaky.fail.Store(false)
	if status, _ = a.api("PUT", a.tpath(2, "/status"), a.token(acmeCustomer), m{"status": "closed"}); status != http.StatusOK {
		t.Fatalf("estado: %d", status)
	}
	if got = a.notifications(agent, "kind=ticket_status_changed"); len(got) != 1 || got[0]["status"] != "sent" {
		t.Errorf("tras recuperarse el correo: %v", got)
	}
}

// ---------- Secretos ----------

func TestAuditAndNotificationsNeverContainSecrets(t *testing.T) {
	a := newTestApp(t, testConfig())
	g, admin := a.token(global), a.token(acmeAdmin)
	secrets := []string{g, admin, "una-clave-larga", "clave-nueva-123", "clave-de-nora-1", "Cliente-Demo-2024", "Admin-Global-2024", "pbkdf2", "password_hash", "token="}

	a.api("POST", "/api/v1/auth/register", "", m{"email": "nuria@example.com", "name": "Nuria", "password": "una-clave-larga"})
	a.api("POST", "/api/v1/auth/password/forgot", "", m{"email": acmeCustomer.email})
	code := a.lastCode(acmeCustomer.email)
	a.api("POST", "/api/v1/auth/password/reset", "", m{"email": acmeCustomer.email, "code": code, "new_password": "clave-nueva-123"})
	a.api("POST", a.orgPath(acmeID, "/invitations"), admin, m{"email": "nora@example.com", "role": "agent"})
	inviteToken := a.inviteToken("nora@example.com")
	a.api("POST", "/api/v1/invitations/accept", "", m{"token": inviteToken, "name": "Nora", "password": "clave-de-nora-1"})
	noraTok := a.login("nora@example.com", "clave-de-nora-1")
	custTok := a.login(acmeCustomer.email, "clave-nueva-123")
	secrets = append(secrets, code, inviteToken, noraTok, custTok)
	a.api("PUT", a.tpath(1, "/assignee"), admin, m{"assignee_id": a.userID(admin, acmeID, acmeAgent.email)})
	a.api("PUT", a.tpath(1, "/status"), a.token(acmeAgent), m{"status": "closed"})

	status, raw := a.api("GET", "/api/v1/audit?limit=100", g, nil)
	if status != http.StatusOK || decode(t, raw)["total"].(float64) > 100 {
		t.Fatalf("auditoría: %d %s", status, raw)
	}
	dump := string(raw)
	for _, tok := range []string{noraTok, custTok, admin, a.token(acmeAgent)} {
		for _, n := range a.notifications(tok, "limit=100") {
			b, _ := json.Marshal(n)
			dump += string(b)
		}
	}
	for _, s := range secrets {
		if s != "" && strings.Contains(dump, s) {
			t.Errorf("la auditoría o las notificaciones contienen %q", s)
		}
	}
	if strings.Contains(a.logs.String(), code) || strings.Contains(a.logs.String(), inviteToken) || strings.Contains(a.logs.String(), noraTok) {
		t.Error("el log contiene secretos")
	}
}

// ---------- Identificador de petición e IP ----------

func TestRequestIDAndIPAreRecordedInTheAudit(t *testing.T) {
	a := newTestApp(t, testConfig())
	resp, raw := a.apiWith("POST", "/api/v1/auth/login", "", m{"email": acmeCustomer.email, "password": acmeCustomer.password},
		map[string]string{"X-Request-ID": "traza-123.ab_C", "X-Forwarded-For": "9.9.9.9", "X-Real-IP": "8.8.8.8"})
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Request-ID") != "traza-123.ab_C" {
		t.Fatalf("login: estado %d, X-Request-ID %q: %s", resp.StatusCode, resp.Header.Get("X-Request-ID"), raw)
	}
	// Un identificador con caracteres no permitidos se sustituye por uno generado.
	resp, _ = a.apiWith("POST", "/api/v1/auth/login", "", m{"email": acmeCustomer.email, "password": acmeCustomer.password},
		map[string]string{"X-Request-ID": `mal id "<x>"`})
	generated := resp.Header.Get("X-Request-ID")
	if len(generated) != 16 || strings.ContainsAny(generated, `" <>`) {
		t.Errorf("X-Request-ID generado: %q", generated)
	}
	items, _ := a.auditList(a.token(global), "action=auth.login&dir=asc")
	if len(items) < 2 {
		t.Fatalf("entradas: %v", items)
	}
	if items[0]["request_id"] != "traza-123.ab_C" || items[1]["request_id"] != generated {
		t.Errorf("request_id: %v y %v", items[0]["request_id"], items[1]["request_id"])
	}
	for _, ev := range items {
		if ev["ip"] != "127.0.0.1" {
			t.Errorf("la IP es la de la conexión, no la de cabeceras que puede fijar el cliente: %v", ev["ip"])
		}
	}
	// El mismo identificador aparece en el log de la petición.
	if !strings.Contains(a.logs.String(), "request_id=traza-123.ab_C") {
		t.Errorf("el log no lleva el request_id:\n%s", a.logs.String())
	}
}

// ---------- Retención ----------

func TestAuditRetentionKeepsTheNewestEntries(t *testing.T) {
	cfg := testConfig()
	cfg.AuditMaxEvents = 5
	a := newTestApp(t, cfg)
	g := a.token(global)
	agent := a.token(acmeAgent)
	for i := 0; i < 6; i++ {
		s := []string{"in_progress", "resolved"}[i%2]
		if status, raw := a.api("PUT", a.tpath(1, "/status"), agent, m{"status": s}); status != http.StatusOK {
			t.Fatalf("estado %d: %d %s", i, status, raw)
		}
	}
	items, total := a.auditList(g, "limit=100")
	if total != 5 || len(items) != 5 {
		t.Fatalf("con un máximo de 5 se conservan 5: total %d, página %d", total, len(items))
	}
	if items[0]["action"] != "ticket.status_change" || details(items[0])["to"] != "resolved" {
		t.Errorf("la más reciente debe conservarse: %v", items[0])
	}
	// La retención no afecta a la consulta: el orden y los ids siguen siendo coherentes.
	for i := 1; i < len(items); i++ {
		if num(items[i]["id"]) >= num(items[i-1]["id"]) {
			t.Errorf("orden: %v", items)
		}
	}
}

func TestNotificationRetentionKeepsTheNewest(t *testing.T) {
	cfg := testConfig()
	cfg.NotificationsMax = 3
	a := newTestApp(t, cfg)
	agent, cust := a.token(acmeAgent), a.token(acmeCustomer)
	for i := 0; i < 5; i++ {
		s := []string{"in_progress", "resolved"}[i%2]
		a.api("PUT", a.tpath(1, "/status"), agent, m{"status": s})
	}
	if n := len(a.mail.SentTo(acmeCustomer.email)); n != 5 {
		t.Fatalf("correos: %d", n)
	}
	got := a.notifications(cust, "limit=100")
	if len(got) != 3 {
		t.Fatalf("con un máximo de 3 se conservan 3: %d", len(got))
	}
	// La más reciente es la del último cambio (5.º → in_progress, porque i=4 es par).
	want := a.mail.SentTo(acmeCustomer.email)[4]
	if got[0]["subject"] != want.Subject {
		t.Errorf("la más reciente: %q, se esperaba %q", got[0]["subject"], want.Subject)
	}
}

// ---------- Panel ----------

func TestWebAuditPageByRole(t *testing.T) {
	a := newTestApp(t, testConfig())
	// Actividad de las dos organizaciones.
	a.api("PUT", a.tpath(1, "/status"), a.token(acmeAgent), m{"status": "in_progress"})
	a.api("PUT", a.tpath(9, "/status"), a.token(globexAgent), m{"status": "in_progress"})

	resp, body := a.web("GET", "/app/audit", nil, nil)
	if resp.StatusCode != http.StatusSeeOther || location(resp) != "/app/login" {
		t.Errorf("sin sesión: %d %s", resp.StatusCode, location(resp))
	}
	for _, c := range []cred{acmeAgent, acmeCustomer} {
		resp, body = a.webAs(c).do("GET", "/app/audit", nil, nil)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "Acceso denegado") || strings.Contains(body, "Registro de las acciones") {
			t.Errorf("%s: estado %d", c.email, resp.StatusCode)
		}
		if strings.Contains(body, `href="/app/audit"`) {
			t.Errorf("%s no debe ver el enlace a Auditoría", c.email)
		}
	}

	resp, body = a.webAs(global).do("GET", "/app/audit", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("administrador global: %d", resp.StatusCode)
	}
	for _, want := range []string{"<h1>Auditoría</h1>", `href="/app/audit"`, "<th>Org.</th>", ">ticket.status_change<", ">auth.login<", acmeAgent.email, globexAgent.email, "Cambio de estado", "127.0.0.1", "ticket #1", "ticket #9"} {
		if !strings.Contains(body, want) {
			t.Errorf("administrador global: falta %q", want)
		}
	}

	resp, body = a.webAs(acmeAdmin).do("GET", "/app/audit", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("administrador de organización: %d", resp.StatusCode)
	}
	if strings.Contains(body, "<th>Org.</th>") || strings.Contains(body, globexAgent.email) || strings.Contains(body, "ticket #9") || strings.Contains(body, "Ana Administradora Global") {
		t.Error("el administrador de organización solo ve su organización")
	}
	if !strings.Contains(body, acmeAgent.email) || !strings.Contains(body, "ticket #1") || !strings.Contains(body, `href="/app/audit"`) {
		t.Error("el administrador de organización ve la actividad de la suya")
	}
	// Pedir una organización ajena desde la URL no es posible.
	if resp, _ = a.webAs(acmeAdmin).do("GET", fmt.Sprintf("/app/audit?organization_id=%d", globexID), nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("organización ajena: %d", resp.StatusCode)
	}
}

func TestWebAuditPageFiltersAndPagination(t *testing.T) {
	a := newTestApp(t, testConfig())
	agent := a.token(acmeAgent)
	a.api("PUT", a.tpath(1, "/status"), agent, m{"status": "in_progress"})
	a.api("PUT", a.tpath(2, "/status"), agent, m{"status": "closed"})
	w := a.webAs(global)

	_, body := w.do("GET", "/app/audit?action=ticket.*", nil, nil)
	if !strings.Contains(body, ">ticket.status_change<") || strings.Contains(body, ">auth.login<") || !strings.Contains(body, `<option value="ticket.*" selected>`) {
		t.Errorf("filtro por categoría:\n%s", body)
	}
	if _, body = w.do("GET", "/app/audit?entity_type=ticket&entity_id=2", nil, nil); !strings.Contains(body, "ticket #2") || strings.Contains(body, "ticket #1<") || !strings.Contains(body, "1 entrada(s) en total") {
		t.Errorf("filtro por entidad:\n%s", body)
	}
	if _, body = w.do("GET", "/app/audit?from=2999-01-01", nil, nil); !strings.Contains(body, "No hay entradas") || !strings.Contains(body, `value="2999-01-01"`) {
		t.Errorf("sin resultados:\n%s", body)
	}
	// Paginación: los enlaces conservan los filtros.
	_, body = w.do("GET", "/app/audit?action=auth.*&limit=1", nil, nil)
	if !strings.Contains(body, "Siguiente") || !strings.Contains(body, "offset=1") || !strings.Contains(body, "limit=1") || strings.Contains(body, "Anterior") {
		t.Errorf("primera página:\n%s", body)
	}
	_, body = w.do("GET", "/app/audit?action=auth.*&limit=1&offset=1", nil, nil)
	if !strings.Contains(body, "Anterior") || !strings.Contains(body, "offset=0") {
		t.Errorf("segunda página:\n%s", body)
	}
	// Búsquedas no válidas.
	for _, q := range []string{"user_id=abc", "from=ayer", "action=nada", "entity_type=nada", "foo=1", "dir=raro"} {
		resp, body := w.do("GET", "/app/audit?"+q, nil, nil)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Búsqueda no válida") {
			t.Errorf("?%s: estado %d", q, resp.StatusCode)
		}
	}
	// La consulta no se refleja sin escapar.
	if _, body = w.do("GET", "/app/audit?user_id=%3Cscript%3Ealert(1)%3C/script%3E&from=%22%3E%3Cscript%3Ex%3C/script%3E", nil, nil); strings.Contains(body, "<script>alert(1)") || strings.Contains(body, "<script>x") {
		t.Error("la búsqueda se refleja sin escapar")
	}
}

func TestWebAuditPageEscapesStoredContent(t *testing.T) {
	a := newTestApp(t, testConfig())
	cust := a.token(acmeCustomer)
	evil := `<script>alert("x")</script>`
	if status, raw := a.api("POST", "/api/v1/tickets", cust, m{"title": evil, "description": "Descripción de prueba.", "priority": "low"}); status != http.StatusCreated {
		t.Fatalf("crear: %d %s", status, raw)
	}
	// El nombre de usuario también se guarda en la entrada.
	status, raw := a.api("POST", "/api/v1/auth/register", "", m{"email": "xss@example.com", "name": evil, "password": "una-clave-larga"})
	if status != http.StatusCreated {
		t.Fatalf("registro: %d %s", status, raw)
	}
	_, body := a.webAs(global).do("GET", "/app/audit?limit=100", nil, nil)
	if strings.Contains(body, "<script>alert") {
		t.Errorf("la página de auditoría no escapa lo guardado:\n%s", body)
	}
	if !strings.Contains(body, "&lt;script&gt;") && !strings.Contains(body, `\u003cscript\u003e`) {
		t.Error("el título debería aparecer escapado")
	}
}

// ---------- Log estructurado ----------

func TestApplicationLogIsStructuredJSON(t *testing.T) {
	logs := &bytes.Buffer{}
	mem := mailer.NewMemoryMailer()
	a := buildTestApp(t, testConfig(), mem, mem, logs, slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	tok := a.token(acmeCustomer)
	a.api("POST", "/api/v1/auth/login", "", m{"email": "intruso@example.com", "password": "da-igual-1234"})
	a.api("POST", "/api/v1/tickets", tok, m{"title": "Ticket del log", "description": "Texto secreto del ticket.", "priority": "low"})
	a.api("GET", "/api/v1/tickets?q=busqueda-secreta", tok, nil)
	a.api("GET", "/api/v1/no-existe", tok, nil)

	var requests []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var l map[string]any
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatalf("línea de log que no es JSON: %q", line)
		}
		for _, k := range []string{"time", "level", "msg"} {
			if l[k] == nil {
				t.Errorf("la línea no tiene %q: %s", k, line)
			}
		}
		if l["msg"] == "petición" {
			requests = append(requests, l)
		}
	}
	if len(requests) < 5 {
		t.Fatalf("se esperaba una línea por petición, hay %d", len(requests))
	}
	byPath := map[string]map[string]any{}
	for _, r := range requests {
		for _, k := range []string{"method", "path", "status", "duration_ms", "request_id", "remote_ip"} {
			if r[k] == nil {
				t.Errorf("falta %q en %v", k, r)
			}
		}
		if r["remote_ip"] != "127.0.0.1" || len(r["request_id"].(string)) != 16 {
			t.Errorf("datos de la petición: %v", r)
		}
		byPath[r["method"].(string)+" "+r["path"].(string)] = r
	}
	if r := byPath["POST /api/v1/tickets"]; r == nil || r["status"] != float64(201) || r["level"] != "INFO" || r["user_id"] == nil {
		t.Errorf("creación del ticket: %v", r)
	}
	if r := byPath["GET /api/v1/no-existe"]; r == nil || r["level"] != "WARN" || r["status"] != float64(404) {
		t.Errorf("ruta inexistente: %v", r)
	}
	if r := byPath["POST /api/v1/auth/login"]; r == nil || r["user_id"] != nil {
		t.Errorf("una petición sin autenticar no lleva user_id: %v", r)
	}
	// Ni la query, ni el cuerpo, ni credenciales.
	out := logs.String()
	for _, secret := range []string{"busqueda-secreta", "Texto secreto del ticket", "da-igual-1234", "intruso@example.com", tok, "Cliente-Demo-2024"} {
		if strings.Contains(out, secret) {
			t.Errorf("el log contiene %q", secret)
		}
	}
	if !strings.Contains(out, `"msg":"inicio de sesión fallido"`) {
		t.Error("el inicio de sesión fallido debe constar en el log")
	}
}
