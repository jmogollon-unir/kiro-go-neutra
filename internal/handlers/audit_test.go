package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
	"ticketflow/internal/templates"
)

// recAudit y recNotifs guardan lo que reciben los servicios y devuelven la página o el error indicados.
type recAudit struct {
	page  *models.Page[*models.AuditEvent]
	err   error
	calls int
	actor *models.User
	query services.AuditQuery
}

func (a *recAudit) List(_ context.Context, actor *models.User, q services.AuditQuery) (*models.Page[*models.AuditEvent], error) {
	a.calls++
	a.actor, a.query = actor, q
	if a.err != nil {
		return nil, a.err
	}
	if a.page != nil {
		return a.page, nil
	}
	return &models.Page[*models.AuditEvent]{Items: []*models.AuditEvent{}, Limit: 50}, nil
}

type recNotifs struct {
	err   error
	calls int
	user  *models.User
	query services.NotificationQuery
}

func (n *recNotifs) List(_ context.Context, u *models.User, q services.NotificationQuery) (*models.Page[*models.Notification], error) {
	n.calls++
	n.user, n.query = u, q
	if n.err != nil {
		return nil, n.err
	}
	return &models.Page[*models.Notification]{Items: []*models.Notification{{ID: 1, Kind: "ticket_assigned", Subject: "Asunto", Body: "Cuerpo", Status: "sent"}}, Limit: 50, Total: 1}, nil
}

var (
	adminUser = &models.User{ID: 1, Name: "Ana Admin", Role: models.RoleGlobalAdmin, Active: true, OrganizationActive: true}
	orgAdmin  = &models.User{ID: 2, Name: "Olga Org", Role: models.RoleOrgAdmin, OrganizationID: ptr(int64(1)), Active: true, OrganizationActive: true}
)

func ptr[T any](v T) *T { return &v }

func auditRouter(t *testing.T, user *models.User, au AuditService, nf NotificationService, logs io.Writer) http.Handler {
	t.Helper()
	renderer, err := templates.New()
	if err != nil {
		t.Fatal(err)
	}
	static, _ := templates.Static()
	h, err := NewRouter(Deps{
		Auth: userAuth{user: user},
		Orgs: stubOrgs{}, Members: stubMembers{}, Tickets: stubTickets{}, Reports: stubReports{}, Audit: au, Notifications: nf,
		Renderer: renderer, Static: static, Logger: slog.New(slog.NewJSONHandler(logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func values(t *testing.T, raw string) url.Values {
	t.Helper()
	v, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// ---------- Parseo de parámetros ----------

func TestParseAuditQueryReadsEveryParameter(t *testing.T) {
	q, err := parseAuditQuery(values(t, "action=ticket.*&user_id=7&entity_type=ticket&entity_id=12&organization_id=3&from=2025-02-01&to=2025-02-28&dir=asc&limit=20&offset=40"))
	if err != nil {
		t.Fatal(err)
	}
	if q.Action != "ticket.*" || q.EntityType != "ticket" || q.Dir != "asc" || q.Limit != 20 || q.Offset != 40 {
		t.Errorf("texto o paginación mal leídos: %+v", q)
	}
	if q.ActorID == nil || *q.ActorID != 7 || q.EntityID == nil || *q.EntityID != 12 || q.OrganizationID == nil || *q.OrganizationID != 3 {
		t.Errorf("identificadores mal leídos: %+v", q)
	}
	if q.From == nil || !q.From.Equal(time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("from: %v", q.From)
	}
	// Una fecha sin hora en «to» incluye todo ese día.
	if q.To == nil || !q.To.Equal(time.Date(2025, 2, 28, 23, 59, 59, 0, time.UTC)) {
		t.Errorf("to: %v", q.To)
	}
}

func TestParseAuditQueryDefaultsAndBlankValues(t *testing.T) {
	for _, raw := range []string{"", "action=&user_id=&from=&to=&limit=&offset=&dir=", "action=+++"} {
		q, err := parseAuditQuery(values(t, raw))
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if q.Action != "" || q.ActorID != nil || q.EntityID != nil || q.OrganizationID != nil || q.From != nil || q.To != nil || q.Limit != 0 || q.Offset != 0 {
			t.Errorf("%q: se esperaba la consulta vacía, hay %+v", raw, q)
		}
	}
}

func TestParseAuditQueryAcceptsRFC3339(t *testing.T) {
	q, err := parseAuditQuery(values(t, "from=2025-02-01T10:30:00%2B02:00&to=2025-02-01T12:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if !q.From.Equal(time.Date(2025, 2, 1, 8, 30, 0, 0, time.UTC)) || q.From.Location() != time.UTC {
		t.Errorf("from: %v", q.From)
	}
	// Con hora explícita, «to» no se amplía al final del día.
	if !q.To.Equal(time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("to: %v", q.To)
	}
}

func TestParseAuditQueryRejectsBadInput(t *testing.T) {
	cases := map[string]string{
		"foo=1":                "foo",
		"format=csv":           "format",
		"user_id=abc":          "user_id",
		"user_id=0":            "user_id",
		"user_id=-3":           "user_id",
		"entity_id=1.5":        "entity_id",
		"organization_id=x":    "organization_id",
		"from=ayer":            "from",
		"to=2025-13-01":        "to",
		"from=2025-02-30":      "from",
		"limit=-1":             "limit",
		"limit=diez":           "limit",
		"offset=-5":            "offset",
		"action=a&action=b":    "action",
		"user_id=1&user_id=2":  "user_id",
		"dir=asc&dir=desc":     "dir",
		"limit=1&limit=2":      "limit",
		"from=2025-01-01&from": "from",
	}
	for raw, param := range cases {
		_, err := parseAuditQuery(values(t, raw))
		var qe *queryError
		if !errors.As(err, &qe) {
			t.Errorf("%q: se esperaba un queryError, hay %v", raw, err)
			continue
		}
		if qe.Param != param && !strings.Contains(raw, qe.Param) {
			t.Errorf("%q: error sobre %q, se esperaba %q", raw, qe.Param, param)
		}
	}
}

func TestParseNotificationQuery(t *testing.T) {
	q, err := parseNotificationQuery(values(t, "kind=invitation&limit=5&offset=10"))
	if err != nil || q.Kind != "invitation" || q.Limit != 5 || q.Offset != 10 {
		t.Errorf("consulta: %+v, %v", q, err)
	}
	if q, err = parseNotificationQuery(values(t, "")); err != nil || q != (services.NotificationQuery{}) {
		t.Errorf("consulta vacía: %+v, %v", q, err)
	}
	for _, raw := range []string{"foo=1", "user_id=3", "email=a@b.c", "kind=a&kind=b", "limit=-1", "limit=x", "offset=-1", "offset=z"} {
		var qe *queryError
		if _, err := parseNotificationQuery(values(t, raw)); !errors.As(err, &qe) {
			t.Errorf("%q: se esperaba un queryError, hay %v", raw, err)
		}
	}
}

// ---------- API ----------

func TestAuditAndNotificationEndpointsRequireAToken(t *testing.T) {
	au, nf := &recAudit{}, &recNotifs{}
	h := auditRouter(t, adminUser, au, nf, io.Discard)
	for _, path := range []string{"/api/v1/audit", "/api/v1/notifications"} {
		r := do(h, "GET", path, "", nil)
		if r.Code != http.StatusUnauthorized || errorCode(t, r) != "missing_token" {
			t.Errorf("GET %s sin token: estado %d / %q", path, r.Code, errorCode(t, r))
		}
	}
	if au.calls != 0 || nf.calls != 0 {
		t.Error("los servicios no deben llamarse sin autenticación")
	}
}

func TestAuditAndNotificationEndpointsAreReadOnly(t *testing.T) {
	h := auditRouter(t, adminUser, &recAudit{}, &recNotifs{}, io.Discard)
	for _, path := range []string{"/api/v1/audit", "/api/v1/notifications", "/app/audit"} {
		for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
			if r := do(h, m, path, "{}", bearer); r.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: estado %d", m, path, r.Code)
			}
		}
	}
}

func TestAuditAPIPassesQueryAndActorToTheService(t *testing.T) {
	au := &recAudit{page: &models.Page[*models.AuditEvent]{
		Items: []*models.AuditEvent{{ID: 5, Action: models.ActionTicketCreate, EntityType: models.EntityTicket, ActorName: "Ana", Details: json.RawMessage(`{"title":"VPN"}`), CreatedAt: fixedNow}},
		Total: 1, Limit: 50,
	}}
	h := auditRouter(t, orgAdmin, au, &recNotifs{}, io.Discard)
	r := do(h, "GET", "/api/v1/audit?action=ticket.*&user_id=9&dir=asc&limit=5", "", bearer)
	if r.Code != http.StatusOK || !strings.HasPrefix(r.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("estado %d, tipo %q", r.Code, r.Header().Get("Content-Type"))
	}
	if au.actor == nil || au.actor.ID != orgAdmin.ID {
		t.Errorf("el servicio debe recibir al usuario autenticado: %+v", au.actor)
	}
	if au.query.Action != "ticket.*" || au.query.ActorID == nil || *au.query.ActorID != 9 || au.query.Dir != "asc" || au.query.Limit != 5 {
		t.Errorf("consulta: %+v", au.query)
	}
	var got struct {
		Items []struct {
			ID      int64           `json:"id"`
			Action  string          `json:"action"`
			Details json.RawMessage `json:"details"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil {
		t.Fatalf("JSON: %v: %s", err, r.Body.String())
	}
	if got.Total != 1 || len(got.Items) != 1 || got.Items[0].Action != "ticket.create" || string(got.Items[0].Details) != `{"title":"VPN"}` {
		t.Errorf("respuesta: %s", r.Body.String())
	}
}

func TestAuditAPIMapsServiceErrors(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{services.ErrForbidden, http.StatusForbidden, "forbidden"},
		{services.ErrNotFound, http.StatusNotFound, "not_found"},
		{&services.ValidationError{Fields: map[string]string{"action": "acción desconocida"}}, http.StatusBadRequest, "invalid_query"},
		{errors.New("sqlite: tabla audit_events rota"), http.StatusInternalServerError, "internal_error"},
	}
	for _, c := range cases {
		h := auditRouter(t, adminUser, &recAudit{err: c.err}, &recNotifs{err: c.err}, io.Discard)
		for _, path := range []string{"/api/v1/audit", "/api/v1/notifications"} {
			r := do(h, "GET", path, "", bearer)
			if r.Code != c.status || errorCode(t, r) != c.code {
				t.Errorf("%s con %v: estado %d / %q", path, c.err, r.Code, errorCode(t, r))
			}
			if strings.Contains(r.Body.String(), "sqlite") {
				t.Errorf("%s filtra el error interno: %s", path, r.Body.String())
			}
		}
	}
}

func TestInvalidAuditParametersNeverReachTheService(t *testing.T) {
	au, nf := &recAudit{}, &recNotifs{}
	h := auditRouter(t, adminUser, au, nf, io.Discard)
	for _, q := range []string{"foo=1", "user_id=abc", "from=ayer", "limit=-1", "action=a&action=b"} {
		r := do(h, "GET", "/api/v1/audit?"+q, "", bearer)
		if r.Code != http.StatusBadRequest || errorCode(t, r) != "invalid_query" {
			t.Errorf("audit ?%s: estado %d / %q", q, r.Code, errorCode(t, r))
		}
	}
	for _, q := range []string{"foo=1", "user_id=3", "limit=x"} {
		r := do(h, "GET", "/api/v1/notifications?"+q, "", bearer)
		if r.Code != http.StatusBadRequest || errorCode(t, r) != "invalid_query" {
			t.Errorf("notifications ?%s: estado %d / %q", q, r.Code, errorCode(t, r))
		}
	}
	if au.calls != 0 || nf.calls != 0 {
		t.Errorf("servicios llamados con parámetros inválidos: %d / %d", au.calls, nf.calls)
	}
	r := do(h, "GET", "/api/v1/audit?user_id=abc", "", bearer)
	if !strings.Contains(r.Body.String(), `"user_id"`) {
		t.Errorf("el error debe nombrar el parámetro: %s", r.Body.String())
	}
}

func TestNotificationsAPIUsesTheAuthenticatedUserOnly(t *testing.T) {
	nf := &recNotifs{}
	h := auditRouter(t, orgAdmin, &recAudit{}, nf, io.Discard)
	// No hay forma de pedir las notificaciones de otro usuario.
	if r := do(h, "GET", "/api/v1/notifications?user_id=99", "", bearer); r.Code != http.StatusBadRequest {
		t.Errorf("user_id debe rechazarse: estado %d", r.Code)
	}
	r := do(h, "GET", "/api/v1/notifications?kind=ticket_assigned&limit=3", "", bearer)
	if r.Code != http.StatusOK {
		t.Fatalf("estado %d: %s", r.Code, r.Body.String())
	}
	if nf.user == nil || nf.user.ID != orgAdmin.ID || nf.query.Kind != "ticket_assigned" || nf.query.Limit != 3 {
		t.Errorf("usuario %+v, consulta %+v", nf.user, nf.query)
	}
	// El destinatario interno no sale en el JSON.
	if strings.Contains(r.Body.String(), "user_id") || strings.Contains(r.Body.String(), "email") {
		t.Errorf("la respuesta expone datos internos: %s", r.Body.String())
	}
}

// ---------- Panel web ----------

func TestAuditPageRequiresLogin(t *testing.T) {
	au := &recAudit{}
	h := auditRouter(t, adminUser, au, &recNotifs{}, io.Discard)
	r := do(h, "GET", "/app/audit", "", nil)
	if r.Code != http.StatusSeeOther || r.Header().Get("Location") != "/app/login" || au.calls != 0 {
		t.Errorf("estado %d, Location %q, llamadas %d", r.Code, r.Header().Get("Location"), au.calls)
	}
}

func TestAuditPageShowsAccessDeniedForNonAdmins(t *testing.T) {
	h := auditRouter(t, &models.User{ID: 3, Name: "Agus Agente", Role: models.RoleAgent, OrganizationID: ptr(int64(1)), Active: true, OrganizationActive: true},
		&recAudit{err: services.ErrForbidden}, &recNotifs{}, io.Discard)
	r := do(h, "GET", "/app/audit", "", webCookie)
	if r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "Acceso denegado") {
		t.Errorf("estado %d: %s", r.Code, r.Body.String())
	}
	if strings.Contains(r.Body.String(), "Registro de las acciones") {
		t.Error("la página de auditoría no debe mostrarse")
	}
}

func TestAuditPageMapsNotFoundAndInternalErrors(t *testing.T) {
	h := auditRouter(t, adminUser, &recAudit{err: services.ErrNotFound}, &recNotifs{}, io.Discard)
	if r := do(h, "GET", "/app/audit?organization_id=99", "", webCookie); r.Code != http.StatusNotFound {
		t.Errorf("not found: estado %d", r.Code)
	}
	h = auditRouter(t, adminUser, &recAudit{err: errors.New("sqlite: rota")}, &recNotifs{}, io.Discard)
	r := do(h, "GET", "/app/audit", "", webCookie)
	if r.Code != http.StatusInternalServerError || strings.Contains(r.Body.String(), "sqlite") {
		t.Errorf("error interno: estado %d: %s", r.Code, r.Body.String())
	}
}

func TestAuditPageReportsInvalidSearchWithoutCallingTheService(t *testing.T) {
	au := &recAudit{}
	h := auditRouter(t, adminUser, au, &recNotifs{}, io.Discard)
	for _, q := range []string{"user_id=abc", "from=ayer", "foo=1", "limit=-4"} {
		r := do(h, "GET", "/app/audit?"+q, "", webCookie)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "Búsqueda no válida") {
			t.Errorf("?%s: estado %d", q, r.Code)
		}
	}
	if au.calls != 0 {
		t.Errorf("el servicio se llamó %d veces", au.calls)
	}
	// Un error de validación del servicio también se muestra en la página, con el formulario.
	h = auditRouter(t, adminUser, &recAudit{err: &services.ValidationError{Fields: map[string]string{"action": "acción desconocida"}}}, &recNotifs{}, io.Discard)
	r := do(h, "GET", "/app/audit?action=nada", "", webCookie)
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "Búsqueda no válida") || !strings.Contains(r.Body.String(), `name="action"`) {
		t.Errorf("validación del servicio: estado %d", r.Code)
	}
}

func sampleAuditPage(total, limit, offset int) *models.Page[*models.AuditEvent] {
	uid := int64(4)
	return &models.Page[*models.AuditEvent]{
		Items: []*models.AuditEvent{
			{ID: 9, CreatedAt: time.Date(2025, 3, 1, 10, 20, 30, 0, time.UTC), ActorID: &uid, ActorName: `<b>Eva</b>`, ActorEmail: "eva@x.test",
				OrganizationID: ptr(int64(2)), Action: models.ActionTicketAssign, EntityType: models.EntityTicket, EntityID: ptr(int64(31)),
				Details: json.RawMessage(`{"title":"<script>alert(1)</script>"}`), IP: "10.0.0.7"},
			{ID: 8, CreatedAt: time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC), Action: models.ActionLogin, Details: json.RawMessage(`{}`)},
		},
		Total: total, Limit: limit, Offset: offset,
	}
}

func TestAuditPageRendersEventsEscapedAndWithFilters(t *testing.T) {
	au := &recAudit{page: sampleAuditPage(2, 50, 0)}
	h := auditRouter(t, adminUser, au, &recNotifs{}, io.Discard)
	r := do(h, "GET", "/app/audit?action=ticket.*&user_id=4&entity_type=ticket&entity_id=31&from=2025-03-01&to=2025-03-02&dir=asc", "", webCookie)
	if r.Code != http.StatusOK {
		t.Fatalf("estado %d: %s", r.Code, r.Body.String())
	}
	body := r.Body.String()
	for _, want := range []string{"ticket #31", "01/03/2025 10:20:30", "10.0.0.7", "ticket.assign", "Sistema", "2 entrada(s) en total", "Org."} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q en la página", want)
		}
	}
	if strings.Contains(body, "<script>alert(1)") || strings.Contains(body, "<b>Eva</b>") {
		t.Errorf("la página no escapa los datos del evento:\n%s", body)
	}
	if !strings.Contains(body, `value="4"`) || !strings.Contains(body, `value="2025-03-01"`) || !strings.Contains(body, `<option value="asc" selected>`) {
		t.Errorf("el formulario no conserva los filtros:\n%s", body)
	}
	if au.query.Action != "ticket.*" || au.query.EntityID == nil || *au.query.EntityID != 31 || au.query.Dir != "asc" {
		t.Errorf("consulta: %+v", au.query)
	}
	if au.actor == nil || au.actor.ID != adminUser.ID {
		t.Errorf("actor: %+v", au.actor)
	}
}

func TestAuditPageOrganizationColumnIsOnlyForGlobalAdmins(t *testing.T) {
	global := do(auditRouter(t, adminUser, &recAudit{page: sampleAuditPage(2, 50, 0)}, &recNotifs{}, io.Discard), "GET", "/app/audit", "", webCookie)
	org := do(auditRouter(t, orgAdmin, &recAudit{page: sampleAuditPage(2, 50, 0)}, &recNotifs{}, io.Discard), "GET", "/app/audit", "", webCookie)
	if !strings.Contains(global.Body.String(), "<th>Org.</th>") {
		t.Error("el administrador global debe ver la columna de organización")
	}
	if org.Code != http.StatusOK || strings.Contains(org.Body.String(), "<th>Org.</th>") {
		t.Errorf("el administrador de organización no debe ver la columna (estado %d)", org.Code)
	}
}

func TestAuditPagePagerKeepsFilters(t *testing.T) {
	h := auditRouter(t, adminUser, &recAudit{page: sampleAuditPage(120, 50, 50)}, &recNotifs{}, io.Discard)
	r := do(h, "GET", "/app/audit?action=auth.*&offset=50", "", webCookie)
	body := r.Body.String()
	if !strings.Contains(body, `href="/app/audit?action=auth.%2A&amp;offset=0"`) && !strings.Contains(body, `href="/app/audit?action=auth.%2A&offset=0"`) {
		t.Errorf("enlace «Anterior» incorrecto:\n%s", body)
	}
	if !strings.Contains(body, "offset=100") || !strings.Contains(body, "Siguiente") {
		t.Errorf("falta el enlace «Siguiente»:\n%s", body)
	}
	// En la primera página no hay «Anterior», y en la última no hay «Siguiente».
	first := do(auditRouter(t, adminUser, &recAudit{page: sampleAuditPage(120, 50, 0)}, &recNotifs{}, io.Discard), "GET", "/app/audit", "", webCookie)
	if strings.Contains(first.Body.String(), "Anterior") || !strings.Contains(first.Body.String(), "Siguiente") {
		t.Error("primera página: enlaces incorrectos")
	}
	last := do(auditRouter(t, adminUser, &recAudit{page: sampleAuditPage(120, 50, 100)}, &recNotifs{}, io.Discard), "GET", "/app/audit?offset=100", "", webCookie)
	if strings.Contains(last.Body.String(), "Siguiente") || !strings.Contains(last.Body.String(), "Anterior") {
		t.Error("última página: enlaces incorrectos")
	}
}

func TestAuditPageEmptyResult(t *testing.T) {
	h := auditRouter(t, adminUser, &recAudit{}, &recNotifs{}, io.Discard)
	r := do(h, "GET", "/app/audit", "", webCookie)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "No hay entradas") {
		t.Errorf("estado %d: %s", r.Code, r.Body.String())
	}
	// El orden por defecto del formulario es el más reciente primero.
	if !strings.Contains(r.Body.String(), `<option value="desc" selected>`) {
		t.Error("el orden por defecto debe ser desc")
	}
}

func TestAuditOptionsCoverEveryActionAndCategory(t *testing.T) {
	opts := auditOptions()
	seen := map[string]bool{}
	for _, o := range opts {
		seen[o.Value] = true
		if o.Label == "" {
			t.Errorf("opción sin etiqueta: %+v", o)
		}
	}
	for _, a := range models.AuditActions {
		if !seen[a.Code] {
			t.Errorf("falta la acción %q", a.Code)
		}
	}
	for _, c := range models.AuditCategories {
		if !seen[c.Code+".*"] {
			t.Errorf("falta la categoría %q", c.Code)
		}
	}
}

// ---------- Middleware: X-Request-ID y log estructurado ----------

func logLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("la línea de log no es JSON: %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func TestRequestIDIsGeneratedAndReturned(t *testing.T) {
	h := auditRouter(t, adminUser, &recAudit{}, &recNotifs{}, io.Discard)
	a := do(h, "GET", "/app/login", "", nil).Header().Get("X-Request-ID")
	b := do(h, "GET", "/app/login", "", nil).Header().Get("X-Request-ID")
	if len(a) != 16 || len(b) != 16 || a == b {
		t.Errorf("identificadores: %q y %q", a, b)
	}
	// También en las respuestas de error y en la API.
	if id := do(h, "GET", "/api/v1/audit", "", nil).Header().Get("X-Request-ID"); id == "" {
		t.Error("falta X-Request-ID en un 401")
	}
	if id := do(h, "GET", "/no-existe", "", nil).Header().Get("X-Request-ID"); id == "" {
		t.Error("falta X-Request-ID en un 404")
	}
}

func TestRequestIDIsReusedOnlyWhenSafe(t *testing.T) {
	h := auditRouter(t, adminUser, &recAudit{}, &recNotifs{}, io.Discard)
	if got := do(h, "GET", "/app/login", "", map[string]string{"X-Request-ID": "proxy-abc.123_X"}).Header().Get("X-Request-ID"); got != "proxy-abc.123_X" {
		t.Errorf("un identificador válido debe conservarse: %q", got)
	}
	for _, bad := range []string{"con espacios", "a\"b", "<script>", strings.Repeat("a", 65), "ñandú", "a;b"} {
		got := do(h, "GET", "/app/login", "", map[string]string{"X-Request-ID": bad}).Header().Get("X-Request-ID")
		if got == bad || len(got) != 16 {
			t.Errorf("%q: se esperaba un identificador generado, hay %q", bad, got)
		}
	}
}

func TestRequestLogIsStructuredJSON(t *testing.T) {
	var logs bytes.Buffer
	h := auditRouter(t, adminUser, &recAudit{}, &recNotifs{}, &logs)
	req := httptest.NewRequest("GET", "/api/v1/audit?action=login&user_id=5", nil)
	req.RemoteAddr = "203.0.113.9:51234"
	req.Header.Set("Authorization", "Bearer token-secreto")
	req.Header.Set("X-Request-ID", "req-1")
	h.ServeHTTP(httptest.NewRecorder(), req)
	lines := logLines(t, &logs)
	if len(lines) != 1 {
		t.Fatalf("se esperaba una línea de log, hay %d: %s", len(lines), logs.String())
	}
	l := lines[0]
	want := map[string]any{"msg": "petición", "level": "INFO", "method": "GET", "path": "/api/v1/audit", "status": float64(200), "request_id": "req-1", "remote_ip": "203.0.113.9", "user_id": float64(adminUser.ID)}
	for k, v := range want {
		if l[k] != v {
			t.Errorf("%s = %v, se esperaba %v", k, l[k], v)
		}
	}
	if d, ok := l["duration_ms"].(float64); !ok || d < 0 {
		t.Errorf("duration_ms: %v", l["duration_ms"])
	}
	if l["time"] == nil {
		t.Error("falta la marca de tiempo")
	}
	for _, secret := range []string{"token-secreto", "action=login", "user_id=5"} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("el log contiene %q: %s", secret, logs.String())
		}
	}
}

func TestRequestLogUserIDFromCookieSession(t *testing.T) {
	var logs bytes.Buffer
	h := auditRouter(t, orgAdmin, &recAudit{}, &recNotifs{}, &logs)
	do(h, "GET", "/app/audit", "", webCookie)
	l := logLines(t, &logs)[0]
	if l["user_id"] != float64(orgAdmin.ID) || l["path"] != "/app/audit" {
		t.Errorf("línea: %v", l)
	}
	// Una petición anónima no lleva user_id.
	logs.Reset()
	do(h, "GET", "/app/login", "", nil)
	if _, ok := logLines(t, &logs)[0]["user_id"]; ok {
		t.Error("una petición anónima no debe registrar user_id")
	}
}

func TestRequestLogLevelFollowsStatus(t *testing.T) {
	cases := []struct {
		status int
		level  string
	}{{200, "INFO"}, {302, "INFO"}, {400, "WARN"}, {404, "WARN"}, {499, "WARN"}, {500, "ERROR"}, {503, "ERROR"}}
	for _, c := range cases {
		var logs bytes.Buffer
		inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(c.status) })
		withLogging(slog.New(slog.NewJSONHandler(&logs, nil)), inner).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/x", nil))
		if got := logLines(t, &logs)[0]["level"]; got != c.level {
			t.Errorf("estado %d: nivel %v, se esperaba %s", c.status, got, c.level)
		}
	}
	// Sin WriteHeader explícito el estado es 200.
	var logs bytes.Buffer
	withLogging(slog.New(slog.NewJSONHandler(&logs, nil)), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/x", nil))
	if l := logLines(t, &logs)[0]; l["status"] != float64(200) || l["level"] != "INFO" {
		t.Errorf("línea: %v", l)
	}
}

func TestLoggingWithoutRequestInfoStillWorks(t *testing.T) {
	var logs bytes.Buffer
	withLogging(slog.New(slog.NewJSONHandler(&logs, nil)), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/x", nil))
	l := logLines(t, &logs)[0]
	if _, ok := l["request_id"]; ok || l["path"] != "/x" {
		t.Errorf("línea: %v", l)
	}
}

func TestPanicLogCarriesTheRequestID(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	var h http.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("fallo grave") })
	h = withRecover(log, h)
	h = withLogging(log, h)
	h = withRequestInfo(h)
	rec := do(h, "GET", "/x", "", map[string]string{"X-Request-ID": "req-panic"})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("estado %d", rec.Code)
	}
	lines := logLines(t, &logs)
	if len(lines) != 2 {
		t.Fatalf("se esperaban el log del pánico y la línea de acceso: %v", lines)
	}
	if l := lines[0]; l["request_id"] != "req-panic" || l["level"] != "ERROR" || l["panic"] != "fallo grave" {
		t.Errorf("log del pánico: %v", l)
	}
	if l := lines[1]; l["request_id"] != "req-panic" || l["status"] != float64(500) || l["level"] != "ERROR" {
		t.Errorf("línea de acceso: %v", l)
	}
}

// El router real debe tener el mismo orden: el pánico de un handler deja el
// request_id en el log y la respuesta lleva X-Request-ID.
func TestRouterPanicIsLoggedWithRequestID(t *testing.T) {
	var logs bytes.Buffer
	renderer, _ := templates.New()
	static, _ := templates.Static()
	h, err := NewRouter(Deps{
		Auth: userAuth{user: adminUser}, Orgs: stubOrgs{}, Members: stubMembers{}, Tickets: stubTickets{}, Reports: stubReports{},
		Audit: panicAudit{}, Notifications: stubNotifications{}, Renderer: renderer, Static: static, Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := do(h, "GET", "/api/v1/audit", "", map[string]string{"Authorization": "Bearer t", "X-Request-ID": "req-9"})
	if rec.Code != http.StatusInternalServerError || rec.Header().Get("X-Request-ID") != "req-9" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("estado %d, cabeceras %v", rec.Code, rec.Header())
	}
	for _, l := range logLines(t, &logs) {
		if l["request_id"] != "req-9" {
			t.Errorf("línea sin request_id: %v", l)
		}
	}
}

type panicAudit struct{}

func (panicAudit) List(context.Context, *models.User, services.AuditQuery) (*models.Page[*models.AuditEvent], error) {
	panic("boom")
}

func TestFailedRequestIsLoggedWithWarnLevel(t *testing.T) {
	var logs bytes.Buffer
	h := auditRouter(t, adminUser, &recAudit{}, &recNotifs{}, &logs)
	do(h, "GET", "/api/v1/audit", "", nil)
	l := logLines(t, &logs)[0]
	if l["status"] != float64(401) || l["level"] != "WARN" {
		t.Errorf("línea: %v", l)
	}
}

// ---------- Exportaciones ----------

func TestExportFiltersExcludeFormatAndFilename(t *testing.T) {
	got := exportFilters(values(t, "status=open&status=closed&q=+vpn+&format=pdf&filename=secreto&empty=&priority=high"))
	want := map[string]string{"status": "open,closed", "q": "vpn", "priority": "high"}
	if len(got) != len(want) {
		t.Fatalf("filtros: %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, se esperaba %q", k, got[k], v)
		}
	}
	if len(exportFilters(url.Values{})) != 0 {
		t.Error("sin parámetros no hay filtros")
	}
}

func TestExportsAreRecordedInTheAudit(t *testing.T) {
	rep := &recReports{tickets: sampleTicketsForExport()}
	h := exportRouter(t, rep, io.Discard)
	cases := []struct {
		path, kind, format string
		rows               int
	}{
		{"/api/v1/tickets/export?status=open&format=csv", "tickets", "csv", 2},
		{"/app/export/tickets?q=vpn&format=pdf&filename=x", "tickets", "pdf", 2},
		{"/api/v1/reports/monthly/export?month=2025-02&format=csv", "monthly_report", "csv", 0},
		{"/app/export/monthly?month=2025-02&format=csv", "monthly_report", "csv", 0},
	}
	for _, c := range cases {
		before := len(rep.recorded)
		hdr := bearer
		if strings.HasPrefix(c.path, "/app") {
			hdr = webCookie
		}
		if r := do(h, "GET", c.path, "", hdr); r.Code != http.StatusOK {
			t.Fatalf("%s: estado %d: %s", c.path, r.Code, r.Body.String())
		}
		if len(rep.recorded) != before+1 {
			t.Fatalf("%s: se esperaba una entrada de auditoría nueva", c.path)
		}
		got := rep.recorded[len(rep.recorded)-1]
		if got.Kind != c.kind || got.Format != c.format || got.Rows != c.rows {
			t.Errorf("%s: %+v", c.path, got)
		}
		if _, ok := got.Filters["format"]; ok {
			t.Errorf("%s: el formato no es un filtro", c.path)
		}
		if _, ok := got.Filters["filename"]; ok {
			t.Errorf("%s: el nombre del archivo no es un filtro", c.path)
		}
	}
	if got := rep.recorded[0].Filters["status"]; got != "open" {
		t.Errorf("filtros de la primera exportación: %v", rep.recorded[0].Filters)
	}
}

func TestFailedOrInvalidExportsAreNotRecorded(t *testing.T) {
	rep := &recReports{err: services.ErrForbidden}
	h := exportRouter(t, rep, io.Discard)
	do(h, "GET", "/api/v1/tickets/export", "", bearer)
	do(h, "GET", "/api/v1/reports/monthly/export", "", bearer)
	do(h, "GET", "/app/export/tickets", "", webCookie)
	rep2 := &recReports{tickets: sampleTicketsForExport()}
	h2 := exportRouter(t, rep2, io.Discard)
	do(h2, "GET", "/api/v1/tickets/export?format=exe", "", bearer)
	do(h2, "GET", "/api/v1/tickets/export?foo=1", "", bearer)
	if len(rep.recorded) != 0 || len(rep2.recorded) != 0 {
		t.Errorf("exportaciones fallidas auditadas: %v / %v", rep.recorded, rep2.recorded)
	}
}
