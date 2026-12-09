package services

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ticketflow/internal/models"
	"ticketflow/internal/reqctx"
)

// Estas pruebas comprueban que cada acción relevante deja su entrada de
// auditoría, con quién la hizo y los datos del cambio, y que lo que no es una
// acción (peticiones rechazadas, repeticiones sin efecto) no deja nada.

func TestRegisterAndLoginAndLogoutAreAudited(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()

	u, err := a.svc.Register(ctx, RegisterInput{Email: "nuevo@example.com", Name: "Nuria", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e := a.last(t, "auth.register")
	requireActor(t, e, u)
	if e.OrganizationID != nil {
		t.Errorf("un cliente autorregistrado no tiene organización: %v", e.OrganizationID)
	}

	res, err := a.svc.Login(ctx, "agent@acme.test", pw)
	if err != nil {
		t.Fatal(err)
	}
	e = a.last(t, "auth.login")
	requireActor(t, e, a.acmeAgent)
	if e.OrganizationID == nil || *e.OrganizationID != a.acme.ID {
		t.Errorf("la entrada lleva la organización del usuario: %v", e.OrganizationID)
	}

	if err := a.svc.Logout(ctx, res.Token); err != nil {
		t.Fatal(err)
	}
	e = a.last(t, "auth.logout")
	requireActor(t, e, a.acmeAgent)
	if got := a.actions(t); !slices.Equal(got, []string{"auth.register", "auth.login", "auth.logout"}) {
		t.Errorf("acciones: %v", got)
	}
}

func TestLogoutOnlyAuditsRealSessions(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	res, _ := a.svc.Login(ctx, "agent@acme.test", pw)

	// Tokens vacíos, inventados o ya cerrados no dejan entrada y no fallan.
	for _, tok := range []string{"", "token-inventado"} {
		if err := a.svc.Logout(ctx, tok); err != nil {
			t.Errorf("Logout(%q): %v", tok, err)
		}
	}
	if got := a.actions(t); !slices.Equal(got, []string{"auth.login"}) {
		t.Errorf("solo el inicio de sesión: %v", got)
	}
	_ = a.svc.Logout(ctx, res.Token)
	_ = a.svc.Logout(ctx, res.Token) // el segundo no hace nada
	if got := a.actions(t); !slices.Equal(got, []string{"auth.login", "auth.logout"}) {
		t.Errorf("un solo cierre de sesión: %v", got)
	}
	// Un token caducado tampoco tiene a quién atribuirse.
	res, _ = a.svc.Login(ctx, "agent@acme.test", pw)
	a.clock.Advance(2 * testTokenTTL)
	_ = a.svc.Logout(ctx, res.Token)
	if got := a.actions(t); len(got) != 3 || got[2] != "auth.login" {
		t.Errorf("el cierre de un token caducado no se audita: %v", got)
	}
}

func TestFailedLoginsAreLoggedButNotAudited(t *testing.T) {
	a := newAudited(t)
	a.svc.opts.Logger = slog.New(slog.NewJSONHandler(a.logs, nil))
	ctx := reqctx.With(context.Background(), &reqctx.Info{ID: "req-77", IP: "198.51.100.4"})

	_, _ = a.svc.Login(ctx, "agent@acme.test", "contraseña-incorrecta-1")
	// Con frecuencia lo que se escribe en el campo del correo es la contraseña.
	_, _ = a.svc.Login(ctx, "Mi-Contraseña-Pegada-123", "otra")
	_ = a.users.SetActive(context.Background(), a.acmeAgent.ID, false)
	_, _ = a.svc.Login(ctx, "agent@acme.test", pw)

	if got := a.actions(t); len(got) != 0 {
		t.Errorf("los inicios fallidos no se auditan (un atacante llenaría el registro): %v", got)
	}
	out := a.logs.String()
	for _, want := range []string{
		`"msg":"inicio de sesión fallido"`, `"level":"WARN"`, `"reason":"wrong_password"`, `"reason":"unknown_account"`,
		`"reason":"account_disabled"`, `"request_id":"req-77"`, `"user_id":` + strconv.FormatInt(a.acmeAgent.ID, 10),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %s en el log:\n%s", want, out)
		}
	}
	for _, secret := range []string{"agent@acme.test", "Mi-Contraseña-Pegada-123", "contraseña-incorrecta-1", pw} {
		if strings.Contains(out, secret) {
			t.Errorf("el log de inicios fallidos contiene %q", secret)
		}
	}
	if strings.Count(out, "inicio de sesión fallido") != 3 {
		t.Errorf("debe haber un aviso por intento: %s", out)
	}
}

func TestPasswordResetIsAuditedOnlyWhenItCompletes(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	_ = a.svc.RequestPasswordReset(ctx, "agent@acme.test")
	code := a.lastCode(t, "agent@acme.test")
	_ = a.svc.ResetPassword(ctx, "agent@acme.test", "AAAAA-AAAAA", "contraseña-nueva-1")
	if got := a.actions(t); len(got) != 0 {
		t.Errorf("pedir el código o fallar no deja entrada: %v", got)
	}
	if err := a.svc.ResetPassword(ctx, "agent@acme.test", code, "contraseña-nueva-1"); err != nil {
		t.Fatal(err)
	}
	e := a.last(t, "auth.password_reset")
	requireActor(t, e, a.acmeAgent)
	if details(t, e)["sessions_revoked"] != true {
		t.Errorf("datos: %s", e.Details)
	}
	// El código nunca aparece en la entrada.
	if strings.Contains(string(e.Details), code) {
		t.Error("la entrada no debe contener el código")
	}
}

func TestOrganizationActionsAreAudited(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	org, err := a.orgs.Create(ctx, a.global, "Initech")
	if err != nil {
		t.Fatal(err)
	}
	e := a.last(t, "org.create")
	requireActor(t, e, a.global)
	if e.EntityType != "organization" || *e.EntityID != org.ID || *e.OrganizationID != org.ID || details(t, e)["name"] != "Initech" {
		t.Errorf("creación: %+v (%s)", e, e.Details)
	}

	if _, err := a.orgs.Deactivate(ctx, a.global, org.ID); err != nil {
		t.Fatal(err)
	}
	e = a.last(t, "org.deactivate")
	if *e.EntityID != org.ID || details(t, e)["name"] != "Initech" {
		t.Errorf("desactivación: %+v", e)
	}
	// Repetir no deja otra entrada; los intentos rechazados, tampoco.
	_, _ = a.orgs.Deactivate(ctx, a.global, org.ID)
	_, _ = a.orgs.Deactivate(ctx, a.acmeAdmin, a.acme.ID)
	_, _ = a.orgs.Create(ctx, a.acmeAdmin, "Intrusa")
	_, _ = a.orgs.Create(ctx, a.global, "initech") // duplicada
	if got := a.actions(t); !slices.Equal(got, []string{"org.create", "org.deactivate"}) {
		t.Errorf("acciones: %v", got)
	}
	// Las organizaciones de los datos de prueba no se auditan.
	if _, err := a.orgs.CreateOrganization(ctx, "De fixtures"); err != nil {
		t.Fatal(err)
	}
	if len(a.events(t)) != 2 {
		t.Error("CreateOrganization (fixtures) no debe auditarse")
	}
}

func TestMembershipActionsAreAudited(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()

	inv, err := a.members.Invite(ctx, a.acmeAdmin, a.acme.ID, "nuevo@example.com", models.RoleAgent)
	if err != nil {
		t.Fatal(err)
	}
	e := a.last(t, "user.invite")
	requireActor(t, e, a.acmeAdmin)
	d := details(t, e)
	if e.EntityType != "invitation" || *e.EntityID != inv.ID || *e.OrganizationID != a.acme.ID ||
		d["email"] != "nuevo@example.com" || d["role"] != "agent" || d["mail_sent"] != true {
		t.Errorf("invitación: %+v (%s)", e, e.Details)
	}
	// El enlace de un solo uso nunca se guarda en la auditoría.
	token := a.inviteToken(t, "nuevo@example.com")
	for _, ev := range a.events(t) {
		if strings.Contains(string(ev.Details), token) {
			t.Fatal("la auditoría contiene el token de la invitación")
		}
	}

	newUser, err := a.members.AcceptInvitation(ctx, token, "Nora Nueva", pw)
	if err != nil {
		t.Fatal(err)
	}
	e = a.last(t, "user.invitation_accepted")
	requireActor(t, e, newUser)
	d = details(t, e)
	if *e.EntityID != newUser.ID || d["role"] != "agent" || d["invited_by"] != float64(a.acmeAdmin.ID) || *e.OrganizationID != a.acme.ID {
		t.Errorf("aceptación: %+v (%s)", e, e.Details)
	}

	if _, err := a.members.ChangeRole(ctx, a.acmeAdmin, a.acme.ID, a.acmeAgent.ID, models.RoleOrgAdmin); err != nil {
		t.Fatal(err)
	}
	e = a.last(t, "user.role_change")
	requireActor(t, e, a.acmeAdmin)
	d = details(t, e)
	if e.EntityType != "user" || *e.EntityID != a.acmeAgent.ID || d["from"] != "agent" || d["to"] != "org_admin" || d["email"] != a.acmeAgent.Email {
		t.Errorf("cambio de rol: %+v (%s)", e, e.Details)
	}

	if _, err := a.members.Deactivate(ctx, a.global, a.acme.ID, a.acmeCustomer.ID); err != nil {
		t.Fatal(err)
	}
	e = a.last(t, "user.deactivate")
	requireActor(t, e, a.global)
	if *e.EntityID != a.acmeCustomer.ID || details(t, e)["role"] != "customer" {
		t.Errorf("desactivación: %+v (%s)", e, e.Details)
	}
	if _, err := a.members.Reactivate(ctx, a.global, a.acme.ID, a.acmeCustomer.ID); err != nil {
		t.Fatal(err)
	}
	a.last(t, "user.reactivate")
}

func TestMembershipNoOpsAndRejectedAttemptsLeaveNoEntry(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	// Mismo rol: no hay cambio.
	_, _ = a.members.ChangeRole(ctx, a.acmeAdmin, a.acme.ID, a.acmeAgent.ID, models.RoleAgent)
	// Reactivar a quien está activo y desactivar dos veces.
	_, _ = a.members.Reactivate(ctx, a.acmeAdmin, a.acme.ID, a.acmeAgent.ID)
	_, _ = a.members.Deactivate(ctx, a.acmeAdmin, a.acme.ID, a.acmeCustomer.ID)
	_, _ = a.members.Deactivate(ctx, a.acmeAdmin, a.acme.ID, a.acmeCustomer.ID)
	if got := a.actions(t); !slices.Equal(got, []string{"user.deactivate"}) {
		t.Errorf("solo el cambio real: %v", got)
	}
	// Rechazadas: sin permiso, de otra organización, a uno mismo, rol inválido, correo con cuenta.
	_, _ = a.members.ChangeRole(ctx, a.acmeAgent, a.acme.ID, a.acmeCustomer.ID, models.RoleAgent)
	_, _ = a.members.ChangeRole(ctx, a.acmeAdmin, a.globex.ID, a.globexAgent.ID, models.RoleAgent)
	_, _ = a.members.ChangeRole(ctx, a.acmeAdmin, a.acme.ID, a.acmeAdmin.ID, models.RoleAgent)
	_, _ = a.members.ChangeRole(ctx, a.acmeAdmin, a.acme.ID, a.acmeAgent.ID, models.RoleGlobalAdmin)
	_, _ = a.members.Invite(ctx, a.acmeAdmin, a.acme.ID, "agent@acme.test", models.RoleAgent)
	_, _ = a.members.Invite(ctx, a.acmeAgent, a.acme.ID, "otro@example.com", models.RoleAgent)
	_, _ = a.members.Invite(ctx, a.acmeAdmin, a.acme.ID, "mal", models.RoleAgent)
	_, _ = a.members.AcceptInvitation(ctx, "token-inventado", "N", pw)
	if got := a.actions(t); !slices.Equal(got, []string{"user.deactivate"}) {
		t.Errorf("las peticiones rechazadas no se auditan: %v", got)
	}
}

func TestInvitationAuditRecordsAMailFailure(t *testing.T) {
	a := newAudited(t)
	a.members.mail = failingMailer{}
	_, err := a.members.Invite(context.Background(), a.acmeAdmin, a.acme.ID, "nuevo@example.com", models.RoleAgent)
	if !errors.Is(err, ErrMailFailed) {
		t.Fatalf("got %v", err)
	}
	e := a.last(t, "user.invite")
	if details(t, e)["mail_sent"] != false {
		t.Errorf("la invitación existe aunque el correo no saliera, y así consta: %s", e.Details)
	}
}

func TestTicketLifecycleIsAudited(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()

	tk, err := a.tickets.Create(ctx, a.acmeCustomer, CreateTicketInput{
		Title: "VPN caída", Description: "No conecta", Priority: models.PriorityHigh, Category: "Red", Tags: []string{"vpn", "remoto"},
	})
	if err != nil {
		t.Fatal(err)
	}
	e := a.last(t, "ticket.create")
	requireActor(t, e, a.acmeCustomer)
	d := details(t, e)
	if e.EntityType != "ticket" || *e.EntityID != tk.ID || *e.OrganizationID != a.acme.ID ||
		d["title"] != "VPN caída" || d["priority"] != "high" || d["category"] != "Red" || len(d["tags"].([]any)) != 2 {
		t.Errorf("creación: %+v (%s)", e, e.Details)
	}

	title, prio := "VPN sin acceso", models.PriorityUrgent
	desc, tags := "Descripción nueva", []string{"vpn"}
	if _, err := a.tickets.Update(ctx, a.acmeAgent, tk.ID, UpdateTicketInput{Title: &title, Priority: &prio, Description: &desc, Tags: &tags}); err != nil {
		t.Fatal(err)
	}
	e = a.last(t, "ticket.update")
	requireActor(t, e, a.acmeAgent)
	ch := details(t, e)["changes"].(map[string]any)
	if ch["title"].(map[string]any)["from"] != "VPN caída" || ch["title"].(map[string]any)["to"] != "VPN sin acceso" ||
		ch["priority"].(map[string]any)["from"] != "high" || ch["priority"].(map[string]any)["to"] != "urgent" ||
		ch["tags"].(map[string]any)["to"].([]any)[0] != "vpn" || len(ch) != 3+1 {
		t.Errorf("cambios: %s", e.Details)
	}
	// De la descripción solo consta que cambió, no su contenido.
	if ch["description"].(map[string]any)["changed"] != true || strings.Contains(string(e.Details), "Descripción nueva") {
		t.Errorf("la descripción no debe guardarse: %s", e.Details)
	}
	if _, has := ch["category"]; has {
		t.Error("solo deben constar los campos que cambiaron")
	}

	if _, err := a.tickets.ChangeStatus(ctx, a.acmeAgent, tk.ID, models.StatusResolved); err != nil {
		t.Fatal(err)
	}
	e = a.last(t, "ticket.status_change")
	if d := details(t, e); d["from"] != "open" || d["to"] != "resolved" {
		t.Errorf("estado: %s", e.Details)
	}

	if _, err := a.tickets.Assign(ctx, a.acmeAdmin, tk.ID, a.acmeAgent.ID); err != nil {
		t.Fatal(err)
	}
	e = a.last(t, "ticket.assign")
	requireActor(t, e, a.acmeAdmin)
	if d := details(t, e); d["from"] != nil || d["to"] != float64(a.acmeAgent.ID) || d["to_name"] != a.acmeAgent.Name {
		t.Errorf("asignación: %s", e.Details)
	}
	if _, err := a.tickets.Assign(ctx, a.acmeAdmin, tk.ID, a.acmeAdmin.ID); err != nil {
		t.Fatal(err)
	}
	if d := details(t, a.last(t, "ticket.assign")); d["from"] != float64(a.acmeAgent.ID) || d["to"] != float64(a.acmeAdmin.ID) {
		t.Errorf("reasignación: %v", d)
	}

	if _, err := a.tickets.Unassign(ctx, a.acmeAgent, tk.ID); err != nil {
		t.Fatal(err)
	}
	e = a.last(t, "ticket.unassign")
	if d := details(t, e); d["from"] != float64(a.acmeAdmin.ID) {
		t.Errorf("desasignación: %s", e.Details)
	}

	if err := a.tickets.Delete(ctx, a.acmeAdmin, tk.ID); err != nil {
		t.Fatal(err)
	}
	e = a.last(t, "ticket.delete")
	requireActor(t, e, a.acmeAdmin)
	d = details(t, e)
	if *e.EntityID != tk.ID || d["title"] != "VPN sin acceso" || d["status"] != "resolved" || d["creator_id"] != float64(a.acmeCustomer.ID) {
		t.Errorf("eliminación: %s", e.Details)
	}

	want := []string{"ticket.create", "ticket.update", "ticket.status_change", "ticket.assign", "ticket.assign", "ticket.unassign", "ticket.delete"}
	if got := a.actions(t); !slices.Equal(got, want) {
		t.Errorf("acciones: %v", got)
	}
}

func TestTicketNoOpsAndRejectedAttemptsLeaveNoEntry(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	tk := a.create(t, a.acmeCustomer, "T")
	base := len(a.events(t)) // la creación

	// Sin efecto: mismo estado, mismo agente, desasignar sin agente, actualizar con los mismos valores.
	_, _ = a.tickets.ChangeStatus(ctx, a.acmeAgent, tk.ID, models.StatusOpen)
	_, _ = a.tickets.Unassign(ctx, a.acmeAgent, tk.ID)
	a.mustAssign(t, a.acmeAgent, tk.ID, a.acmeAgent)
	_, _ = a.tickets.Assign(ctx, a.acmeAgent, tk.ID, a.acmeAgent.ID)
	same := tk.Title
	_, _ = a.tickets.Update(ctx, a.acmeAgent, tk.ID, UpdateTicketInput{Title: &same})
	if got := a.actions(t); len(got) != base+1 || got[base] != "ticket.assign" {
		t.Errorf("solo la asignación real: %v", got)
	}

	// Rechazadas.
	bad := models.TicketPriority("critical")
	_, _ = a.tickets.ChangeStatus(ctx, a.acmeCustomer, tk.ID, models.StatusResolved)
	_, _ = a.tickets.Assign(ctx, a.acmeCustomer, tk.ID, a.acmeAgent.ID)
	_, _ = a.tickets.Assign(ctx, a.acmeAdmin, tk.ID, a.globexAgent.ID)
	_, _ = a.tickets.Update(ctx, a.acmeCustomer, tk.ID, UpdateTicketInput{Priority: &bad})
	_, _ = a.tickets.Update(ctx, a.globexAgent, tk.ID, UpdateTicketInput{Title: &same})
	_ = a.tickets.Delete(ctx, a.acmeAgent, tk.ID)
	_ = a.tickets.Delete(ctx, a.globexAdmin, tk.ID)
	_, _ = a.tickets.Create(ctx, a.selfAdded, CreateTicketInput{Title: "T", Description: "d"})
	_, _ = a.tickets.Create(ctx, a.acmeCustomer, CreateTicketInput{Title: "", Description: "d"})
	if got := a.actions(t); len(got) != base+1 {
		t.Errorf("las peticiones rechazadas no se auditan: %v", got)
	}

	// Los tickets de los datos de prueba no se auditan.
	if _, err := a.tickets.ImportTicket(ctx, ImportTicketInput{OrganizationID: a.acme.ID, Title: "I", Description: "d", CreatorEmail: "customer@acme.test"}); err != nil {
		t.Fatal(err)
	}
	if got := a.actions(t); len(got) != base+1 {
		t.Errorf("ImportTicket no debe auditarse: %v", got)
	}
}

func TestTicketAuditDetailsAreBounded(t *testing.T) {
	a := newAudited(t)
	long := strings.Repeat("ñ", 200)
	tk, err := a.tickets.Create(context.Background(), a.acmeCustomer, CreateTicketInput{Title: long, Description: strings.Repeat("d", 5000)})
	if err != nil {
		t.Fatal(err)
	}
	e := a.last(t, "ticket.create")
	if len(e.Details) > 1000 {
		t.Errorf("la entrada no debe crecer con la descripción: %d bytes", len(e.Details))
	}
	newTitle := strings.Repeat("ó", 200)
	_, _ = a.tickets.Update(context.Background(), a.acmeAgent, tk.ID, UpdateTicketInput{Title: &newTitle})
	if e = a.last(t, "ticket.update"); len(e.Details) > 2000 {
		t.Errorf("los títulos largos se acortan: %d bytes", len(e.Details))
	}
	if got := clip("abc", 5); got != "abc" {
		t.Errorf("clip no debe tocar lo corto: %q", got)
	}
	if got := clip("abcdef", 3); got != "abc…" {
		t.Errorf("clip: %q", got)
	}
	if got := clip("ñandú", 2); got != "ña…" {
		t.Errorf("clip cuenta caracteres, no bytes: %q", got)
	}
}

func TestExportsAreAudited(t *testing.T) {
	a := newAudited(t)
	r := a.reportService(100)
	ctx := context.Background()

	r.RecordExport(ctx, a.acmeAdmin, ExportRecord{Kind: "tickets", Format: "zip", Rows: 12, Filters: map[string]string{"status": "open", "q": strings.Repeat("x", 500)}})
	e := a.last(t, "export.tickets")
	requireActor(t, e, a.acmeAdmin)
	d := details(t, e)
	f := d["filters"].(map[string]any)
	if d["format"] != "zip" || d["rows"] != float64(12) || f["status"] != "open" || len([]rune(f["q"].(string))) > 201 {
		t.Errorf("exportación de tickets: %s", e.Details)
	}
	if e.OrganizationID == nil || *e.OrganizationID != a.acme.ID {
		t.Errorf("la exportación consta en la organización del usuario: %v", e.OrganizationID)
	}

	r.RecordExport(ctx, a.global, ExportRecord{Kind: "monthly_report", Format: "pdf", Rows: 3, Filters: map[string]string{"month": "2025-02"}})
	e = a.last(t, "export.monthly_report")
	requireActor(t, e, a.global)
	if e.OrganizationID != nil || details(t, e)["filters"].(map[string]any)["month"] != "2025-02" {
		t.Errorf("informe mensual: %+v (%s)", e, e.Details)
	}
	r.RecordExport(ctx, a.acmeAgent, ExportRecord{Kind: "tickets", Format: "csv"})
	if d := details(t, a.last(t, "export.tickets")); d["rows"] != float64(0) || len(d["filters"].(map[string]any)) != 0 {
		t.Errorf("sin filtros: %v", d)
	}
}

func TestEverythingAuditedBelongsToTheRightOrganization(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	tkA := a.create(t, a.acmeCustomer, "En Acme")
	tkG := a.create(t, a.globexCustomer, "En Globex")
	_, _ = a.tickets.ChangeStatus(ctx, a.globexAgent, tkG.ID, models.StatusClosed)
	_, _ = a.tickets.ChangeStatus(ctx, a.global, tkA.ID, models.StatusClosed) // el global actúa en Acme

	acme, _ := a.audit.List(ctx, a.acmeAdmin, AuditQuery{})
	for _, e := range acme.Items {
		if e.OrganizationID == nil || *e.OrganizationID != a.acme.ID {
			t.Errorf("el administrador de Acme ve una entrada ajena: %+v", e)
		}
	}
	if acme.Total != 2 { // creación y cierre de «En Acme», este último hecho por el administrador global
		t.Errorf("entradas de Acme: %d", acme.Total)
	}
	globex, _ := a.audit.List(ctx, a.globexAdmin, AuditQuery{})
	if globex.Total != 2 {
		t.Errorf("entradas de Globex: %d", globex.Total)
	}
	all, _ := a.audit.List(ctx, a.global, AuditQuery{})
	if all.Total != 4 {
		t.Errorf("el global ve todas: %d", all.Total)
	}
	// Se ve quién actuó: el administrador global aparece en el registro de Acme.
	foundGlobal := false
	for _, e := range acme.Items {
		foundGlobal = foundGlobal || (e.ActorID != nil && *e.ActorID == a.global.ID)
	}
	if !foundGlobal {
		t.Error("las acciones del administrador global en una organización constan en su registro")
	}
}

func TestAuditTimestampsFollowTheClock(t *testing.T) {
	a := newAudited(t)
	a.create(t, a.acmeCustomer, "Uno")
	a.clock.Advance(26 * time.Hour)
	a.create(t, a.acmeCustomer, "Dos")
	evs := a.events(t)
	if len(evs) != 2 || evs[1].CreatedAt.Sub(evs[0].CreatedAt) != 26*time.Hour {
		t.Errorf("fechas: %v / %v", evs[0].CreatedAt, evs[1].CreatedAt)
	}
}
