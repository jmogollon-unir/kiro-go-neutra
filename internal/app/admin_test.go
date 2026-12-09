package app

import (
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

type cred struct{ email, password string }

// Usuarios de fixtures/users.json.
var (
	global         = cred{"admin@ticketflow.test", "Admin-Global-2024"}
	acmeAdmin      = cred{"orgadmin@ticketflow.test", "Org-Admin-2024"}
	acmeAgent      = cred{"agente@ticketflow.test", "Agente-Soporte-2024"}
	acmeCustomer   = cred{"cliente@ticketflow.test", "Cliente-Demo-2024"}
	globexAdmin    = cred{"orgadmin.globex@ticketflow.test", "Globex-Admin-2024"}
	globexAgent    = cred{"agente.globex@ticketflow.test", "Globex-Agente-2024"}
	globexCustomer = cred{"cliente.globex@ticketflow.test", "Globex-Cliente-2024"}
)

const (
	acmeID   = 1 // primera organización de fixtures/organizations.json
	globexID = 2
)

var inviteLinkRE = regexp.MustCompile(`http://localhost:8080(/app/invitations/accept\?token=[^\s]+)`)

func (a *testApp) token(c cred) string { return a.login(c.email, c.password) }

func (a *testApp) orgPath(org int, rest string) string {
	return fmt.Sprintf("/api/v1/organizations/%d%s", org, rest)
}

// userID busca el identificador de un usuario de una organización por su correo.
func (a *testApp) userID(token string, org int, email string) int {
	a.t.Helper()
	status, raw := a.api("GET", a.orgPath(org, "/users?limit=200"), token, nil)
	if status != http.StatusOK {
		a.t.Fatalf("listar usuarios de %d: estado %d: %s", org, status, raw)
	}
	for _, it := range decode(a.t, raw)["items"].([]any) {
		u := it.(m)
		if u["email"] == email {
			return int(u["id"].(float64))
		}
	}
	a.t.Fatalf("%s no está en la organización %d", email, org)
	return 0
}

// inviteLink devuelve la ruta (con token) del último enlace enviado a la dirección.
func (a *testApp) inviteLink(to string) string {
	a.t.Helper()
	msgs := a.mail.SentTo(to)
	if len(msgs) == 0 {
		a.t.Fatalf("sin correos para %s", to)
	}
	match := inviteLinkRE.FindStringSubmatch(msgs[len(msgs)-1].Body)
	if match == nil {
		a.t.Fatalf("sin enlace en el correo: %q", msgs[len(msgs)-1].Body)
	}
	return match[1]
}

func (a *testApp) inviteToken(to string) string {
	link := a.inviteLink(to)
	return strings.TrimPrefix(link, "/app/invitations/accept?token=")
}

func errCode(t *testing.T, raw []byte) string {
	t.Helper()
	e, _ := decode(t, raw)["error"].(m)
	code, _ := e["code"].(string)
	return code
}

func expect(t *testing.T, what string, status int, raw []byte, wantStatus int, wantCode string) {
	t.Helper()
	if status != wantStatus || (wantCode != "" && errCode(t, raw) != wantCode) {
		t.Errorf("%s: estado %d (%s), se esperaba %d %s", what, status, raw, wantStatus, wantCode)
	}
}

// ---------- Fixtures ----------

func TestFixturesCreateOrganizationsWithMembers(t *testing.T) {
	a := newTestApp(t, testConfig())
	g := a.token(global)

	status, raw := a.api("GET", "/api/v1/organizations", g, nil)
	body := decode(t, raw)
	items := body["items"].([]any)
	if status != 200 || body["total"].(float64) != 2 || len(items) != 2 ||
		items[0].(m)["name"] != "Acme Soporte" || items[1].(m)["name"] != "Globex Industrial" {
		t.Fatalf("organizaciones: estado %d: %s", status, raw)
	}

	for org, want := range map[int][]string{
		acmeID:   {acmeAdmin.email, acmeAgent.email, acmeCustomer.email},
		globexID: {globexAdmin.email, globexAgent.email, globexCustomer.email},
	} {
		status, raw = a.api("GET", a.orgPath(org, "/users"), g, nil)
		users := decode(t, raw)["items"].([]any)
		if status != 200 || len(users) != 3 {
			t.Fatalf("usuarios de %d: estado %d: %s", org, status, raw)
		}
		got := map[string]bool{}
		for _, u := range users {
			got[u.(m)["email"].(string)] = true
			if u.(m)["active"] != true || int(u.(m)["organization_id"].(float64)) != org {
				t.Errorf("usuario inesperado: %v", u)
			}
		}
		for _, email := range want {
			if !got[email] {
				t.Errorf("falta %s en la organización %d", email, org)
			}
		}
	}

	status, raw = a.api("GET", "/api/v1/auth/me", g, nil)
	if me := decode(t, raw); status != 200 || me["organization_id"] != nil || me["role"] != "global_admin" {
		t.Errorf("el administrador global no pertenece a ninguna organización: %s", raw)
	}
}

// ---------- Organizaciones (API) ----------

func TestAPIOrganizationLifecycleAsGlobalAdmin(t *testing.T) {
	a := newTestApp(t, testConfig())
	g := a.token(global)

	status, raw := a.api("POST", "/api/v1/organizations", g, m{"name": "  Initech  "})
	org := decode(t, raw)
	if status != http.StatusCreated || org["name"] != "Initech" || org["active"] != true || org["id"] == nil {
		t.Fatalf("crear: estado %d: %s", status, raw)
	}
	id := int(org["id"].(float64))

	status, raw = a.api("GET", a.orgPath(id, ""), g, nil)
	if status != 200 || decode(t, raw)["name"] != "Initech" {
		t.Errorf("consultar: estado %d: %s", status, raw)
	}

	status, raw = a.api("POST", a.orgPath(id, "/deactivate"), g, nil)
	if status != 200 || decode(t, raw)["active"] != false {
		t.Errorf("desactivar: estado %d: %s", status, raw)
	}
	status, raw = a.api("POST", a.orgPath(id, "/deactivate"), g, nil)
	if status != 200 || decode(t, raw)["active"] != false {
		t.Errorf("desactivar es idempotente: estado %d: %s", status, raw)
	}
	status, raw = a.api("GET", a.orgPath(id, ""), g, nil)
	if decode(t, raw)["active"] != false {
		t.Errorf("la consulta debe mostrar la organización desactivada: %s", raw)
	}
	status, raw = a.api("GET", "/api/v1/organizations", g, nil)
	if decode(t, raw)["total"].(float64) != 3 {
		t.Errorf("la organización desactivada sigue en el listado: %s", raw)
	}
}

func TestAPIOrganizationErrorsAndPagination(t *testing.T) {
	a := newTestApp(t, testConfig())
	g := a.token(global)

	status, raw := a.api("POST", "/api/v1/organizations", g, m{"name": "acme soporte"})
	expect(t, "nombre duplicado", status, raw, http.StatusConflict, "organization_exists")
	status, raw = a.api("POST", "/api/v1/organizations", g, m{"name": "   "})
	expect(t, "nombre vacío", status, raw, http.StatusUnprocessableEntity, "validation_error")
	status, raw = a.api("POST", "/api/v1/organizations", g, m{"name": "X", "active": false})
	expect(t, "campo desconocido", status, raw, http.StatusBadRequest, "invalid_json")
	status, raw = a.api("GET", "/api/v1/organizations/999", g, nil)
	expect(t, "organización inexistente", status, raw, http.StatusNotFound, "not_found")
	status, raw = a.api("POST", "/api/v1/organizations/999/deactivate", g, nil)
	expect(t, "desactivar inexistente", status, raw, http.StatusNotFound, "not_found")
	status, raw = a.api("GET", "/api/v1/organizations/abc", g, nil)
	expect(t, "identificador no numérico", status, raw, http.StatusNotFound, "not_found")

	status, raw = a.api("GET", "/api/v1/organizations?limit=1&offset=1", g, nil)
	page := decode(t, raw)
	if status != 200 || len(page["items"].([]any)) != 1 || page["total"].(float64) != 2 ||
		page["items"].([]any)[0].(m)["name"] != "Globex Industrial" || page["limit"].(float64) != 1 || page["offset"].(float64) != 1 {
		t.Errorf("paginación: estado %d: %s", status, raw)
	}
	status, raw = a.api("GET", "/api/v1/organizations?limit=-1", g, nil)
	expect(t, "limit negativo", status, raw, http.StatusBadRequest, "invalid_query")
}

func TestAPIOrganizationEndpointsAreForbiddenForEveryoneButGlobalAdmin(t *testing.T) {
	a := newTestApp(t, testConfig())
	for name, c := range map[string]cred{"admin de organización": acmeAdmin, "agente": acmeAgent, "cliente": acmeCustomer} {
		tok := a.token(c)
		for _, rt := range []struct {
			method, path string
			body         any
		}{
			{"POST", "/api/v1/organizations", m{"name": "Intrusa"}},
			{"GET", "/api/v1/organizations", nil},
			{"GET", a.orgPath(acmeID, ""), nil},
			{"GET", a.orgPath(globexID, ""), nil},
			{"POST", a.orgPath(acmeID, "/deactivate"), nil},
		} {
			status, raw := a.api(rt.method, rt.path, tok, rt.body)
			if status != http.StatusForbidden || errCode(t, raw) != "forbidden" {
				t.Errorf("%s %s %s: estado %d (%s)", name, rt.method, rt.path, status, raw)
			}
		}
	}
	g := a.token(global)
	if _, raw := a.api("GET", "/api/v1/organizations", g, nil); decode(t, raw)["total"].(float64) != 2 {
		t.Error("una petición prohibida cambió las organizaciones")
	}
	if status, raw := a.api("GET", a.orgPath(acmeID, ""), g, nil); decode(t, raw)["active"] != true {
		t.Errorf("Acme debe seguir activa: %d %s", status, raw)
	}

	for _, path := range []string{"/api/v1/organizations", a.orgPath(acmeID, ""), a.orgPath(acmeID, "/users")} {
		status, raw := a.api("GET", path, "", nil)
		expect(t, "sin token "+path, status, raw, http.StatusUnauthorized, "missing_token")
	}
}

// ---------- Usuarios de una organización (API) ----------

func TestAPIUserListScopeByRole(t *testing.T) {
	a := newTestApp(t, testConfig())
	register := func(email string) string {
		status, raw := a.api("POST", "/api/v1/auth/register", "", m{"email": email, "name": "Libre", "password": "clave-larga-1"})
		if status != 201 {
			t.Fatalf("registro: %d %s", status, raw)
		}
		return a.login(email, "clave-larga-1")
	}
	cases := []struct {
		name   string
		token  string
		org    int
		status int
		code   string
	}{
		{"global en Acme", a.token(global), acmeID, 200, ""},
		{"global en Globex", a.token(global), globexID, 200, ""},
		{"global en inexistente", a.token(global), 999, 404, "not_found"},
		{"admin de Acme en Acme", a.token(acmeAdmin), acmeID, 200, ""},
		{"admin de Acme en Globex", a.token(acmeAdmin), globexID, 404, "not_found"},
		{"admin de Globex en Acme", a.token(globexAdmin), acmeID, 404, "not_found"},
		{"admin de Acme en inexistente", a.token(acmeAdmin), 999, 404, "not_found"},
		{"agente en su organización", a.token(acmeAgent), acmeID, 403, "forbidden"},
		{"agente en otra", a.token(acmeAgent), globexID, 403, "forbidden"},
		{"cliente en su organización", a.token(acmeCustomer), acmeID, 403, "forbidden"},
		{"usuario sin organización", register("libre@example.com"), acmeID, 403, "forbidden"},
	}
	for _, c := range cases {
		status, raw := a.api("GET", a.orgPath(c.org, "/users"), c.token, nil)
		expect(t, c.name, status, raw, c.status, c.code)
		if c.status == 200 {
			for _, u := range decode(t, raw)["items"].([]any) {
				if int(u.(m)["organization_id"].(float64)) != c.org {
					t.Errorf("%s: usuario de otra organización en el listado: %v", c.name, u)
				}
			}
			if strings.Contains(string(raw), "password") || strings.Contains(string(raw), "pbkdf2") {
				t.Errorf("%s: el listado expone datos de contraseña", c.name)
			}
		}
	}
}

func TestAPIUserListPagination(t *testing.T) {
	a := newTestApp(t, testConfig())
	tok := a.token(acmeAdmin)
	status, raw := a.api("GET", a.orgPath(acmeID, "/users?limit=2"), tok, nil)
	p1 := decode(t, raw)
	if status != 200 || len(p1["items"].([]any)) != 2 || p1["total"].(float64) != 3 {
		t.Fatalf("primera página: %d %s", status, raw)
	}
	_, raw = a.api("GET", a.orgPath(acmeID, "/users?limit=2&offset=2"), tok, nil)
	p2 := decode(t, raw)
	if len(p2["items"].([]any)) != 1 {
		t.Fatalf("segunda página: %s", raw)
	}
	if p1["items"].([]any)[0].(m)["email"] == p2["items"].([]any)[0].(m)["email"] {
		t.Error("las páginas se solapan")
	}
}

// ---------- Invitaciones (API) ----------

func TestAPIInviteAcceptAndLogin(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.token(acmeAdmin)

	status, raw := a.api("POST", a.orgPath(acmeID, "/invitations"), admin, m{"email": "Nuevo@Example.com", "role": "agent"})
	inv := decode(t, raw)
	if status != http.StatusCreated || inv["email"] != "nuevo@example.com" || inv["role"] != "agent" ||
		int(inv["organization_id"].(float64)) != acmeID || inv["expires_at"] == nil {
		t.Fatalf("invitar: estado %d: %s", status, raw)
	}
	expires, _ := time.Parse(time.RFC3339, inv["expires_at"].(string))
	if d := time.Until(expires); d < 71*time.Hour || d > 73*time.Hour {
		t.Errorf("la invitación debe durar ~72 h, dura %v", d)
	}

	token := a.inviteToken("nuevo@example.com")
	if strings.Contains(string(raw), token) || strings.Contains(strings.ToLower(string(raw)), "token") {
		t.Errorf("la respuesta de la API no debe incluir el token: %s", raw)
	}
	if body := a.mail.SentTo("nuevo@example.com")[0].Body; !strings.Contains(body, "Acme Soporte") {
		t.Errorf("el correo debe nombrar la organización: %s", body)
	}

	// Aceptar no requiere sesión.
	status, raw = a.api("POST", "/api/v1/invitations/accept", "", m{"token": token, "name": "Nora Nueva", "password": "clave-de-nora-1"})
	user := decode(t, raw)
	if status != http.StatusCreated || user["email"] != "nuevo@example.com" || user["role"] != "agent" ||
		int(user["organization_id"].(float64)) != acmeID || user["active"] != true {
		t.Fatalf("aceptar: estado %d: %s", status, raw)
	}
	if strings.Contains(string(raw), "password") {
		t.Errorf("la respuesta expone la contraseña: %s", raw)
	}

	nora := a.login("nuevo@example.com", "clave-de-nora-1")
	status, raw = a.api("GET", "/api/v1/auth/me", nora, nil)
	if me := decode(t, raw); status != 200 || me["role"] != "agent" || int(me["organization_id"].(float64)) != acmeID {
		t.Errorf("me: %d %s", status, raw)
	}
	_, raw = a.api("GET", a.orgPath(acmeID, "/users"), admin, nil)
	if decode(t, raw)["total"].(float64) != 4 {
		t.Errorf("el nuevo usuario debe aparecer en la lista: %s", raw)
	}

	// El enlace es de un solo uso.
	status, raw = a.api("POST", "/api/v1/invitations/accept", "", m{"token": token, "name": "Intruso", "password": "clave-intruso-1"})
	expect(t, "segundo uso del enlace", status, raw, http.StatusBadRequest, "invalid_invitation")
	if status, _ := a.api("POST", "/api/v1/auth/login", "", m{"email": "nuevo@example.com", "password": "clave-intruso-1"}); status != http.StatusUnauthorized {
		t.Error("el segundo uso cambió la contraseña")
	}
}

func TestAPIInvitedUserGetsTheInvitedRole(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.token(acmeAdmin)
	for _, role := range []string{"org_admin", "agent", "customer"} {
		email := role + "@example.com"
		if status, raw := a.api("POST", a.orgPath(acmeID, "/invitations"), admin, m{"email": email, "role": role}); status != 201 {
			t.Fatalf("invitar como %s: %d %s", role, status, raw)
		}
		status, raw := a.api("POST", "/api/v1/invitations/accept", "", m{"token": a.inviteToken(email), "name": "Invitado", "password": "clave-larga-1"})
		if status != 201 || decode(t, raw)["role"] != role {
			t.Errorf("rol %s: %d %s", role, status, raw)
		}
	}
	// Un administrador de organización invitado ya puede gestionar la suya.
	tok := a.login("org_admin@example.com", "clave-larga-1")
	if status, _ := a.api("GET", a.orgPath(acmeID, "/users"), tok, nil); status != 200 {
		t.Errorf("el nuevo administrador debe poder listar: %d", status)
	}
	if status, _ := a.api("GET", a.orgPath(globexID, "/users"), tok, nil); status != 404 {
		t.Errorf("pero no ver otra organización: %d", status)
	}
}

func TestAPIInviteAuthorizationAndValidation(t *testing.T) {
	a := newTestApp(t, testConfig())
	invite := func(tok string, org int, body any) (int, []byte) {
		return a.api("POST", a.orgPath(org, "/invitations"), tok, body)
	}
	ok := m{"email": "ok@example.com", "role": "agent"}

	for name, c := range map[string]cred{"agente": acmeAgent, "cliente": acmeCustomer} {
		status, raw := invite(a.token(c), acmeID, ok)
		expect(t, name, status, raw, http.StatusForbidden, "forbidden")
	}
	status, raw := invite(a.token(acmeAdmin), globexID, ok)
	expect(t, "admin de Acme invita en Globex", status, raw, http.StatusNotFound, "not_found")
	status, raw = invite(a.token(global), 999, ok)
	expect(t, "organización inexistente", status, raw, http.StatusNotFound, "not_found")
	status, raw = invite("", acmeID, ok)
	expect(t, "sin token", status, raw, http.StatusUnauthorized, "missing_token")
	if n := len(a.mail.Sent()); n != 0 {
		t.Fatalf("las invitaciones rechazadas enviaron %d correos", n)
	}

	admin := a.token(acmeAdmin)
	for name, body := range map[string]m{
		"correo inválido":             {"email": "mal", "role": "agent"},
		"rol vacío":                   {"email": "ok@example.com", "role": ""},
		"rol de administrador global": {"email": "ok@example.com", "role": "global_admin"},
		"rol inventado":               {"email": "ok@example.com", "role": "superuser"},
	} {
		status, raw := invite(admin, acmeID, body)
		expect(t, name, status, raw, http.StatusUnprocessableEntity, "validation_error")
	}
	status, raw = invite(admin, acmeID, m{"email": "ok@example.com", "role": "agent", "organization_id": 2})
	expect(t, "organización en el cuerpo", status, raw, http.StatusBadRequest, "invalid_json")

	for _, email := range []string{acmeAgent.email, globexAgent.email, global.email} {
		status, raw := invite(admin, acmeID, m{"email": email, "role": "agent"})
		expect(t, "correo con cuenta "+email, status, raw, http.StatusConflict, "email_taken")
	}
	if n := len(a.mail.Sent()); n != 0 {
		t.Errorf("las invitaciones inválidas enviaron %d correos", n)
	}
}

func TestAPIInviteTokenValidation(t *testing.T) {
	a := newTestApp(t, testConfig())
	for name, body := range map[string]m{
		"token inventado": {"token": "inventado", "name": "N", "password": "clave-larga-1"},
		"token vacío":     {"token": "", "name": "N", "password": "clave-larga-1"},
		"sin token":       {"name": "N", "password": "clave-larga-1"},
	} {
		status, raw := a.api("POST", "/api/v1/invitations/accept", "", body)
		expect(t, name, status, raw, http.StatusBadRequest, "invalid_invitation")
	}
	a.api("POST", a.orgPath(acmeID, "/invitations"), a.token(acmeAdmin), m{"email": "nuevo@example.com", "role": "agent"})
	token := a.inviteToken("nuevo@example.com")

	status, raw := a.api("POST", "/api/v1/invitations/accept", "", m{"token": token, "name": "", "password": "corta"})
	expect(t, "datos inválidos", status, raw, http.StatusUnprocessableEntity, "validation_error")
	// El error de validación no gasta el enlace.
	status, _ = a.api("POST", "/api/v1/invitations/accept", "", m{"token": token, "name": "Nora", "password": "clave-larga-1"})
	if status != http.StatusCreated {
		t.Errorf("el enlace debe seguir valiendo: %d", status)
	}
}

func TestAPIInvitationExpires(t *testing.T) {
	cfg := testConfig()
	cfg.InvitationTTL = time.Second
	a := newTestApp(t, cfg)
	a.api("POST", a.orgPath(acmeID, "/invitations"), a.token(acmeAdmin), m{"email": "nuevo@example.com", "role": "agent"})
	token := a.inviteToken("nuevo@example.com")

	time.Sleep(1200 * time.Millisecond)
	status, raw := a.api("POST", "/api/v1/invitations/accept", "", m{"token": token, "name": "Nora", "password": "clave-larga-1"})
	expect(t, "invitación expirada", status, raw, http.StatusBadRequest, "invalid_invitation")
}

func TestAPIInvitationFromInactiveOrganizationIsRefused(t *testing.T) {
	a := newTestApp(t, testConfig())
	g := a.token(global)
	a.api("POST", a.orgPath(acmeID, "/invitations"), a.token(acmeAdmin), m{"email": "nuevo@example.com", "role": "agent"})
	token := a.inviteToken("nuevo@example.com")

	a.api("POST", a.orgPath(acmeID, "/deactivate"), g, nil)

	status, raw := a.api("POST", "/api/v1/invitations/accept", "", m{"token": token, "name": "Nora", "password": "clave-larga-1"})
	expect(t, "aceptar", status, raw, http.StatusBadRequest, "invalid_invitation")
	status, raw = a.api("POST", a.orgPath(acmeID, "/invitations"), g, m{"email": "otro@example.com", "role": "agent"})
	expect(t, "invitar a una organización desactivada", status, raw, http.StatusConflict, "organization_inactive")
}

// ---------- Cambio de rol, desactivación y reactivación (API) ----------

func TestAPIChangeRole(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.token(acmeAdmin)
	agentID := a.userID(admin, acmeID, acmeAgent.email)
	agentTok := a.token(acmeAgent)
	rolePath := func(org, user int) string { return a.orgPath(org, fmt.Sprintf("/users/%d/role", user)) }

	// Antes del ascenso, el agente no puede gestionar usuarios.
	if status, _ := a.api("GET", a.orgPath(acmeID, "/users"), agentTok, nil); status != 403 {
		t.Fatalf("el agente no debe poder listar: %d", status)
	}

	status, raw := a.api("PUT", rolePath(acmeID, agentID), admin, m{"role": "org_admin"})
	if u := decode(t, raw); status != 200 || u["role"] != "org_admin" || int(u["id"].(float64)) != agentID {
		t.Fatalf("cambiar rol: %d %s", status, raw)
	}
	// Con el mismo token, el nuevo rol se aplica en la siguiente petición.
	if status, _ := a.api("GET", a.orgPath(acmeID, "/users"), agentTok, nil); status != 200 {
		t.Errorf("el ascenso debe aplicarse sin volver a iniciar sesión: %d", status)
	}
	if status, _ := a.api("GET", a.orgPath(globexID, "/users"), agentTok, nil); status != 404 {
		t.Errorf("el nuevo administrador no ve otras organizaciones: %d", status)
	}

	status, raw = a.api("PUT", rolePath(acmeID, agentID), admin, m{"role": "customer"})
	if status != 200 || decode(t, raw)["role"] != "customer" {
		t.Fatalf("descender: %d %s", status, raw)
	}
	if status, _ := a.api("GET", a.orgPath(acmeID, "/users"), agentTok, nil); status != 403 {
		t.Errorf("el descenso quita los permisos: %d", status)
	}
}

func TestAPIChangeRoleRules(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin, g := a.token(acmeAdmin), a.token(global)
	adminID := a.userID(admin, acmeID, acmeAdmin.email)
	agentID := a.userID(admin, acmeID, acmeAgent.email)
	customerID := a.userID(admin, acmeID, acmeCustomer.email)
	globexAgentID := a.userID(g, globexID, globexAgent.email)
	rolePath := func(org, user int) string { return a.orgPath(org, fmt.Sprintf("/users/%d/role", user)) }

	status, raw := a.api("PUT", rolePath(acmeID, adminID), admin, m{"role": "agent"})
	expect(t, "cambiar el propio rol", status, raw, http.StatusConflict, "self_modification")
	status, raw = a.api("PUT", rolePath(acmeID, agentID), a.token(acmeAgent), m{"role": "org_admin"})
	expect(t, "un agente intenta ascenderse", status, raw, http.StatusForbidden, "forbidden")
	status, raw = a.api("PUT", rolePath(acmeID, agentID), a.token(acmeCustomer), m{"role": "customer"})
	expect(t, "un cliente", status, raw, http.StatusForbidden, "forbidden")
	status, raw = a.api("PUT", rolePath(acmeID, globexAgentID), admin, m{"role": "customer"})
	expect(t, "usuario de otra organización", status, raw, http.StatusNotFound, "not_found")
	status, raw = a.api("PUT", rolePath(globexID, globexAgentID), admin, m{"role": "customer"})
	expect(t, "organización ajena", status, raw, http.StatusNotFound, "not_found")
	status, raw = a.api("PUT", rolePath(acmeID, 99999), admin, m{"role": "customer"})
	expect(t, "usuario inexistente", status, raw, http.StatusNotFound, "not_found")
	for _, role := range []string{"global_admin", "", "root"} {
		status, raw = a.api("PUT", rolePath(acmeID, customerID), admin, m{"role": role})
		expect(t, "rol "+role, status, raw, http.StatusUnprocessableEntity, "validation_error")
	}
	status, raw = a.api("PUT", rolePath(acmeID, customerID), admin, m{"role": "agent", "active": false})
	expect(t, "campo desconocido", status, raw, http.StatusBadRequest, "invalid_json")

	// Nada de lo anterior cambió roles.
	_, raw = a.api("GET", a.orgPath(globexID, "/users"), g, nil)
	for _, u := range decode(t, raw)["items"].([]any) {
		if u.(m)["email"] == globexAgent.email && u.(m)["role"] != "agent" {
			t.Errorf("el agente de Globex cambió de rol: %v", u)
		}
	}

	// El administrador global puede actuar en cualquier organización.
	status, raw = a.api("PUT", rolePath(globexID, globexAgentID), g, m{"role": "customer"})
	if status != 200 || decode(t, raw)["role"] != "customer" {
		t.Errorf("el administrador global cambia roles en cualquier organización: %d %s", status, raw)
	}
}

func TestAPIDeactivateAndReactivateUser(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.token(acmeAdmin)
	customerTok := a.token(acmeCustomer)
	customerID := a.userID(admin, acmeID, acmeCustomer.email)
	path := func(action string) string { return a.orgPath(acmeID, fmt.Sprintf("/users/%d/%s", customerID, action)) }

	status, raw := a.api("POST", path("deactivate"), admin, nil)
	if u := decode(t, raw); status != 200 || u["active"] != false {
		t.Fatalf("desactivar: %d %s", status, raw)
	}

	// Sus sesiones abiertas dejan de valer y no puede iniciar otra.
	status, raw = a.api("GET", "/api/v1/auth/me", customerTok, nil)
	expect(t, "token de un usuario desactivado", status, raw, http.StatusUnauthorized, "invalid_token")
	status, raw = a.api("POST", "/api/v1/auth/login", "", m{"email": acmeCustomer.email, "password": acmeCustomer.password})
	expect(t, "inicio de sesión de un usuario desactivado", status, raw, http.StatusForbidden, "account_disabled")
	status, raw = a.api("POST", "/api/v1/auth/login", "", m{"email": acmeCustomer.email, "password": "incorrecta-123"})
	expect(t, "contraseña incorrecta no revela el estado", status, raw, http.StatusUnauthorized, "invalid_credentials")

	// Sigue en la lista, marcado como inactivo.
	_, raw = a.api("GET", a.orgPath(acmeID, "/users"), admin, nil)
	found := false
	for _, u := range decode(t, raw)["items"].([]any) {
		if u.(m)["email"] == acmeCustomer.email {
			found = true
			if u.(m)["active"] != false {
				t.Errorf("debe aparecer inactivo: %v", u)
			}
		}
	}
	if !found {
		t.Error("el usuario desactivado debe seguir en el listado")
	}

	// Tampoco puede recuperar la contraseña.
	a.mail.Clear()
	if status, _ := a.api("POST", "/api/v1/auth/password/forgot", "", m{"email": acmeCustomer.email}); status != http.StatusAccepted {
		t.Errorf("forgot debe responder igual: %d", status)
	}
	if n := len(a.mail.Sent()); n != 0 {
		t.Errorf("se envió un código a una cuenta desactivada")
	}

	status, raw = a.api("POST", path("reactivate"), admin, nil)
	if u := decode(t, raw); status != 200 || u["active"] != true {
		t.Fatalf("reactivar: %d %s", status, raw)
	}
	a.login(acmeCustomer.email, acmeCustomer.password)
	if status, _ := a.api("GET", "/api/v1/auth/me", customerTok, nil); status != http.StatusUnauthorized {
		t.Error("el token anterior a la desactivación no debe resucitar")
	}
}

func TestAPIDeactivateRules(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin, g := a.token(acmeAdmin), a.token(global)
	adminID := a.userID(admin, acmeID, acmeAdmin.email)
	agentID := a.userID(admin, acmeID, acmeAgent.email)
	globexAgentID := a.userID(g, globexID, globexAgent.email)
	act := func(org, user int, action string) string {
		return a.orgPath(org, fmt.Sprintf("/users/%d/%s", user, action))
	}

	for _, action := range []string{"deactivate", "reactivate"} {
		status, raw := a.api("POST", act(acmeID, adminID, action), admin, nil)
		expect(t, action+" a uno mismo", status, raw, http.StatusConflict, "self_modification")
		status, raw = a.api("POST", act(acmeID, agentID, action), a.token(acmeAgent), nil)
		expect(t, action+" por un agente", status, raw, http.StatusForbidden, "forbidden")
		status, raw = a.api("POST", act(acmeID, agentID, action), a.token(acmeCustomer), nil)
		expect(t, action+" por un cliente", status, raw, http.StatusForbidden, "forbidden")
		status, raw = a.api("POST", act(acmeID, globexAgentID, action), admin, nil)
		expect(t, action+" a un usuario de otra organización", status, raw, http.StatusNotFound, "not_found")
		status, raw = a.api("POST", act(globexID, globexAgentID, action), admin, nil)
		expect(t, action+" en otra organización", status, raw, http.StatusNotFound, "not_found")
		status, raw = a.api("POST", act(acmeID, 99999, action), admin, nil)
		expect(t, action+" a un usuario inexistente", status, raw, http.StatusNotFound, "not_found")
	}
	// Ningún intento anterior desactivó a nadie.
	a.login(acmeAgent.email, acmeAgent.password)
	a.login(globexAgent.email, globexAgent.password)

	status, raw := a.api("POST", act(globexID, globexAgentID, "deactivate"), g, nil)
	if status != 200 || decode(t, raw)["active"] != false {
		t.Errorf("el administrador global desactiva en cualquier organización: %d %s", status, raw)
	}
	status, raw = a.api("POST", act(globexID, globexAgentID, "deactivate"), g, nil)
	if status != 200 {
		t.Errorf("desactivar es idempotente: %d %s", status, raw)
	}
}

func TestAPIDeactivatedAdminLosesAccessImmediately(t *testing.T) {
	a := newTestApp(t, testConfig())
	g, admin := a.token(global), a.token(acmeAdmin)
	adminID := a.userID(g, acmeID, acmeAdmin.email)

	a.api("POST", a.orgPath(acmeID, fmt.Sprintf("/users/%d/deactivate", adminID)), g, nil)
	status, raw := a.api("GET", a.orgPath(acmeID, "/users"), admin, nil)
	expect(t, "administrador desactivado", status, raw, http.StatusUnauthorized, "invalid_token")
}

func TestAPIDeactivatingOrganizationBlocksOnlyItsUsers(t *testing.T) {
	a := newTestApp(t, testConfig())
	g := a.token(global)
	acmeTok, acmeAdminTok := a.token(acmeAgent), a.token(acmeAdmin)
	globexTok := a.token(globexAgent)

	if status, raw := a.api("POST", a.orgPath(acmeID, "/deactivate"), g, nil); status != 200 {
		t.Fatalf("desactivar: %d %s", status, raw)
	}

	for name, tok := range map[string]string{"agente": acmeTok, "administrador": acmeAdminTok} {
		status, raw := a.api("GET", "/api/v1/auth/me", tok, nil)
		expect(t, "token de "+name+" de la organización desactivada", status, raw, http.StatusUnauthorized, "invalid_token")
	}
	for _, c := range []cred{acmeAdmin, acmeAgent, acmeCustomer} {
		status, raw := a.api("POST", "/api/v1/auth/login", "", m{"email": c.email, "password": c.password})
		expect(t, "login de "+c.email, status, raw, http.StatusForbidden, "account_disabled")
	}

	// Globex y el administrador global siguen funcionando.
	if status, _ := a.api("GET", "/api/v1/auth/me", globexTok, nil); status != 200 {
		t.Errorf("Globex no debe verse afectada: %d", status)
	}
	a.login(globexAdmin.email, globexAdmin.password)
	if status, _ := a.api("GET", a.orgPath(acmeID, "/users"), g, nil); status != 200 {
		t.Errorf("el administrador global sigue pudiendo consultar la organización: %d", status)
	}
}

func TestAPISelfRegisteredUserHasNoOrganization(t *testing.T) {
	a := newTestApp(t, testConfig())
	_, raw := a.api("POST", "/api/v1/auth/register", "", m{"email": "libre@example.com", "name": "Libre", "password": "clave-larga-1"})
	u := decode(t, raw)
	if u["organization_id"] != nil || u["role"] != "customer" || u["active"] != true {
		t.Errorf("usuario autorregistrado: %s", raw)
	}
}

// ---------- Panel web ----------

type webClient struct {
	a *testApp
	c *http.Client
}

// webAs inicia sesión en el panel con un cliente HTTP propio (con sus cookies).
func (a *testApp) webAs(c cred) *webClient {
	a.t.Helper()
	jar, _ := cookiejar.New(nil)
	w := &webClient{a: a, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	resp, _ := w.do("POST", "/app/login", url.Values{"email": {c.email}, "password": {c.password}}, nil)
	if resp.StatusCode != http.StatusSeeOther {
		a.t.Fatalf("login web de %s: estado %d", c.email, resp.StatusCode)
	}
	return w
}

func (w *webClient) do(method, path string, form url.Values, headers map[string]string) (*http.Response, string) {
	w.a.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, w.a.srv.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := w.c.Do(req)
	if err != nil {
		w.a.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, string(raw)
}

func location(resp *http.Response) string { return resp.Header.Get("Location") }

func TestWebOrgAdminUsersListAndNavigation(t *testing.T) {
	a := newTestApp(t, testConfig())
	w := a.webAs(acmeAdmin)

	resp, _ := w.do("GET", "/app/users", nil, nil)
	if resp.StatusCode != http.StatusSeeOther || location(resp) != fmt.Sprintf("/app/organizations/%d/users", acmeID) {
		t.Fatalf("/app/users: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	resp, body := w.do("GET", location(resp), nil, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("estado %d", resp.StatusCode)
	}
	for _, want := range []string{
		"Usuarios de Acme Soporte", "Alicia Agente de Soporte", acmeAgent.email, "Carlos Cliente", acmeCustomer.email,
		fmt.Sprintf(`href="/app/organizations/%d/invite"`, acmeID), "(tú)", `href="/app/users"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q en la lista de usuarios", want)
		}
	}
	for _, notWant := range []string{"Globex", acmeAdmin.password, `href="/app/organizations"`} {
		if strings.Contains(body, notWant) {
			t.Errorf("no debe aparecer %q", notWant)
		}
	}
	if _, home := w.do("GET", "/app", nil, nil); !strings.Contains(home, `href="/app/users"`) {
		t.Error("la página de inicio debe enlazar a Usuarios")
	}
}

func TestWebAccessControl(t *testing.T) {
	a := newTestApp(t, testConfig())

	anon := &webClient{a: a, c: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for _, path := range []string{"/app/users", "/app/organizations", "/app/organizations/1/users", "/app/organizations/1/invite"} {
		resp, _ := anon.do("GET", path, nil, nil)
		if resp.StatusCode != http.StatusSeeOther || location(resp) != "/app/login" {
			t.Errorf("anónimo en %s: estado %d, Location %q", path, resp.StatusCode, location(resp))
		}
	}

	for name, c := range map[string]cred{"agente": acmeAgent, "cliente": acmeCustomer} {
		w := a.webAs(c)
		for _, path := range []string{"/app/users", "/app/organizations", "/app/organizations/1/users", "/app/organizations/1/invite"} {
			resp, body := w.do("GET", path, nil, nil)
			if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "Acceso denegado") {
				t.Errorf("%s en %s: estado %d", name, path, resp.StatusCode)
			}
		}
		resp, _ := w.do("POST", "/app/organizations/1/invite", url.Values{"email": {"x@example.com"}, "role": {"agent"}}, nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s no debe poder invitar: estado %d", name, resp.StatusCode)
		}
	}
	if n := len(a.mail.Sent()); n != 0 {
		t.Errorf("se enviaron %d correos", n)
	}

	w := a.webAs(acmeAdmin)
	for _, path := range []string{"/app/organizations", fmt.Sprintf("/app/organizations/%d/users", globexID), fmt.Sprintf("/app/organizations/%d/invite", globexID)} {
		resp, _ := w.do("GET", path, nil, nil)
		want := http.StatusNotFound
		if path == "/app/organizations" {
			want = http.StatusForbidden
		}
		if resp.StatusCode != want {
			t.Errorf("administrador de Acme en %s: estado %d, se esperaba %d", path, resp.StatusCode, want)
		}
	}
	resp, body := w.do("GET", "/app/organizations/abc/users", nil, nil)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "No encontrado") {
		t.Errorf("identificador no numérico: estado %d", resp.StatusCode)
	}
}

func TestWebInviteAndAcceptFlow(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.webAs(acmeAdmin)
	invitePath := fmt.Sprintf("/app/organizations/%d/invite", acmeID)

	resp, body := admin.do("GET", invitePath, nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "Acme Soporte") || !strings.Contains(body, `<option value="agent"`) {
		t.Fatalf("formulario de invitación: estado %d", resp.StatusCode)
	}

	resp, _ = admin.do("POST", invitePath, url.Values{"email": {"Nora@Example.com"}, "role": {"agent"}}, nil)
	if resp.StatusCode != http.StatusSeeOther || location(resp) != fmt.Sprintf("/app/organizations/%d/users?notice=invited", acmeID) {
		t.Fatalf("invitar: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	_, body = admin.do("GET", location(resp), nil, nil)
	if !strings.Contains(body, "Invitación enviada") {
		t.Error("falta el aviso de invitación enviada")
	}

	// La persona invitada abre el enlace del correo, sin sesión.
	link := a.inviteLink("nora@example.com")
	guest := &webClient{a: a, c: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	resp, body = guest.do("GET", link, nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "Acme Soporte") || !strings.Contains(body, "Agente de soporte") ||
		!strings.Contains(body, `value="nora@example.com" readonly`) {
		t.Fatalf("página de aceptación: estado %d\n%s", resp.StatusCode, body)
	}
	token := strings.TrimPrefix(link, "/app/invitations/accept?token=")
	if !strings.Contains(body, `name="token" value="`+token+`"`) {
		t.Error("el formulario debe conservar el token")
	}

	accept := func(name, pw, confirm string) (*http.Response, string) {
		return guest.do("POST", "/app/invitations/accept", url.Values{
			"token": {token}, "name": {name}, "password": {pw}, "password_confirm": {confirm},
		}, nil)
	}
	if resp, body = accept("Nora", "clave-de-nora-1", "otra-distinta"); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "no coinciden") {
		t.Errorf("contraseñas distintas: estado %d", resp.StatusCode)
	}
	if resp, body = accept("", "corta", "corta"); resp.StatusCode != http.StatusUnprocessableEntity ||
		!strings.Contains(body, "nombre es obligatorio") || !strings.Contains(body, "entre 8 y 128") {
		t.Errorf("datos inválidos: estado %d", resp.StatusCode)
	}
	if strings.Contains(body, "corta") && strings.Contains(body, `value="corta"`) {
		t.Error("el formulario no debe devolver la contraseña")
	}
	resp, _ = accept("Nora Nueva", "clave-de-nora-1", "clave-de-nora-1")
	if resp.StatusCode != http.StatusSeeOther || location(resp) != "/app/login?accepted=1" {
		t.Fatalf("aceptar: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	if _, body = guest.do("GET", "/app/login?accepted=1", nil, nil); !strings.Contains(body, "Invitación aceptada") {
		t.Error("falta el aviso en el inicio de sesión")
	}

	// El enlace ya no sirve, ni para ver ni para aceptar.
	resp, body = guest.do("GET", link, nil, nil)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "no es válida o ha expirado") || strings.Contains(body, "<form method=\"post\" action=\"/app/invitations/accept\"") {
		t.Errorf("enlace usado: estado %d", resp.StatusCode)
	}
	if resp, _ = accept("Intruso", "clave-intruso-1", "clave-intruso-1"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("segundo uso: estado %d", resp.StatusCode)
	}

	nora := a.webAs(cred{"nora@example.com", "clave-de-nora-1"})
	if _, body = nora.do("GET", "/app", nil, nil); !strings.Contains(body, "Nora Nueva") || !strings.Contains(body, "agent") {
		t.Error("la página de inicio debe mostrar la cuenta nueva")
	}
	if _, body = admin.do("GET", fmt.Sprintf("/app/organizations/%d/users", acmeID), nil, nil); !strings.Contains(body, "Nora Nueva") {
		t.Error("la persona invitada debe aparecer en la lista de usuarios")
	}
}

func TestWebInviteErrors(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.webAs(acmeAdmin)
	path := fmt.Sprintf("/app/organizations/%d/invite", acmeID)

	resp, body := admin.do("POST", path, url.Values{"email": {"mal"}, "role": {"agent"}}, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "correo electrónico válido") || !strings.Contains(body, `value="mal"`) {
		t.Errorf("correo inválido: estado %d", resp.StatusCode)
	}
	resp, body = admin.do("POST", path, url.Values{"email": {"ok@example.com"}, "role": {"global_admin"}}, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "el rol debe ser") {
		t.Errorf("rol inválido: estado %d", resp.StatusCode)
	}
	resp, body = admin.do("POST", path, url.Values{"email": {acmeAgent.email}, "role": {"agent"}}, nil)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "ya existe una cuenta") {
		t.Errorf("correo con cuenta: estado %d", resp.StatusCode)
	}
	if n := len(a.mail.Sent()); n != 0 {
		t.Errorf("se enviaron %d correos", n)
	}

	resp, body = a.webAs(global).do("POST", fmt.Sprintf("/app/organizations/%d/invite", acmeID), url.Values{"email": {"ok@example.com"}, "role": {"agent"}}, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("el administrador global puede invitar: estado %d", resp.StatusCode)
	}

	guest := &webClient{a: a, c: &http.Client{}}
	if resp, body = guest.do("GET", "/app/invitations/accept?token=inventado", nil, nil); resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "no es válida o ha expirado") {
		t.Errorf("token inventado: estado %d", resp.StatusCode)
	}
	if resp, _ = guest.do("GET", "/app/invitations/accept", nil, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("sin token: estado %d", resp.StatusCode)
	}
}

func TestWebRoleChangeDeactivateAndReactivate(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.webAs(acmeAdmin)
	tok := a.token(acmeAdmin)
	agentID := a.userID(tok, acmeID, acmeAgent.email)
	adminID := a.userID(tok, acmeID, acmeAdmin.email)
	base := fmt.Sprintf("/app/organizations/%d/users", acmeID)
	form := func(path string, v url.Values) (*http.Response, string) { return admin.do("POST", path, v, nil) }

	resp, _ := form(fmt.Sprintf("%s/%d/role", base, agentID), url.Values{"role": {"customer"}})
	if resp.StatusCode != http.StatusSeeOther || location(resp) != base+"?notice=role" {
		t.Fatalf("cambiar rol: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	_, body := admin.do("GET", location(resp), nil, nil)
	if !strings.Contains(body, "Rol actualizado") || strings.Contains(body, `<option value="agent" selected>`) {
		t.Error("la lista debe mostrar el aviso y el nuevo rol")
	}
	if _, raw := a.api("GET", "/api/v1/auth/me", a.token(acmeAgent), nil); decode(t, raw)["role"] != "customer" {
		t.Errorf("el rol no se guardó: %s", raw)
	}

	resp, _ = form(fmt.Sprintf("%s/%d/role", base, agentID), url.Values{"role": {"global_admin"}})
	if resp.StatusCode != http.StatusSeeOther || location(resp) != base+"?error=role" {
		t.Errorf("rol inválido: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	_, body = admin.do("GET", base+"?error=role", nil, nil)
	if !strings.Contains(body, "El rol seleccionado no es válido") {
		t.Error("falta el mensaje de rol inválido")
	}

	resp, _ = form(fmt.Sprintf("%s/%d/deactivate", base, agentID), url.Values{})
	if resp.StatusCode != http.StatusSeeOther || location(resp) != base+"?notice=deactivated" {
		t.Fatalf("desactivar: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	_, body = admin.do("GET", base, nil, nil)
	if !strings.Contains(body, "Desactivado") || !strings.Contains(body, fmt.Sprintf("%s/%d/reactivate", base, agentID)) {
		t.Error("la lista debe ofrecer reactivar al usuario desactivado")
	}
	// El usuario desactivado no puede entrar por el panel.
	blocked := &webClient{a: a, c: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	resp, body = blocked.do("POST", "/app/login", url.Values{"email": {acmeAgent.email}, "password": {acmeAgent.password}}, nil)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "Tu cuenta está desactivada") {
		t.Errorf("login de un usuario desactivado: estado %d", resp.StatusCode)
	}
	if len(resp.Cookies()) != 0 {
		t.Error("no debe crearse una cookie de sesión")
	}

	resp, _ = form(fmt.Sprintf("%s/%d/reactivate", base, agentID), url.Values{})
	if resp.StatusCode != http.StatusSeeOther || location(resp) != base+"?notice=reactivated" {
		t.Fatalf("reactivar: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	a.webAs(acmeAgent)

	// Reglas: sobre uno mismo, usuarios ajenos.
	for _, action := range []string{"role", "deactivate", "reactivate"} {
		resp, _ = form(fmt.Sprintf("%s/%d/%s", base, adminID, action), url.Values{"role": {"agent"}})
		if resp.StatusCode != http.StatusSeeOther || location(resp) != base+"?error=self" {
			t.Errorf("%s sobre uno mismo: estado %d, Location %q", action, resp.StatusCode, location(resp))
		}
	}
	_, body = admin.do("GET", base+"?error=self", nil, nil)
	if !strings.Contains(body, "No puedes modificar tu propia cuenta") {
		t.Error("falta el mensaje de modificación propia")
	}
	globexAgentID := a.userID(a.token(global), globexID, globexAgent.email)
	resp, _ = form(fmt.Sprintf("%s/%d/deactivate", base, globexAgentID), url.Values{})
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("usuario de otra organización: estado %d", resp.StatusCode)
	}
	if status, _ := a.api("GET", "/api/v1/auth/me", a.token(globexAgent), nil); status != 200 {
		t.Error("el agente de Globex no debe verse afectado")
	}
}

func TestWebQueryCannotInjectMessages(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.webAs(acmeAdmin)
	_, body := admin.do("GET", fmt.Sprintf("/app/organizations/%d/users", acmeID)+"?notice=<script>alert(1)</script>&error=%3Cb%3Ehola", nil, nil)
	if strings.Contains(body, "<script>alert(1)") || strings.Contains(body, "<b>hola") {
		t.Error("la query no debe poder insertar texto en la página")
	}
}

func TestWebGlobalAdminManagesOrganizations(t *testing.T) {
	a := newTestApp(t, testConfig())
	g := a.webAs(global)

	resp, body := g.do("GET", "/app/organizations", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "Acme Soporte") || !strings.Contains(body, "Globex Industrial") ||
		!strings.Contains(body, `href="/app/organizations"`) || !strings.Contains(body, `href="/app/users"`) {
		t.Fatalf("lista de organizaciones: estado %d", resp.StatusCode)
	}
	if resp, _ = g.do("GET", "/app/users", nil, nil); location(resp) != "/app/organizations" {
		t.Errorf("/app/users del administrador global: Location %q", location(resp))
	}

	resp, _ = g.do("POST", "/app/organizations", url.Values{"name": {"Initech"}}, nil)
	if resp.StatusCode != http.StatusSeeOther || location(resp) != "/app/organizations?notice=created" {
		t.Fatalf("crear: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	_, body = g.do("GET", location(resp), nil, nil)
	if !strings.Contains(body, "Organización creada") || !strings.Contains(body, "Initech") {
		t.Error("la organización nueva debe aparecer con su aviso")
	}
	resp, body = g.do("POST", "/app/organizations", url.Values{"name": {"initech"}}, nil)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "ya existe una organización") || !strings.Contains(body, `value="initech"`) {
		t.Errorf("nombre duplicado: estado %d", resp.StatusCode)
	}
	resp, body = g.do("POST", "/app/organizations", url.Values{"name": {"  "}}, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "nombre es obligatorio") {
		t.Errorf("nombre vacío: estado %d", resp.StatusCode)
	}

	// Una organización creada por el panel puede recibir usuarios y entrar en la lista de usuarios.
	if resp, body = g.do("GET", "/app/organizations/3/users", nil, nil); resp.StatusCode != 200 || !strings.Contains(body, "todavía no tiene usuarios") {
		t.Errorf("organización vacía: estado %d", resp.StatusCode)
	}

	acmeTok := a.token(acmeAgent)
	resp, _ = g.do("POST", fmt.Sprintf("/app/organizations/%d/deactivate", acmeID), url.Values{}, nil)
	if resp.StatusCode != http.StatusSeeOther || location(resp) != "/app/organizations?notice=deactivated" {
		t.Fatalf("desactivar: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	_, body = g.do("GET", location(resp), nil, nil)
	if !strings.Contains(body, "Organización desactivada") || !strings.Contains(body, "Desactivada") {
		t.Error("la lista debe mostrar el estado desactivado")
	}
	if status, _ := a.api("GET", "/api/v1/auth/me", acmeTok, nil); status != http.StatusUnauthorized {
		t.Error("las sesiones de la organización desactivada deben revocarse")
	}
	if _, body = g.do("GET", fmt.Sprintf("/app/organizations/%d/users", acmeID), nil, nil); !strings.Contains(body, "organización está desactivada") {
		t.Error("la página de usuarios debe avisar de que la organización está desactivada")
	}
	resp, body = g.do("POST", fmt.Sprintf("/app/organizations/%d/invite", acmeID), url.Values{"email": {"x@example.com"}, "role": {"agent"}}, nil)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "desactivada") {
		t.Errorf("invitar a una organización desactivada: estado %d", resp.StatusCode)
	}
	resp, _ = g.do("POST", "/app/organizations/999/deactivate", url.Values{}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("organización inexistente: estado %d", resp.StatusCode)
	}

	// Un usuario de la organización desactivada no puede entrar al panel.
	guest := &webClient{a: a, c: &http.Client{}}
	resp, body = guest.do("POST", "/app/login", url.Values{"email": {acmeAdmin.email}, "password": {acmeAdmin.password}}, nil)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "Tu cuenta está desactivada") {
		t.Errorf("login de un miembro de una organización desactivada: estado %d", resp.StatusCode)
	}
}

func TestWebAdminPostsRejectCrossOriginRequests(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.webAs(acmeAdmin)
	agentID := a.userID(a.token(acmeAdmin), acmeID, acmeAgent.email)
	base := fmt.Sprintf("/app/organizations/%d", acmeID)
	evil := map[string]string{"Sec-Fetch-Site": "cross-site"}

	for _, path := range []string{
		base + "/invite",
		fmt.Sprintf("%s/users/%d/role", base, agentID),
		fmt.Sprintf("%s/users/%d/deactivate", base, agentID),
		fmt.Sprintf("%s/users/%d/reactivate", base, agentID),
	} {
		resp, _ := admin.do("POST", path, url.Values{"email": {"x@example.com"}, "role": {"customer"}}, evil)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("POST %s entre orígenes: estado %d, se esperaba 403", path, resp.StatusCode)
		}
	}
	g := a.webAs(global)
	for _, path := range []string{"/app/organizations", base + "/deactivate"} {
		if resp, _ := g.do("POST", path, url.Values{"name": {"X"}}, evil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("POST %s entre orígenes: estado %d, se esperaba 403", path, resp.StatusCode)
		}
	}
	guest := &webClient{a: a, c: &http.Client{}}
	if resp, _ := guest.do("POST", "/app/invitations/accept", url.Values{"token": {"x"}}, evil); resp.StatusCode != http.StatusForbidden {
		t.Errorf("aceptar invitación entre orígenes: estado %d", resp.StatusCode)
	}

	// Nada se modificó.
	if status, _ := a.api("GET", "/api/v1/auth/me", a.token(acmeAgent), nil); status != 200 {
		t.Error("el agente fue desactivado por una petición entre orígenes")
	}
	if n := len(a.mail.Sent()); n != 0 {
		t.Errorf("se enviaron %d correos", n)
	}
}

func TestInvitationTokensAreNotWrittenToLogs(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.webAs(acmeAdmin)
	admin.do("POST", fmt.Sprintf("/app/organizations/%d/invite", acmeID), url.Values{"email": {"nora@example.com"}, "role": {"agent"}}, nil)
	link := a.inviteLink("nora@example.com")
	token := strings.TrimPrefix(link, "/app/invitations/accept?token=")

	guest := &webClient{a: a, c: &http.Client{}}
	guest.do("GET", link, nil, nil)
	guest.do("POST", "/app/invitations/accept", url.Values{"token": {token}, "name": {"Nora"}, "password": {"clave-secreta-9"}, "password_confirm": {"clave-secreta-9"}}, nil)
	a.api("POST", "/api/v1/invitations/accept", "", m{"token": token, "name": "X", "password": "clave-secreta-9"})

	logs := a.logs.String()
	for _, secret := range []string{token, "clave-secreta-9"} {
		if strings.Contains(logs, secret) {
			t.Errorf("el log contiene un dato secreto: %q", secret)
		}
	}
}

func TestRolePermissionsEndToEnd(t *testing.T) {
	// Resumen de la matriz de permisos con un usuario de cada rol sobre las dos organizaciones.
	a := newTestApp(t, testConfig())
	type result struct{ acme, globex int }
	want := map[string]result{
		"global":         {200, 200},
		"acmeAdmin":      {200, 404},
		"globexAdmin":    {404, 200},
		"acmeAgent":      {403, 403},
		"acmeCustomer":   {403, 403},
		"globexAgent":    {403, 403},
		"globexCustomer": {403, 403},
	}
	creds := map[string]cred{
		"global": global, "acmeAdmin": acmeAdmin, "globexAdmin": globexAdmin, "acmeAgent": acmeAgent,
		"acmeCustomer": acmeCustomer, "globexAgent": globexAgent, "globexCustomer": globexCustomer,
	}
	for name, c := range creds {
		tok := a.token(c)
		got := result{}
		got.acme, _ = a.api("GET", a.orgPath(acmeID, "/users"), tok, nil)
		got.globex, _ = a.api("GET", a.orgPath(globexID, "/users"), tok, nil)
		if got != want[name] {
			t.Errorf("%s: acme=%d globex=%d, se esperaba %+v", name, got.acme, got.globex, want[name])
		}
	}
}
