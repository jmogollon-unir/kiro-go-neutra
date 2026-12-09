package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"ticketflow/internal/models"
	"ticketflow/internal/repositories"
	"ticketflow/internal/reqctx"
)

// syncBuf es un búfer seguro para escribir desde varias goroutines (el log).
type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// audited es un escenario de tickets con la auditoría y las notificaciones conectadas a todos los servicios.
type audited struct {
	*tkWorld
	audit     *AuditService
	notify    *NotificationService
	auditRepo *repositories.AuditRepository
	logs      *syncBuf
}

func newAudited(t *testing.T) *audited {
	t.Helper()
	w := newTkWorld(t)
	logs := &syncBuf{}
	log := slog.New(slog.NewJSONHandler(logs, nil))
	a := &audited{tkWorld: w, logs: logs}
	a.auditRepo = repositories.NewAuditRepository(w.db, 0)
	a.audit = NewAuditService(a.auditRepo, w.clock.Now, log)
	a.notify = NewNotificationService(repositories.NewNotificationRepository(w.db, 0), w.users, w.mail, "https://tickets.example.com", w.clock.Now, log)
	w.svc.WithAudit(a.audit)
	w.orgs.WithAudit(a.audit)
	w.members.WithAudit(a.audit).WithNotifier(a.notify)
	w.tickets.WithAudit(a.audit).WithNotifier(a.notify)
	return a
}

func (a *audited) reportService(max int) *ReportService {
	return NewReportService(a.tickets, max).WithAudit(a.audit)
}

// events devuelve todas las entradas de auditoría, de la más antigua a la más reciente.
func (a *audited) events(t *testing.T) []*models.AuditEvent {
	t.Helper()
	list, _, err := a.auditRepo.List(context.Background(), models.AuditFilter{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func (a *audited) actions(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, e := range a.events(t) {
		out = append(out, e.Action)
	}
	return out
}

// last devuelve la última entrada y comprueba que su acción es la esperada.
func (a *audited) last(t *testing.T, action string) *models.AuditEvent {
	t.Helper()
	evs := a.events(t)
	if len(evs) == 0 {
		t.Fatalf("no hay entradas; se esperaba %s", action)
	}
	e := evs[len(evs)-1]
	if e.Action != action {
		t.Fatalf("la última acción es %s, se esperaba %s (todas: %v)", e.Action, action, a.actions(t))
	}
	return e
}

func details(t *testing.T, e *models.AuditEvent) map[string]any {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(e.Details, &d); err != nil {
		t.Fatalf("details no es un objeto JSON: %s (%v)", e.Details, err)
	}
	return d
}

func requireActor(t *testing.T, e *models.AuditEvent, u *models.User) {
	t.Helper()
	if e.ActorID == nil || *e.ActorID != u.ID || e.ActorEmail != u.Email || e.ActorName != u.Name {
		t.Errorf("usuario de la entrada: id=%v email=%q nombre=%q; se esperaba %d %q %q", e.ActorID, e.ActorEmail, e.ActorName, u.ID, u.Email, u.Name)
	}
}

// ---------- Escribir ----------

func TestAuditRecordStoresEverything(t *testing.T) {
	a := newAudited(t)
	ctx := reqctx.With(context.Background(), &reqctx.Info{ID: "req-42", IP: "203.0.113.9"})
	a.clock.Advance(90 * time.Minute)

	a.audit.Record(ctx, AuditEntry{
		Actor: a.acmeAgent, OrganizationID: &a.acme.ID, Action: models.ActionTicketUpdate,
		EntityType: models.EntityTicket, EntityID: idPtr(77),
		Details: map[string]any{"changes": map[string]any{"title": map[string]any{"from": "a", "to": "b"}}, "n": 3},
	})
	e := a.last(t, "ticket.update")
	requireActor(t, e, a.acmeAgent)
	if !e.CreatedAt.Equal(a.clock.Now()) || e.OrganizationID == nil || *e.OrganizationID != a.acme.ID || e.EntityType != "ticket" ||
		e.EntityID == nil || *e.EntityID != 77 || e.IP != "203.0.113.9" || e.RequestID != "req-42" {
		t.Errorf("entrada: %+v", e)
	}
	d := details(t, e)
	if d["n"] != float64(3) || d["changes"].(map[string]any)["title"].(map[string]any)["to"] != "b" {
		t.Errorf("datos: %s", e.Details)
	}
}

func TestAuditRecordWithoutActorOrRequestContext(t *testing.T) {
	a := newAudited(t)
	a.audit.Record(context.Background(), AuditEntry{Action: models.ActionOrgCreate})
	e := a.last(t, "org.create")
	if e.ActorID != nil || e.ActorEmail != "" || e.IP != "" || e.RequestID != "" || string(e.Details) != "{}" {
		t.Errorf("entrada sin actor ni petición: %+v (%s)", e, e.Details)
	}
}

func TestAuditRecordTruncatesUnserializableOrHugeDetails(t *testing.T) {
	a := newAudited(t)
	a.audit.Record(context.Background(), AuditEntry{Action: models.ActionLogin, Details: map[string]any{"canal": make(chan int)}})
	if d := details(t, a.last(t, "auth.login")); d["truncated"] != true {
		t.Errorf("datos no serializables: %v", d)
	}
	a.audit.Record(context.Background(), AuditEntry{Action: models.ActionLogin, Details: map[string]any{"enorme": strings.Repeat("x", maxDetailsBytes+1)}})
	e := a.last(t, "auth.login")
	if d := details(t, e); d["truncated"] != true || len(e.Details) > 100 {
		t.Errorf("datos demasiado grandes: %s", e.Details)
	}
	if !strings.Contains(a.logs.String(), "demasiado grandes") {
		t.Error("debe quedar un aviso en el log")
	}
}

type failingAuditStore struct{}

func (failingAuditStore) Create(context.Context, *models.AuditEvent) error {
	return errors.New("disco lleno")
}
func (failingAuditStore) List(context.Context, models.AuditFilter) ([]*models.AuditEvent, int, error) {
	return nil, 0, errors.New("disco lleno")
}

func TestAuditFailureIsLoggedButDoesNotBreakTheAction(t *testing.T) {
	w := newTkWorld(t)
	logs := &syncBuf{}
	broken := NewAuditService(failingAuditStore{}, w.clock.Now, slog.New(slog.NewJSONHandler(logs, nil)))
	w.tickets.WithAudit(broken)
	w.svc.WithAudit(broken)

	tk, err := w.tickets.Create(reqctx.With(context.Background(), &reqctx.Info{ID: "req-9"}), w.acmeCustomer, CreateTicketInput{Title: "T", Description: "d"})
	if err != nil || tk == nil {
		t.Fatalf("el ticket debe crearse aunque falle la auditoría: (%v, %v)", tk, err)
	}
	if _, err := w.svc.Login(context.Background(), "agent@acme.test", pw); err != nil {
		t.Errorf("el inicio de sesión debe funcionar: %v", err)
	}
	out := logs.String()
	if !strings.Contains(out, "no se pudo guardar la entrada de auditoría") || !strings.Contains(out, "disco lleno") ||
		!strings.Contains(out, `"action":"ticket.create"`) || !strings.Contains(out, `"request_id":"req-9"`) {
		t.Errorf("el fallo debe quedar en el log con la acción y la petición:\n%s", out)
	}
}

// ---------- Consultar ----------

func TestAuditListIsOnlyForAdministrators(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	a.audit.Record(ctx, AuditEntry{Actor: a.acmeAgent, OrganizationID: &a.acme.ID, Action: models.ActionLogin})

	cases := []struct {
		name  string
		actor *models.User
		ok    bool
	}{
		{"administrador global", a.global, true},
		{"administrador de organización", a.acmeAdmin, true},
		{"agente", a.acmeAgent, false},
		{"cliente", a.acmeCustomer, false},
		{"cliente sin organización", a.selfAdded, false},
		{"sin usuario", nil, false},
		{"administrador de organización sin organización", &models.User{ID: 99, Role: models.RoleOrgAdmin}, false},
	}
	for _, c := range cases {
		page, err := a.audit.List(ctx, c.actor, AuditQuery{})
		if c.ok != (err == nil) || (!c.ok && !errors.Is(err, ErrForbidden)) {
			t.Errorf("%s: (%v, %v)", c.name, page, err)
		}
	}
	// Ni siquiera quien aparece en el registro puede leerlo.
	if _, err := a.audit.List(ctx, a.acmeAgent, AuditQuery{ActorID: idPtr(a.acmeAgent.ID)}); !errors.Is(err, ErrForbidden) {
		t.Errorf("un agente no puede consultar sus propias entradas: %v", err)
	}
}

func TestAuditListScopeByOrganization(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	add := func(action string, org *int64, actor *models.User) {
		a.clock.Advance(time.Minute)
		a.audit.Record(ctx, AuditEntry{Actor: actor, OrganizationID: org, Action: action})
	}
	add(models.ActionLogin, &a.acme.ID, a.acmeAgent)
	add(models.ActionTicketCreate, &a.acme.ID, a.acmeCustomer)
	add(models.ActionTicketCreate, &a.globex.ID, a.globexAdmin)
	add(models.ActionLogin, nil, a.global)

	count := func(actor *models.User, q AuditQuery) (int, error) {
		page, err := a.audit.List(ctx, actor, q)
		if err != nil {
			return 0, err
		}
		return page.Total, nil
	}
	for name, c := range map[string]struct {
		actor *models.User
		q     AuditQuery
		want  int
		err   error
	}{
		"global: todo, también lo que no tiene organización": {a.global, AuditQuery{}, 4, nil},
		"global: solo Globex":                    {a.global, AuditQuery{OrganizationID: &a.globex.ID}, 1, nil},
		"administrador de Acme: solo lo de Acme": {a.acmeAdmin, AuditQuery{}, 2, nil},
		"administrador de Acme indicando Acme":   {a.acmeAdmin, AuditQuery{OrganizationID: &a.acme.ID}, 2, nil},
		"administrador de Acme pide Globex":      {a.acmeAdmin, AuditQuery{OrganizationID: &a.globex.ID}, 0, ErrNotFound},
		"administrador de Globex":                {a.globexAdmin, AuditQuery{}, 1, nil},
		"filtros no amplían el ámbito":           {a.acmeAdmin, AuditQuery{ActorID: idPtr(a.globexAdmin.ID)}, 0, nil},
		"acción de otra organización":            {a.acmeAdmin, AuditQuery{Action: "ticket.create", ActorID: idPtr(a.globexAdmin.ID)}, 0, nil},
	} {
		got, err := count(c.actor, c.q)
		if !isErr(err, c.err) || got != c.want {
			t.Errorf("%s: (%d, %v), se esperaban (%d, %v)", name, got, err, c.want, c.err)
		}
	}
}

func TestAuditListFiltersOrderAndPagination(t *testing.T) {
	a := newAudited(t)
	ctx := context.Background()
	for i, action := range []string{models.ActionLogin, models.ActionTicketCreate, models.ActionTicketStatus, models.ActionUserRoleChange, models.ActionLogout} {
		a.clock.Advance(time.Hour)
		a.audit.Record(ctx, AuditEntry{Actor: a.acmeAgent, OrganizationID: &a.acme.ID, Action: action, EntityType: models.EntityTicket, EntityID: idPtr(int64(i))})
	}
	list := func(q AuditQuery) []string {
		page, err := a.audit.List(ctx, a.global, q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		var out []string
		for _, e := range page.Items {
			out = append(out, e.Action)
		}
		return out
	}

	if got := list(AuditQuery{}); got[0] != "auth.logout" || got[4] != "auth.login" {
		t.Errorf("por defecto, lo más reciente primero: %v", got)
	}
	if got := list(AuditQuery{Dir: "ASC"}); got[0] != "auth.login" || got[4] != "auth.logout" {
		t.Errorf("dir=asc: %v", got)
	}
	if got := list(AuditQuery{Action: "ticket.*"}); len(got) != 2 || got[0] != "ticket.status_change" {
		t.Errorf("categoría: %v", got)
	}
	if got := list(AuditQuery{Action: "  auth.*  "}); len(got) != 2 {
		t.Errorf("categoría con espacios: %v", got)
	}
	if got := list(AuditQuery{Action: "ticket.create"}); len(got) != 1 {
		t.Errorf("acción exacta: %v", got)
	}
	if got := list(AuditQuery{EntityType: "ticket", EntityID: idPtr(2)}); len(got) != 1 || got[0] != "ticket.status_change" {
		t.Errorf("entidad: %v", got)
	}
	from, to := a.clock.Now().Add(-3*time.Hour), a.clock.Now().Add(-2*time.Hour)
	if got := list(AuditQuery{From: &from, To: &to}); len(got) != 2 {
		t.Errorf("rango de fechas: %v", got)
	}
	page, _ := a.audit.List(ctx, a.global, AuditQuery{Limit: 2, Offset: 1})
	if page.Total != 5 || len(page.Items) != 2 || page.Limit != 2 || page.Offset != 1 ||
		page.Items[0].Action != "user.role_change" || page.Items[1].Action != "ticket.status_change" {
		t.Errorf("página: %+v", page)
	}
	if page, _ = a.audit.List(ctx, a.global, AuditQuery{}); page.Limit != 50 || page.Offset != 0 {
		t.Errorf("valores por defecto: limit=%d offset=%d", page.Limit, page.Offset)
	}
	if page, _ = a.audit.List(ctx, a.global, AuditQuery{Limit: 100000, Offset: -3}); page.Limit != 200 || page.Offset != 0 {
		t.Errorf("límites: limit=%d offset=%d", page.Limit, page.Offset)
	}
}

func TestAuditListValidatesTheQuery(t *testing.T) {
	a := newAudited(t)
	now := a.clock.Now()
	before := now.Add(-time.Hour)
	for name, c := range map[string]struct {
		q     AuditQuery
		field string
	}{
		"acción desconocida":      {AuditQuery{Action: "ticket.explode"}, "action"},
		"categoría desconocida":   {AuditQuery{Action: "bogus.*"}, "action"},
		"solo el asterisco":       {AuditQuery{Action: "*"}, "action"},
		"asterisco sin categoría": {AuditQuery{Action: ".*"}, "action"},
		"comodín SQL":             {AuditQuery{Action: "%"}, "action"},
		"inyección":               {AuditQuery{Action: "x' OR 1=1 --"}, "action"},
		"entidad desconocida":     {AuditQuery{EntityType: "password"}, "entity_type"},
		"inyección en entidad":    {AuditQuery{EntityType: "ticket'; DROP TABLE audit_events; --"}, "entity_type"},
		"fechas invertidas":       {AuditQuery{From: &now, To: &before}, "from"},
		"sentido inválido":        {AuditQuery{Dir: "sideways"}, "dir"},
	} {
		if _, err := a.audit.List(context.Background(), a.global, c.q); fieldsOf(t, err)[c.field] == "" {
			t.Errorf("%s: se esperaba un error en %s: %v", name, c.field, err)
		}
	}
}
