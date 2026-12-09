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
	"strings"
	"testing"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
	"ticketflow/internal/templates"
)

// stubAuth devuelve el mismo error en todas las operaciones.
type stubAuth struct{ err error }

func (s stubAuth) Register(context.Context, services.RegisterInput) (*models.User, error) {
	return nil, s.err
}
func (s stubAuth) Login(context.Context, string, string) (*services.LoginResult, error) {
	return nil, s.err
}
func (s stubAuth) Authenticate(context.Context, string) (*models.User, error) { return nil, s.err }
func (s stubAuth) Logout(context.Context, string) error                       { return s.err }
func (s stubAuth) RequestPasswordReset(context.Context, string) error         { return s.err }
func (s stubAuth) ResetPassword(context.Context, string, string, string) error {
	return s.err
}

// stubOrgs y stubMembers devuelven el mismo error en todas las operaciones.
type stubOrgs struct{ err error }

func (s stubOrgs) Create(context.Context, *models.User, string) (*models.Organization, error) {
	return nil, s.err
}
func (s stubOrgs) Get(context.Context, *models.User, int64) (*models.Organization, error) {
	return nil, s.err
}
func (s stubOrgs) List(context.Context, *models.User, int, int) (*models.Page[*models.Organization], error) {
	if s.err != nil {
		return nil, s.err
	}
	return &models.Page[*models.Organization]{Items: []*models.Organization{}}, nil
}
func (s stubOrgs) Deactivate(context.Context, *models.User, int64) (*models.Organization, error) {
	return nil, s.err
}

type stubMembers struct{ err error }

func (s stubMembers) Organization(context.Context, *models.User, int64) (*models.Organization, error) {
	return nil, s.err
}
func (s stubMembers) ListUsers(context.Context, *models.User, int64, int, int) (*models.Page[*models.User], error) {
	return nil, s.err
}
func (s stubMembers) Invite(context.Context, *models.User, int64, string, models.Role) (*models.Invitation, error) {
	return nil, s.err
}
func (s stubMembers) ChangeRole(context.Context, *models.User, int64, int64, models.Role) (*models.User, error) {
	return nil, s.err
}
func (s stubMembers) Deactivate(context.Context, *models.User, int64, int64) (*models.User, error) {
	return nil, s.err
}
func (s stubMembers) Reactivate(context.Context, *models.User, int64, int64) (*models.User, error) {
	return nil, s.err
}
func (s stubMembers) InspectInvitation(context.Context, string) (*models.InvitationInfo, error) {
	return nil, s.err
}
func (s stubMembers) AcceptInvitation(context.Context, string, string, string) (*models.User, error) {
	return nil, s.err
}

// stubTickets devuelve el mismo error en todas las operaciones.
type stubTickets struct{ err error }

func (s stubTickets) Create(context.Context, *models.User, services.CreateTicketInput) (*models.Ticket, error) {
	return nil, s.err
}
func (s stubTickets) Get(context.Context, *models.User, int64) (*models.Ticket, error) {
	return nil, s.err
}
func (s stubTickets) List(context.Context, *models.User, services.TicketQuery) (*models.Page[*models.Ticket], error) {
	return nil, s.err
}
func (s stubTickets) Stats(context.Context, *models.User, services.TicketQuery) (*models.TicketStats, error) {
	return nil, s.err
}
func (s stubTickets) Update(context.Context, *models.User, int64, services.UpdateTicketInput) (*models.Ticket, error) {
	return nil, s.err
}
func (s stubTickets) ChangeStatus(context.Context, *models.User, int64, models.TicketStatus) (*models.Ticket, error) {
	return nil, s.err
}
func (s stubTickets) Assign(context.Context, *models.User, int64, int64) (*models.Ticket, error) {
	return nil, s.err
}
func (s stubTickets) Unassign(context.Context, *models.User, int64) (*models.Ticket, error) {
	return nil, s.err
}
func (s stubTickets) Delete(context.Context, *models.User, int64) error { return s.err }
func (s stubTickets) AssignableAgents(context.Context, *models.User, int64) ([]*models.User, error) {
	return nil, s.err
}

// stubReports devuelve el mismo error en todas las operaciones.
type stubReports struct{ err error }

func (s stubReports) ExportTickets(context.Context, *models.User, services.TicketQuery) ([]*models.Ticket, error) {
	return []*models.Ticket{}, s.err
}
func (s stubReports) MonthlyReport(context.Context, *models.User, services.MonthlyQuery) (*models.MonthlyReport, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &models.MonthlyReport{Month: "2025-02", Agents: []models.MonthlyAgentRow{}}, nil
}
func (s stubReports) RecordExport(context.Context, *models.User, services.ExportRecord) {}
func (s stubReports) MaxRows() int                                                      { return 100 }

// stubAudit y stubNotifications devuelven una página vacía o el error indicado.
type stubAudit struct{ err error }

func (s stubAudit) List(context.Context, *models.User, services.AuditQuery) (*models.Page[*models.AuditEvent], error) {
	if s.err != nil {
		return nil, s.err
	}
	return &models.Page[*models.AuditEvent]{Items: []*models.AuditEvent{}, Limit: 50}, nil
}

type stubNotifications struct{ err error }

func (s stubNotifications) List(context.Context, *models.User, services.NotificationQuery) (*models.Page[*models.Notification], error) {
	if s.err != nil {
		return nil, s.err
	}
	return &models.Page[*models.Notification]{Items: []*models.Notification{}, Limit: 50}, nil
}

func newRouter(t *testing.T, auth AuthService) (http.Handler, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	renderer, err := templates.New()
	if err != nil {
		t.Fatal(err)
	}
	static, err := templates.Static()
	if err != nil {
		t.Fatal(err)
	}
	var adminErr error
	if sa, ok := auth.(stubAuth); ok {
		adminErr = sa.err
	}
	h, err := NewRouter(Deps{
		Auth: auth, Orgs: stubOrgs{err: adminErr}, Members: stubMembers{err: adminErr}, Tickets: stubTickets{err: adminErr}, Reports: stubReports{err: adminErr}, Audit: stubAudit{err: adminErr}, Notifications: stubNotifications{err: adminErr}, Renderer: renderer, Static: static,
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return h, &logs
}

func do(h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e apiError
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("cuerpo no es un error JSON: %q", rec.Body.String())
	}
	return e.Error.Code
}

func TestNewRouterRequiresDependencies(t *testing.T) {
	if _, err := NewRouter(Deps{}); err == nil {
		t.Error("se esperaba un error por dependencias ausentes")
	}
}

func TestAPIServiceErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{services.ErrEmailTaken, http.StatusConflict, "email_taken"},
		{services.ErrInvalidCredentials, http.StatusUnauthorized, "invalid_credentials"},
		{services.ErrInvalidResetCode, http.StatusBadRequest, "invalid_reset_code"},
		{&services.ValidationError{Fields: map[string]string{"email": "mal"}}, http.StatusUnprocessableEntity, "validation_error"},
		{errors.New("conexión rota con la base de datos en 10.0.0.5"), http.StatusInternalServerError, "internal_error"},
	}
	for _, c := range cases {
		h, _ := newRouter(t, stubAuth{err: c.err})
		rec := do(h, "POST", "/api/v1/auth/login", `{"email":"a@x.test","password":"x"}`, nil)
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("%v: estado %d / código %q, se esperaba %d / %q", c.err, rec.Code, errorCode(t, rec), c.status, c.code)
		}
	}
}

func TestInternalErrorsAreNotLeakedToClients(t *testing.T) {
	secret := "conexión rota con la base de datos en 10.0.0.5"
	h, logs := newRouter(t, stubAuth{err: errors.New(secret)})

	api := do(h, "POST", "/api/v1/auth/login", `{"email":"a@x.test","password":"x"}`, nil)
	web := do(h, "POST", "/app/login", "email=a%40x.test&password=x", map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	for name, rec := range map[string]*httptest.ResponseRecorder{"api": api, "web": web} {
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("%s: estado %d, se esperaba 500", name, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "10.0.0.5") {
			t.Errorf("%s: el cuerpo filtra el error interno: %s", name, rec.Body.String())
		}
	}
	if !strings.Contains(logs.String(), "10.0.0.5") {
		t.Error("el error interno debe quedar en el log")
	}
}

func TestInvalidTokenReturns401WithChallenge(t *testing.T) {
	h, _ := newRouter(t, stubAuth{err: services.ErrInvalidToken})
	rec := do(h, "GET", "/api/v1/auth/me", "", map[string]string{"Authorization": "Bearer abc"})
	if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "invalid_token" {
		t.Errorf("estado %d, código %q", rec.Code, errorCode(t, rec))
	}
	if !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
		t.Errorf("falta WWW-Authenticate: %q", rec.Header().Get("WWW-Authenticate"))
	}
}

func TestMissingOrMalformedAuthorizationHeader(t *testing.T) {
	h, _ := newRouter(t, stubAuth{})
	for _, header := range []string{"", "Bearer", "Bearer   ", "Basic dXNlcjpwYXNz", "abc"} {
		headers := map[string]string{}
		if header != "" {
			headers["Authorization"] = header
		}
		for _, route := range [][2]string{{"GET", "/api/v1/auth/me"}, {"POST", "/api/v1/auth/logout"}} {
			rec := do(h, route[0], route[1], "", headers)
			if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "missing_token" {
				t.Errorf("%s %s con %q: estado %d, código %q", route[0], route[1], header, rec.Code, errorCode(t, rec))
			}
		}
	}
}

func TestBearerSchemeIsCaseInsensitive(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "bEaReR token-123")
	if tok, ok := bearerToken(r); !ok || tok != "token-123" {
		t.Errorf("bearerToken = (%q, %v)", tok, ok)
	}
}

func TestDecodeJSONRejectsBadBodies(t *testing.T) {
	h, _ := newRouter(t, stubAuth{err: services.ErrInvalidCredentials})
	cases := []struct {
		name, body string
		status     int
		code       string
	}{
		{"vacío", ``, http.StatusBadRequest, "invalid_json"},
		{"no es JSON", `hola`, http.StatusBadRequest, "invalid_json"},
		{"campo desconocido", `{"email":"a@x.test","password":"x","role":"global_admin"}`, http.StatusBadRequest, "invalid_json"},
		{"tipo incorrecto", `{"email":5}`, http.StatusBadRequest, "invalid_json"},
		{"dos objetos", `{"email":"a@x.test"}{"email":"b@x.test"}`, http.StatusBadRequest, "invalid_json"},
		{"datos tras el objeto", `{"email":"a@x.test"} basura`, http.StatusBadRequest, "invalid_json"},
		{"demasiado grande", `{"email":"` + strings.Repeat("a", maxBodyBytes) + `"}`, http.StatusRequestEntityTooLarge, "body_too_large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(h, "POST", "/api/v1/auth/login", c.body, nil)
			if rec.Code != c.status || errorCode(t, rec) != c.code {
				t.Errorf("estado %d / código %q, se esperaba %d / %q", rec.Code, errorCode(t, rec), c.status, c.code)
			}
		})
	}
}

func TestWrongMethodReturns405(t *testing.T) {
	h, _ := newRouter(t, stubAuth{})
	for _, route := range [][2]string{
		{"GET", "/api/v1/auth/login"},
		{"POST", "/api/v1/auth/me"},
		{"GET", "/api/v1/auth/password/reset"},
		{"GET", "/app/logout"},
	} {
		if rec := do(h, route[0], route[1], "", nil); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: estado %d, se esperaba 405", route[0], route[1], rec.Code)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	h, _ := newRouter(t, stubAuth{})
	rec := do(h, "GET", "/app/login", "", nil)
	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, se esperaba %q", header, got, want)
		}
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Errorf("CSP = %q", rec.Header().Get("Content-Security-Policy"))
	}
	if cc := do(h, "GET", "/app/static/style.css", "", nil).Header().Get("Cache-Control"); cc == "no-store" {
		t.Error("los archivos estáticos no deben marcarse como no-store")
	}
}

func TestPanicIsRecoveredAs500(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	h := withRecover(log, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("fallo grave") }))
	rec := do(h, "GET", "/", "", nil)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "fallo grave") {
		t.Errorf("estado %d, cuerpo %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logs.String(), "fallo grave") {
		t.Error("el pánico debe registrarse")
	}
}

func TestLoggingDoesNotRecordQueryString(t *testing.T) {
	var logs bytes.Buffer
	h := withLogging(slog.New(slog.NewTextHandler(&logs, nil)), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "x")
	}))
	do(h, "GET", "/app/reset-password?email=ana@x.test&code=SECRETO", "", nil)
	out := logs.String()
	if strings.Contains(out, "SECRETO") || strings.Contains(out, "ana@x.test") {
		t.Errorf("el log contiene la query: %s", out)
	}
	if !strings.Contains(out, "status=418") || !strings.Contains(out, "path=/app/reset-password") {
		t.Errorf("el log no registra estado y ruta: %s", out)
	}
}

// ---------- Organizaciones y usuarios ----------

// userAuth autentica siempre al mismo usuario.
type userAuth struct {
	stubAuth
	user *models.User
}

func (a userAuth) Authenticate(context.Context, string) (*models.User, error) { return a.user, nil }

// recMembers guarda los parámetros de paginación que recibe el servicio.
type recMembers struct {
	stubMembers
	limit, offset int
	called        bool
}

func (m *recMembers) ListUsers(_ context.Context, _ *models.User, _ int64, limit, offset int) (*models.Page[*models.User], error) {
	m.called, m.limit, m.offset = true, limit, offset
	return &models.Page[*models.User]{Items: []*models.User{}, Limit: limit, Offset: offset}, nil
}

func adminRouter(t *testing.T, orgs OrganizationService, members MembershipService) http.Handler {
	t.Helper()
	return fullRouter(t, orgs, members, stubTickets{})
}

// routerWithTickets crea un router cuyo usuario autenticado es un administrador global.
func routerWithTickets(t *testing.T, tk TicketService) http.Handler {
	t.Helper()
	return fullRouter(t, stubOrgs{}, stubMembers{}, tk)
}

func fullRouter(t *testing.T, orgs OrganizationService, members MembershipService, tk TicketService) http.Handler {
	t.Helper()
	renderer, err := templates.New()
	if err != nil {
		t.Fatal(err)
	}
	static, _ := templates.Static()
	h, err := NewRouter(Deps{
		Auth: userAuth{user: &models.User{ID: 1, Role: models.RoleGlobalAdmin, Active: true, OrganizationActive: true}},
		Orgs: orgs, Members: members, Tickets: tk, Reports: stubReports{}, Audit: stubAudit{}, Notifications: stubNotifications{}, Renderer: renderer, Static: static,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

var bearer = map[string]string{"Authorization": "Bearer token"}

func TestAdminErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{services.ErrForbidden, http.StatusForbidden, "forbidden"},
		{services.ErrNotFound, http.StatusNotFound, "not_found"},
		{services.ErrOrganizationNameTaken, http.StatusConflict, "organization_exists"},
		{services.ErrOrganizationInactive, http.StatusConflict, "organization_inactive"},
		{services.ErrSelfModification, http.StatusConflict, "self_modification"},
		{services.ErrEmailTaken, http.StatusConflict, "email_taken"},
		{services.ErrInvalidInvitation, http.StatusBadRequest, "invalid_invitation"},
		{services.ErrMailFailed, http.StatusBadGateway, "mail_failed"},
		{&services.ValidationError{Fields: map[string]string{"role": "mal"}}, http.StatusUnprocessableEntity, "validation_error"},
		{errors.New("fallo con 10.0.0.9"), http.StatusInternalServerError, "internal_error"},
	}
	routes := []struct{ method, path, body string }{
		{"POST", "/api/v1/organizations", `{"name":"X"}`},
		{"GET", "/api/v1/organizations", ""},
		{"GET", "/api/v1/organizations/1", ""},
		{"POST", "/api/v1/organizations/1/deactivate", ""},
		{"GET", "/api/v1/organizations/1/users", ""},
		{"POST", "/api/v1/organizations/1/invitations", `{"email":"a@x.test","role":"agent"}`},
		{"PUT", "/api/v1/organizations/1/users/2/role", `{"role":"agent"}`},
		{"POST", "/api/v1/organizations/1/users/2/deactivate", ""},
		{"POST", "/api/v1/organizations/1/users/2/reactivate", ""},
		{"POST", "/api/v1/invitations/accept", `{"token":"t","name":"N","password":"clave-larga-1"}`},
	}
	for _, c := range cases {
		h := adminRouter(t, stubOrgs{err: c.err}, stubMembers{err: c.err})
		for _, rt := range routes {
			rec := do(h, rt.method, rt.path, rt.body, bearer)
			if rec.Code != c.status || errorCode(t, rec) != c.code {
				t.Errorf("%s %s con %v: estado %d / %q, se esperaba %d / %q",
					rt.method, rt.path, c.err, rec.Code, errorCode(t, rec), c.status, c.code)
			}
			if strings.Contains(rec.Body.String(), "10.0.0.9") {
				t.Errorf("%s %s filtra el error interno", rt.method, rt.path)
			}
		}
	}
}

func TestAdminRoutesRequireBearerToken(t *testing.T) {
	h := adminRouter(t, stubOrgs{}, stubMembers{})
	for _, rt := range [][2]string{
		{"POST", "/api/v1/organizations"},
		{"GET", "/api/v1/organizations"},
		{"GET", "/api/v1/organizations/1"},
		{"POST", "/api/v1/organizations/1/deactivate"},
		{"GET", "/api/v1/organizations/1/users"},
		{"POST", "/api/v1/organizations/1/invitations"},
		{"PUT", "/api/v1/organizations/1/users/2/role"},
		{"POST", "/api/v1/organizations/1/users/2/deactivate"},
		{"POST", "/api/v1/organizations/1/users/2/reactivate"},
	} {
		rec := do(h, rt[0], rt[1], `{}`, nil)
		if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "missing_token" {
			t.Errorf("%s %s sin token: estado %d / %q", rt[0], rt[1], rec.Code, errorCode(t, rec))
		}
	}
}

func TestAcceptInvitationIsPublic(t *testing.T) {
	h := adminRouter(t, stubOrgs{}, stubMembers{err: services.ErrInvalidInvitation})
	rec := do(h, "POST", "/api/v1/invitations/accept", `{"token":"x","name":"N","password":"clave-larga-1"}`, nil)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("sin token de acceso debe llegar al servicio: estado %d", rec.Code)
	}
}

func TestInvalidPathIDsReturn404(t *testing.T) {
	h := adminRouter(t, stubOrgs{}, stubMembers{})
	for _, rt := range [][2]string{
		{"GET", "/api/v1/organizations/abc"},
		{"GET", "/api/v1/organizations/0"},
		{"GET", "/api/v1/organizations/-1"},
		{"GET", "/api/v1/organizations/99999999999999999999"},
		{"POST", "/api/v1/organizations/x/deactivate"},
		{"GET", "/api/v1/organizations/x/users"},
		{"POST", "/api/v1/organizations/x/invitations"},
		{"PUT", "/api/v1/organizations/1/users/abc/role"},
		{"POST", "/api/v1/organizations/1/users/0/deactivate"},
		{"POST", "/api/v1/organizations/1/users/-3/reactivate"},
	} {
		rec := do(h, rt[0], rt[1], `{"role":"agent"}`, bearer)
		if rec.Code != http.StatusNotFound || errorCode(t, rec) != "not_found" {
			t.Errorf("%s %s: estado %d / %q", rt[0], rt[1], rec.Code, errorCode(t, rec))
		}
	}
}

func TestPaginationParameters(t *testing.T) {
	rec := &recMembers{}
	h := adminRouter(t, stubOrgs{}, rec)

	if r := do(h, "GET", "/api/v1/organizations/1/users?limit=25&offset=50", "", bearer); r.Code != http.StatusOK || rec.limit != 25 || rec.offset != 50 {
		t.Errorf("estado %d, limit=%d offset=%d", r.Code, rec.limit, rec.offset)
	}
	rec.called = false
	if r := do(h, "GET", "/api/v1/organizations/1/users", "", bearer); r.Code != http.StatusOK || rec.limit != 0 || rec.offset != 0 {
		t.Errorf("sin parámetros: estado %d, limit=%d offset=%d", r.Code, rec.limit, rec.offset)
	}

	for _, q := range []string{"limit=abc", "limit=-1", "offset=-5", "offset=1.5", "limit=", "limit=1&offset=x"} {
		rec.called = false
		r := do(h, "GET", "/api/v1/organizations/1/users?"+q, "", bearer)
		wantOK := q == "limit="
		if wantOK != (r.Code == http.StatusOK) {
			t.Errorf("?%s: estado %d", q, r.Code)
		}
		if !wantOK && (r.Code != http.StatusBadRequest || errorCode(t, r) != "invalid_query" || rec.called) {
			t.Errorf("?%s: estado %d / %q, servicio llamado=%v", q, r.Code, errorCode(t, r), rec.called)
		}
	}
}

func TestAdminRoutesRejectWrongMethodsAndUnknownFields(t *testing.T) {
	h := adminRouter(t, stubOrgs{}, stubMembers{})
	for _, rt := range [][2]string{
		{"DELETE", "/api/v1/organizations/1"},
		{"GET", "/api/v1/organizations/1/deactivate"},
		{"POST", "/api/v1/organizations/1/users/2/role"},
		{"GET", "/api/v1/invitations/accept"},
	} {
		if rec := do(h, rt[0], rt[1], "", bearer); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: estado %d, se esperaba 405", rt[0], rt[1], rec.Code)
		}
	}
	// Un campo de más (por ejemplo "organization_id" al invitar) se rechaza.
	rec := do(h, "POST", "/api/v1/organizations/1/invitations", `{"email":"a@x.test","role":"agent","organization_id":2}`, bearer)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_json" {
		t.Errorf("campo desconocido: estado %d / %q", rec.Code, errorCode(t, rec))
	}
}

func TestLoginOfDisabledAccountReturns403(t *testing.T) {
	h, _ := newRouter(t, stubAuth{err: services.ErrAccountDisabled})
	rec := do(h, "POST", "/api/v1/auth/login", `{"email":"a@x.test","password":"x"}`, nil)
	if rec.Code != http.StatusForbidden || errorCode(t, rec) != "account_disabled" {
		t.Errorf("estado %d / %q", rec.Code, errorCode(t, rec))
	}
}

func TestWebAdminPagesRequireLogin(t *testing.T) {
	h := adminRouter(t, stubOrgs{}, stubMembers{})
	// userAuth acepta cualquier token, pero sin cookie no hay sesión.
	for _, path := range []string{"/app/users", "/app/organizations", "/app/organizations/1/users", "/app/organizations/1/invite"} {
		rec := do(h, "GET", path, "", nil)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/app/login" {
			t.Errorf("GET %s sin sesión: estado %d, Location %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
	form := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	for _, path := range []string{
		"/app/organizations", "/app/organizations/1/deactivate", "/app/organizations/1/invite",
		"/app/organizations/1/users/2/role", "/app/organizations/1/users/2/deactivate", "/app/organizations/1/users/2/reactivate",
	} {
		rec := do(h, "POST", path, "name=x", form)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/app/login" {
			t.Errorf("POST %s sin sesión: estado %d, Location %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestWebAdminErrorPages(t *testing.T) {
	cookie := map[string]string{"Cookie": "ticketflow_session=t"}
	cases := []struct {
		err    error
		status int
		text   string
	}{
		{services.ErrForbidden, http.StatusForbidden, "Acceso denegado"},
		{services.ErrNotFound, http.StatusNotFound, "No encontrado"},
	}
	for _, c := range cases {
		h := adminRouter(t, stubOrgs{err: c.err}, stubMembers{err: c.err})
		for _, path := range []string{"/app/organizations", "/app/organizations/1/users", "/app/organizations/1/invite"} {
			rec := do(h, "GET", path, "", cookie)
			if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.text) {
				t.Errorf("GET %s con %v: estado %d", path, c.err, rec.Code)
			}
		}
	}
	h := adminRouter(t, stubOrgs{}, stubMembers{})
	if rec := do(h, "GET", "/app/organizations/abc/users", "", cookie); rec.Code != http.StatusNotFound {
		t.Errorf("identificador no numérico: estado %d", rec.Code)
	}
	if rec := do(h, "GET", "/app/users", "", cookie); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/app/organizations" {
		t.Errorf("/app/users del administrador global: estado %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
}
