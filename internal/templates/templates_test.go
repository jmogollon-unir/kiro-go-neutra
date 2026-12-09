package templates

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ticketflow/internal/models"
)

func TestRenderAllPages(t *testing.T) {
	r, err := New()
	if err != nil {
		t.Fatal(err)
	}
	user := &models.User{Name: "Ana", Email: "ana@x.test", Role: models.RoleAgent}
	for _, name := range pages {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			page := Page{
				Title: "Título " + name, User: user,
				Organization: &models.Organization{ID: 1, Name: "Acme", Active: true},
				Roles:        models.OrganizationRoles,
			}
			if err := r.Render(rec, http.StatusOK, name, page); err != nil {
				t.Fatal(err)
			}
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
				t.Errorf("estado %d, Content-Type %q", rec.Code, rec.Header().Get("Content-Type"))
			}
			if !strings.Contains(body, "Título "+name) || !strings.Contains(body, `lang="es"`) {
				t.Errorf("la página no usa el layout: %s", body)
			}
		})
	}
}

func TestRenderEscapesUserInput(t *testing.T) {
	r, _ := New()
	rec := httptest.NewRecorder()
	evil := `"><script>alert(1)</script>`
	err := r.Render(rec, http.StatusUnprocessableEntity, "register", Page{
		Title:       "Crear cuenta",
		Form:        map[string]string{"name": evil, "email": evil},
		FieldErrors: map[string]string{"name": evil},
		Error:       evil,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("estado %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "<script>alert(1)") {
		t.Errorf("el HTML no escapó la entrada del usuario:\n%s", rec.Body.String())
	}
}

func TestRenderShowsErrorsNoticeAndFormValues(t *testing.T) {
	r, _ := New()
	rec := httptest.NewRecorder()
	_ = r.Render(rec, http.StatusOK, "login", Page{
		Title: "Iniciar sesión", Notice: "Aviso de prueba", Error: "Error de prueba",
		Form: map[string]string{"email": "ana@x.test"},
	})
	body := rec.Body.String()
	for _, want := range []string{"Aviso de prueba", "Error de prueba", `value="ana@x.test"`} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q en la página", want)
		}
	}
}

func TestRenderNeverPrefillsPasswordFields(t *testing.T) {
	r, _ := New()
	for _, name := range []string{"login", "register", "reset_password"} {
		rec := httptest.NewRecorder()
		_ = r.Render(rec, http.StatusOK, name, Page{
			Title: "x",
			Form:  map[string]string{"password": "secreto", "new_password": "secreto", "code": "ABCDE-FGHJK"},
		})
		if strings.Contains(rec.Body.String(), "secreto") || strings.Contains(rec.Body.String(), "ABCDE-FGHJK") {
			t.Errorf("%s reimprime una contraseña o un código", name)
		}
	}
}

func TestRenderLogoutFormOnlyWhenAuthenticated(t *testing.T) {
	r, _ := New()
	anon, auth := httptest.NewRecorder(), httptest.NewRecorder()
	_ = r.Render(anon, http.StatusOK, "login", Page{Title: "x"})
	_ = r.Render(auth, http.StatusOK, "home", Page{Title: "x", User: &models.User{Name: "Ana", Email: "a@x.test", Role: models.RoleCustomer}})
	if strings.Contains(anon.Body.String(), "/app/logout") {
		t.Error("un visitante no debe ver el cierre de sesión")
	}
	if !strings.Contains(auth.Body.String(), `action="/app/logout"`) {
		t.Error("un usuario autenticado debe ver el cierre de sesión")
	}
}

func TestRenderUnknownTemplate(t *testing.T) {
	r, _ := New()
	rec := httptest.NewRecorder()
	if err := r.Render(rec, http.StatusOK, "no-existe", Page{}); err == nil {
		t.Error("se esperaba un error")
	}
	if rec.Body.Len() != 0 {
		t.Error("no debe escribirse nada si la plantilla no existe")
	}
}

func TestStaticServesCSS(t *testing.T) {
	h, err := Static()
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/style.css", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "css") {
		t.Errorf("estado %d, Content-Type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func renderBody(t *testing.T, name string, p Page) string {
	t.Helper()
	r, err := New()
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := r.Render(rec, http.StatusOK, name, p); err != nil {
		t.Fatal(err)
	}
	return rec.Body.String()
}

func TestUsersPage(t *testing.T) {
	org := &models.Organization{ID: 5, Name: "Acme", Active: true}
	me := &models.User{ID: 1, Name: "Yo Mismo", Email: "yo@x.test", Role: models.RoleOrgAdmin}
	body := renderBody(t, "users", Page{
		Title: "Usuarios de Acme", User: me, Organization: org, Roles: models.OrganizationRoles, Total: 3,
		Members: []*models.User{
			me,
			{ID: 2, Name: "Ana Agente", Email: "ana@x.test", Role: models.RoleAgent, Active: true},
			{ID: 3, Name: "Dani Baja", Email: "dani@x.test", Role: models.RoleCustomer, Active: false},
		},
	})

	for _, want := range []string{
		`href="/app/organizations/5/invite"`,
		"Ana Agente", "ana@x.test", "Dani Baja", "(tú)",
		`action="/app/organizations/5/users/2/role"`,
		`action="/app/organizations/5/users/2/deactivate"`,
		`action="/app/organizations/5/users/3/reactivate"`,
		"Agente de soporte", "Administrador de organización", "3 usuario(s)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	for _, notWant := range []string{
		`/users/1/role`, `/users/1/deactivate`, `/users/1/reactivate`, // sin acciones sobre uno mismo
		`/users/2/reactivate`, `/users/3/deactivate`, // la acción depende del estado
		"Anterior", "Siguiente",
	} {
		if strings.Contains(body, notWant) {
			t.Errorf("no debería aparecer %q", notWant)
		}
	}
	if !strings.Contains(body, `<option value="agent" selected>`) || !strings.Contains(body, `<option value="customer" selected>`) {
		t.Errorf("el selector debe marcar el rol actual de cada usuario:\n%s", body)
	}
}

func TestUsersPageEmptyInactiveAndPager(t *testing.T) {
	body := renderBody(t, "users", Page{
		Title: "x", User: &models.User{ID: 1, Role: models.RoleGlobalAdmin},
		Organization: &models.Organization{ID: 5, Name: "Acme", Active: false}, Roles: models.OrganizationRoles,
		Members: nil, HasPrev: true, HasNext: true, PrevOffset: 0, NextOffset: 100,
	})
	for _, want := range []string{
		"todavía no tiene usuarios", "organización está desactivada",
		`href="/app/organizations/5/users?offset=0"`, `href="/app/organizations/5/users?offset=100"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
}

func TestUsersPageEscapesNamesAndEmails(t *testing.T) {
	evil := `<script>alert(1)</script>`
	body := renderBody(t, "users", Page{
		Title: "x", User: &models.User{ID: 1, Role: models.RoleOrgAdmin},
		Organization: &models.Organization{ID: 5, Name: evil, Active: true}, Roles: models.OrganizationRoles,
		Members: []*models.User{{ID: 2, Name: evil, Email: evil, Role: models.RoleAgent, Active: true}},
	})
	if strings.Contains(body, "<script>alert(1)") {
		t.Errorf("el HTML no escapó datos de usuario:\n%s", body)
	}
}

func TestOrganizationsPage(t *testing.T) {
	body := renderBody(t, "organizations", Page{
		Title: "Organizaciones", User: &models.User{ID: 1, Role: models.RoleGlobalAdmin, Name: "G"},
		Organizations: []*models.Organization{
			{ID: 1, Name: "Acme", Active: true},
			{ID: 2, Name: "Globex", Active: false},
		},
		Form: map[string]string{"name": "Nueva"}, FieldErrors: map[string]string{"name": "ya existe"},
	})
	for _, want := range []string{
		`href="/app/organizations/1/users"`, `href="/app/organizations/2/users"`,
		`action="/app/organizations/1/deactivate"`, "Activa", "Desactivada",
		`action="/app/organizations"`, `value="Nueva"`, "ya existe",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	if strings.Contains(body, `/organizations/2/deactivate`) {
		t.Error("una organización desactivada no ofrece desactivar")
	}
	if !strings.Contains(renderBody(t, "organizations", Page{Title: "x", User: &models.User{ID: 1, Role: models.RoleGlobalAdmin}}), "No hay organizaciones") {
		t.Error("falta el mensaje de lista vacía")
	}
}

func TestInvitePage(t *testing.T) {
	body := renderBody(t, "invite", Page{
		Title: "Invitar", User: &models.User{ID: 1, Role: models.RoleOrgAdmin},
		Organization: &models.Organization{ID: 5, Name: "Acme", Active: true}, Roles: models.OrganizationRoles,
		Form: map[string]string{"email": "nuevo@x.test", "role": "customer"}, FieldErrors: map[string]string{"email": "correo mal"},
	})
	for _, want := range []string{
		`action="/app/organizations/5/invite"`, `value="nuevo@x.test"`, "correo mal", "Acme",
		`<option value="customer" selected>`, `<option value="agent">`, `<option value="org_admin">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	if strings.Contains(body, "global_admin") {
		t.Error("no se puede invitar a un administrador global")
	}
}

func TestAcceptInvitationPage(t *testing.T) {
	body := renderBody(t, "accept_invitation", Page{
		Title: "Aceptar", Token: "tok-123_abc",
		Invitation: &models.InvitationInfo{Email: "nuevo@x.test", Role: models.RoleAgent, OrganizationName: "Acme"},
		Form:       map[string]string{"name": "Nora"},
	})
	for _, want := range []string{
		"Acme", "Agente de soporte", `name="token" value="tok-123_abc"`, `value="nuevo@x.test" readonly`,
		`action="/app/invitations/accept"`, `value="Nora"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	invalid := renderBody(t, "accept_invitation", Page{Title: "Aceptar", Error: "La invitación no es válida"})
	if strings.Contains(invalid, "<form") || !strings.Contains(invalid, "La invitación no es válida") {
		t.Error("sin invitación no debe mostrarse el formulario")
	}
}

func TestNavigationDependsOnRole(t *testing.T) {
	nav := func(role models.Role) string {
		return renderBody(t, "home", Page{Title: "x", User: &models.User{ID: 1, Name: "U", Email: "u@x.test", Role: role}})
	}
	global, orgAdmin, agent := nav(models.RoleGlobalAdmin), nav(models.RoleOrgAdmin), nav(models.RoleAgent)
	if !strings.Contains(global, `href="/app/organizations"`) || !strings.Contains(global, `href="/app/users"`) {
		t.Error("el administrador global ve organizaciones y usuarios")
	}
	if strings.Contains(orgAdmin, `href="/app/organizations"`) || !strings.Contains(orgAdmin, `href="/app/users"`) {
		t.Error("el administrador de organización solo ve usuarios")
	}
	if strings.Contains(agent, `href="/app/users"`) || strings.Contains(agent, `href="/app/organizations"`) {
		t.Error("un agente no ve enlaces de administración")
	}
}

func TestErrorPage(t *testing.T) {
	body := renderBody(t, "error", Page{Title: "Acceso denegado", Error: "No tienes permiso"})
	if !strings.Contains(body, "Acceso denegado") || !strings.Contains(body, "No tienes permiso") || !strings.Contains(body, `href="/app"`) {
		t.Errorf("página de error incompleta:\n%s", body)
	}
}
