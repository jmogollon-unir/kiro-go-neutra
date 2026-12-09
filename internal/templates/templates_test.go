package templates

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

// ---------- Tickets ----------

func sampleTicket() *models.Ticket {
	assignee := int64(9)
	return &models.Ticket{
		ID: 42, OrganizationID: 1, OrganizationName: "Acme", Title: "VPN caída", Description: "No conecta",
		Priority: models.PriorityUrgent, Status: models.StatusInProgress, Category: "red", Tags: []string{"vpn", "remoto"},
		CreatorID: 3, CreatorName: "Carlos", AssigneeID: &assignee, AssigneeName: "Alicia",
		CreatedAt: time.Date(2025, 1, 10, 9, 30, 0, 0, time.UTC), UpdatedAt: time.Date(2025, 2, 11, 18, 5, 0, 0, time.UTC),
	}
}

func ticketsPage(p Page) Page {
	p.Title = "Tickets"
	if p.User == nil {
		p.User = &models.User{ID: 1, Name: "U", Role: models.RoleAgent}
	}
	p.Statuses, p.Priorities = models.TicketStatuses, models.TicketPriorities
	if p.SelectedStatus == nil {
		p.SelectedStatus = map[models.TicketStatus]bool{}
	}
	if p.SelectedPriority == nil {
		p.SelectedPriority = map[models.TicketPriority]bool{}
	}
	p.SortLinks = map[string]string{
		"id": "/app/tickets?sort=id", "title": "/app/tickets?sort=title&dir=asc", "status": "/app/tickets?sort=status",
		"priority": "/app/tickets?sort=priority", "category": "/app/tickets?sort=category",
		"created_at": "/app/tickets?sort=created_at", "updated_at": "/app/tickets?sort=updated_at",
	}
	for _, f := range models.TicketSortFields {
		p.SortOptions = append(p.SortOptions, SortOption{Value: f, Label: f})
	}
	return p
}

func TestTicketsPageRowsAndLinks(t *testing.T) {
	body := renderBody(t, "tickets", ticketsPage(Page{
		Tickets: []*models.Ticket{sampleTicket(), {ID: 43, Title: "Otro", Status: models.StatusOpen, Priority: models.PriorityLow, CreatorName: "Carlos", Tags: []string{}}},
		Total:   2,
		Filters: map[string]string{"sort": "created_at", "dir": "desc"},
	}))
	for _, want := range []string{
		`href="/app/tickets/42"`, "VPN caída", "En progreso", `class="badge urgent"`, "Urgente", ">red<", "<span>vpn</span>", "<span>remoto</span>",
		"Carlos", "Alicia", "10/01/2025", "11/02/2025", `href="/app/tickets/43"`, "Sin asignar", "2 ticket(s) en total",
		`href="/app/tickets/new"`, `href="/app/tickets?sort=title&amp;dir=asc"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	if strings.Contains(body, "<th>Organización</th>") {
		t.Error("la columna de organización solo es para el administrador global")
	}
}

func TestTicketsPageFilterFormKeepsValues(t *testing.T) {
	body := renderBody(t, "tickets", ticketsPage(Page{
		Filters: map[string]string{
			"q": "error vpn", "category": "Red", "tag": "vpn, remoto", "assignee_id": "9",
			"created_from": "2025-01-01", "created_to": "2025-01-31", "sort": "priority", "dir": "asc",
		},
		SelectedStatus:   map[models.TicketStatus]bool{models.StatusOpen: true, models.StatusClosed: true},
		SelectedPriority: map[models.TicketPriority]bool{models.PriorityUrgent: true},
		Assignees:        []*models.User{{ID: 8, Name: "Ana"}, {ID: 9, Name: "Alicia"}},
	}))
	for _, want := range []string{
		`method="get" action="/app/tickets"`,
		`value="error vpn"`, `value="Red"`, `value="vpn, remoto"`, `value="2025-01-01"`, `value="2025-01-31"`,
		`name="status" value="open" checked`, `name="status" value="closed" checked`,
		`name="priority" value="urgent" checked`,
		`<option value="9" selected>Alicia</option>`, `<option value="8">Ana</option>`, `<option value="none">`,
		`<option value="priority" selected>`, `<option value="asc" selected>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	for _, notWant := range []string{`name="status" value="resolved" checked`, `name="priority" value="low" checked`, `<option value="desc" selected>`} {
		if strings.Contains(body, notWant) {
			t.Errorf("no debe aparecer %q", notWant)
		}
	}

	none := renderBody(t, "tickets", ticketsPage(Page{Filters: map[string]string{"assignee_id": "none"}, Assignees: []*models.User{{ID: 8, Name: "Ana"}}}))
	if !strings.Contains(none, `<option value="none" selected>`) {
		t.Error("«sin asignar» debe quedar seleccionado")
	}
	if strings.Contains(renderBody(t, "tickets", ticketsPage(Page{})), `name="assignee_id"`) {
		t.Error("sin agentes disponibles no debe mostrarse el filtro por agente")
	}
}

func TestTicketsPageStatusCountsPagerAndEmpty(t *testing.T) {
	body := renderBody(t, "tickets", ticketsPage(Page{
		StatusCounts: []StatusCount{{models.StatusOpen, 5, "/app/tickets?status=open"}, {models.StatusClosed, 0, "/app/tickets?status=closed"}},
		PrevURL:      "/app/tickets?offset=0", NextURL: "/app/tickets?offset=100&q=a%20b",
		Filters: map[string]string{},
	}))
	for _, want := range []string{
		`<a href="/app/tickets?status=open">Abierto<strong>5</strong></a>`, `<strong>0</strong>`,
		`href="/app/tickets?offset=0"`, `href="/app/tickets?offset=100&amp;q=a%20b"`, "No hay tickets que coincidan",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	if strings.Contains(renderBody(t, "tickets", ticketsPage(Page{})), "Anterior") {
		t.Error("sin paginación no se muestran enlaces")
	}
}

func TestTicketsPageShowsOrganizationColumnForGlobalAdmin(t *testing.T) {
	body := renderBody(t, "tickets", ticketsPage(Page{
		User: &models.User{ID: 1, Role: models.RoleGlobalAdmin}, ShowOrganization: true, Tickets: []*models.Ticket{sampleTicket()},
	}))
	if !strings.Contains(body, "<th>Organización</th>") || !strings.Contains(body, "<td>Acme</td>") {
		t.Error("falta la columna de organización")
	}
}

func TestTicketsPageEscapesUserContent(t *testing.T) {
	evil := `<script>alert(1)</script>`
	tk := sampleTicket()
	tk.Title, tk.Category, tk.CreatorName, tk.AssigneeName, tk.Tags = evil, evil, evil, evil, []string{evil}
	body := renderBody(t, "tickets", ticketsPage(Page{
		Tickets: []*models.Ticket{tk}, Error: evil, Filters: map[string]string{"q": `"><script>alert(2)</script>`},
		Assignees: []*models.User{{ID: 1, Name: evil}},
	}))
	if strings.Contains(body, "<script>alert") {
		t.Errorf("el HTML no escapó contenido del usuario:\n%s", body)
	}
}

func TestTicketFormCreate(t *testing.T) {
	body := renderBody(t, "ticket_form", Page{
		Title: "Nuevo ticket", User: &models.User{ID: 1, Role: models.RoleCustomer, Name: "C"}, Priorities: models.TicketPriorities,
		Form:        map[string]string{"title": "Mi título", "description": "Línea 1\nLínea 2", "priority": "high", "category": "red", "tags": "a, b"},
		FieldErrors: map[string]string{"title": "título mal", "tags": "etiquetas mal"},
	})
	for _, want := range []string{
		`action="/app/tickets"`, `value="Mi título"`, "Línea 1\nLínea 2</textarea>", `<option value="high" selected>`, `<option value="low">`,
		`value="red"`, `value="a, b"`, "título mal", "etiquetas mal", "Crear ticket",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	for _, notWant := range []string{`name="organization_id"`, "/status", "/assignee", "/delete", "Guardar cambios"} {
		if strings.Contains(body, notWant) {
			t.Errorf("la página de creación no debe contener %q", notWant)
		}
	}

	global := renderBody(t, "ticket_form", Page{
		Title: "Nuevo ticket", User: &models.User{ID: 1, Role: models.RoleGlobalAdmin}, Priorities: models.TicketPriorities,
		Organizations: []*models.Organization{{ID: 1, Name: "Acme", Active: true}, {ID: 2, Name: "Dormida", Active: false}, {ID: 3, Name: "Globex", Active: true}},
		Form:          map[string]string{"organization_id": "3"},
	})
	if !strings.Contains(global, `<option value="3" selected>Globex</option>`) || !strings.Contains(global, `<option value="1">Acme</option>`) {
		t.Error("el administrador global debe elegir la organización")
	}
	if strings.Contains(global, "Dormida") {
		t.Error("las organizaciones desactivadas no se ofrecen")
	}
}

func TestTicketFormEdit(t *testing.T) {
	tk := sampleTicket()
	page := Page{
		Title: "Ticket #42", User: &models.User{ID: 1, Role: models.RoleOrgAdmin, Name: "Admin"}, Ticket: tk, Priorities: models.TicketPriorities,
		Form:          map[string]string{"title": tk.Title, "description": tk.Description, "priority": "urgent", "category": "red", "tags": "vpn, remoto"},
		StatusChoices: models.TicketStatuses, CanAssign: true, CanDelete: true, CurrentAssignee: 9,
		Assignees: []*models.User{{ID: 8, Name: "Ana"}, {ID: 9, Name: "Alicia"}},
	}
	body := renderBody(t, "ticket_form", page)
	for _, want := range []string{
		"Ticket #42", "Acme", "creado por Carlos", "10/01/2025 09:30", "actualizado el 11/02/2025 18:05", "asignado a Alicia",
		`action="/app/tickets/42"`, "Guardar cambios",
		`action="/app/tickets/42/status"`, `<option value="in_progress" selected>`, `<option value="closed">`,
		`action="/app/tickets/42/assignee"`, `<option value="9" selected>Alicia</option>`, `<option value="8">Ana</option>`, `<option value="">Sin asignar</option>`,
		`action="/app/tickets/42/delete"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}

	page.CanAssign, page.CanDelete = false, false
	page.StatusChoices = []models.TicketStatus{models.StatusOpen, models.StatusClosed}
	page.User = &models.User{ID: 3, Role: models.RoleCustomer, Name: "C"}
	customer := renderBody(t, "ticket_form", page)
	if strings.Contains(customer, "/assignee") || strings.Contains(customer, "/delete") {
		t.Error("un cliente no ve asignación ni eliminación")
	}
	if strings.Contains(customer, `<option value="resolved"`) || !strings.Contains(customer, `<option value="closed">`) {
		t.Error("un cliente solo puede abrir o cerrar")
	}

	tk.AssigneeID, tk.AssigneeName = nil, ""
	page.Ticket = tk
	if !strings.Contains(renderBody(t, "ticket_form", page), "sin asignar") {
		t.Error("un ticket sin agente debe indicarlo")
	}
}

func TestTicketFormEscapesContent(t *testing.T) {
	evil := `</textarea><script>alert(1)</script>`
	tk := sampleTicket()
	tk.Title, tk.CreatorName, tk.AssigneeName, tk.OrganizationName = evil, evil, evil, evil
	body := renderBody(t, "ticket_form", Page{
		Title: "x", User: &models.User{ID: 1, Role: models.RoleOrgAdmin}, Ticket: tk, Priorities: models.TicketPriorities,
		Form: map[string]string{"title": evil, "description": evil, "category": evil, "tags": evil}, FieldErrors: map[string]string{"title": evil},
		StatusChoices: models.TicketStatuses, CanAssign: true, Assignees: []*models.User{{ID: 1, Name: evil}},
	})
	if strings.Contains(body, "<script>alert") {
		t.Errorf("el HTML no escapó contenido del usuario:\n%s", body)
	}
}

func TestNavigationLinksToTicketsForEveryRole(t *testing.T) {
	for _, role := range []models.Role{models.RoleGlobalAdmin, models.RoleOrgAdmin, models.RoleAgent, models.RoleCustomer} {
		body := renderBody(t, "home", Page{Title: "x", User: &models.User{ID: 1, Name: "U", Email: "u@x.test", Role: role}})
		if !strings.Contains(body, `href="/app/tickets"`) {
			t.Errorf("%s no ve el enlace a Tickets", role)
		}
	}
	if strings.Contains(renderBody(t, "login", Page{Title: "x"}), `href="/app/tickets"`) {
		t.Error("un visitante no ve el enlace a Tickets")
	}
}

// ---------- Exportación ----------

func exportPage(p Page) Page {
	p.Title = "Exportar"
	if p.User == nil {
		p.User = &models.User{ID: 1, Name: "U", Role: models.RoleAgent}
	}
	p = ticketsPage(p)
	p.Title = "Exportar"
	p.ExportFormats = []FormatOption{{"csv", "CSV (hoja de cálculo)"}, {"pdf", "PDF (resumen)"}, {"zip", "ZIP (CSV y PDF)"}}
	if p.MaxExportRows == 0 {
		p.MaxExportRows = 5000
	}
	if p.Form == nil {
		p.Form = map[string]string{}
	}
	return p
}

func TestExportPageHasBothForms(t *testing.T) {
	body := renderBody(t, "export", exportPage(Page{
		Filters:        map[string]string{"q": "vpn", "category": "Red", "sort": "title", "dir": "asc"},
		SelectedStatus: map[models.TicketStatus]bool{models.StatusClosed: true},
		Form:           map[string]string{"format": "pdf", "filename": "mi-informe", "monthly_month": "2025-02", "monthly_format": "zip", "monthly_filename": "feb"},
		Assignees:      []*models.User{{ID: 8, Name: "Ana"}},
	}))
	for _, want := range []string{
		// formulario de tickets: mismos campos que el listado
		`method="get" action="/app/export/tickets"`, `name="q"`, `value="vpn"`, `name="status" value="closed" checked`, `name="priority" value="low"`,
		`name="category"`, `name="tag"`, `name="created_from"`, `name="created_to"`, `name="sort"`, `name="dir"`,
		`<option value="8">Ana</option>`, `<option value="title" selected>`,
		// formato y nombre
		`<option value="csv">CSV (hoja de cálculo)</option>`, `<option value="pdf" selected>PDF (resumen)</option>`, `<option value="zip">ZIP (CSV y PDF)</option>`,
		`name="filename"`, `value="mi-informe"`, "hasta 5000 por archivo", "Descargar",
		// informe mensual
		`method="get" action="/app/export/monthly"`, `type="month"`, `value="2025-02"`, `<option value="zip" selected>`, `value="feb"`, "Descargar informe",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	// Las descargas son de lectura: los dos formularios de exportación usan GET
	// (el único POST de la página es el cierre de sesión de la cabecera).
	if strings.Count(body, `method="get" action="/app/export/`) != 2 || strings.Count(body, `method="post"`) != 1 {
		t.Error("los formularios de exportación deben enviarse por GET")
	}
}

func TestExportPageShowsErrorsNextToTheirForm(t *testing.T) {
	body := renderBody(t, "export", exportPage(Page{
		FieldErrors: map[string]string{
			"format": "error formato tickets", "filename": "error nombre tickets",
			"monthly_month": "error mes", "monthly_format": "error formato informe", "monthly_filename": "error nombre informe",
		},
		Error: "error general",
	}))
	split := strings.Index(body, "Informe mensual</h2>")
	if split < 0 {
		t.Fatal("falta la sección del informe mensual")
	}
	tickets, monthly := body[:split], body[split:]
	for _, want := range []string{"error formato tickets", "error nombre tickets", "error general"} {
		if !strings.Contains(tickets, want) {
			t.Errorf("falta %q en la sección de tickets", want)
		}
		if strings.Contains(monthly, "error formato tickets") || strings.Contains(monthly, "error nombre tickets") {
			t.Error("los errores de tickets no deben aparecer en el informe")
		}
	}
	for _, want := range []string{"error mes", "error formato informe", "error nombre informe"} {
		if !strings.Contains(monthly, want) {
			t.Errorf("falta %q en la sección del informe", want)
		}
		if strings.Contains(tickets, want) {
			t.Errorf("%q no debe aparecer en la sección de tickets", want)
		}
	}
}

func TestExportPageEscapesUserInput(t *testing.T) {
	evil := `"><script>alert(1)</script>`
	body := renderBody(t, "export", exportPage(Page{
		Error:       evil,
		FieldErrors: map[string]string{"filename": evil, "monthly_month": evil},
		Filters:     map[string]string{"q": evil, "category": evil, "tag": evil},
		Form:        map[string]string{"filename": evil, "monthly_filename": evil, "monthly_month": evil},
		Assignees:   []*models.User{{ID: 1, Name: evil}},
	}))
	if strings.Contains(body, "<script>alert") {
		t.Errorf("el HTML no escapó la entrada del usuario:\n%s", body)
	}
}

func TestTicketsPageLinksToTheExportWithTheCurrentSearch(t *testing.T) {
	with := renderBody(t, "tickets", ticketsPage(Page{ExportURL: "/app/export?q=vpn&status=open"}))
	if !strings.Contains(with, `href="/app/export?q=vpn&amp;status=open"`) || !strings.Contains(with, "Exportar estos resultados") {
		t.Error("falta el enlace para exportar los resultados")
	}
	if strings.Contains(renderBody(t, "tickets", ticketsPage(Page{})), "Exportar estos resultados") {
		t.Error("sin URL de exportación no debe mostrarse el enlace")
	}
}

func TestNavigationLinksToExportForEveryRole(t *testing.T) {
	for _, role := range []models.Role{models.RoleGlobalAdmin, models.RoleOrgAdmin, models.RoleAgent, models.RoleCustomer} {
		body := renderBody(t, "home", Page{Title: "x", User: &models.User{ID: 1, Name: "U", Email: "u@x.test", Role: role}})
		if !strings.Contains(body, `href="/app/export"`) {
			t.Errorf("%s no ve el enlace a Exportar", role)
		}
	}
	if strings.Contains(renderBody(t, "login", Page{Title: "x"}), `href="/app/export"`) {
		t.Error("un visitante no ve el enlace a Exportar")
	}
}

func TestFilterFieldsAreIdenticalInListAndExport(t *testing.T) {
	p := ticketsPage(Page{Filters: map[string]string{}, Assignees: []*models.User{{ID: 8, Name: "Ana"}}})
	list := renderBody(t, "tickets", p)
	exp := renderBody(t, "export", exportPage(Page{Filters: map[string]string{}, Assignees: []*models.User{{ID: 8, Name: "Ana"}}}))
	for _, field := range []string{`name="q"`, `name="status"`, `name="priority"`, `name="category"`, `name="tag"`, `name="assignee_id"`, `name="created_from"`, `name="created_to"`, `name="sort"`, `name="dir"`} {
		if strings.Count(list, field) == 0 || strings.Count(list, field) != strings.Count(exp, field) {
			t.Errorf("%s: %d veces en el listado y %d en la exportación", field, strings.Count(list, field), strings.Count(exp, field))
		}
	}
}

// ---------- Auditoría ----------

func auditPage(p Page) Page {
	p.Title = "Auditoría"
	if p.User == nil {
		p.User = &models.User{ID: 1, Name: "Ana", Role: models.RoleGlobalAdmin}
	}
	if p.Filters == nil {
		p.Filters = map[string]string{"dir": "desc"}
	}
	p.AuditOptions = []Option{{Value: "ticket.*", Label: "Todas las de Tickets"}, {Value: "login", Label: "Inicio de sesión"}}
	p.EntityTypes = models.EntityTypes
	return p
}

func auditEvent() *models.AuditEvent {
	actor, ent, org := int64(4), int64(31), int64(2)
	return &models.AuditEvent{
		ID: 9, CreatedAt: time.Date(2025, 3, 1, 10, 20, 30, 0, time.UTC), ActorID: &actor, ActorName: "Eva Agente", ActorEmail: "eva@x.test",
		OrganizationID: &org, Action: models.ActionTicketAssign, EntityType: models.EntityTicket, EntityID: &ent,
		Details: []byte(`{"assignee_id":7}`), IP: "10.0.0.7",
	}
}

func TestAuditPageRowsAndFormatting(t *testing.T) {
	body := renderBody(t, "audit", auditPage(Page{AuditEvents: []*models.AuditEvent{auditEvent()}, Total: 1, ShowOrganization: true}))
	for _, want := range []string{
		"01/03/2025 10:20:30", "Eva Agente", "eva@x.test", "#4", "ticket.assign", models.AuditActionLabel(models.ActionTicketAssign),
		"ticket #31", "10.0.0.7", "<th>Org.</th>", "1 entrada(s) en total",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q en la página:\n%s", want, body)
		}
	}
	if !strings.Contains(body, "assignee_id") || !strings.Contains(body, "<code>") {
		t.Errorf("faltan los datos del cambio:\n%s", body)
	}
	if strings.Contains(body, "No hay entradas") || strings.Contains(body, "pager") {
		t.Error("con resultados y una sola página no se muestran el aviso de vacío ni el paginador")
	}
}

func TestAuditPageOrganizationColumnOnlyForGlobalAdmin(t *testing.T) {
	ev := []*models.AuditEvent{auditEvent()}
	if body := renderBody(t, "audit", auditPage(Page{AuditEvents: ev, ShowOrganization: false, User: &models.User{ID: 2, Name: "Olga", Role: models.RoleOrgAdmin}})); strings.Contains(body, "<th>Org.</th>") {
		t.Error("el administrador de organización no ve la columna de organización")
	}
}

func TestAuditPageSystemEventAndEmptyEntity(t *testing.T) {
	ev := &models.AuditEvent{ID: 1, CreatedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC), Action: models.ActionLogin, Details: []byte(`{}`)}
	body := renderBody(t, "audit", auditPage(Page{AuditEvents: []*models.AuditEvent{ev}, Total: 1}))
	if !strings.Contains(body, "Sistema") || !strings.Contains(body, "02/01/2025 03:04:05") {
		t.Errorf("evento sin usuario:\n%s", body)
	}
}

func TestAuditPageEmpty(t *testing.T) {
	body := renderBody(t, "audit", auditPage(Page{}))
	if !strings.Contains(body, "No hay entradas que coincidan") || !strings.Contains(body, "0 entrada(s) en total") {
		t.Errorf("estado vacío:\n%s", body)
	}
}

func TestAuditPageEscapesEventContent(t *testing.T) {
	evil := `<script>alert(1)</script>`
	ev := auditEvent()
	ev.ActorName, ev.ActorEmail, ev.IP = evil, evil, evil
	ev.Details = []byte(`{"title":"` + evil + `"}`)
	body := renderBody(t, "audit", auditPage(Page{
		AuditEvents: []*models.AuditEvent{ev}, Total: 1, ShowOrganization: true,
		Error: evil, Filters: map[string]string{"user_id": `"><script>x</script>`, "from": evil, "dir": "desc"},
	}))
	if strings.Contains(body, "<script>alert(1)") || strings.Contains(body, "<script>x</script>") {
		t.Errorf("la página no escapa el contenido:\n%s", body)
	}
}

func TestAuditPageFilterFormKeepsValues(t *testing.T) {
	body := renderBody(t, "audit", auditPage(Page{Filters: map[string]string{
		"action": "ticket.*", "user_id": "4", "entity_type": "ticket", "entity_id": "31", "from": "2025-03-01", "to": "2025-03-31", "dir": "asc",
	}}))
	for _, want := range []string{
		`<option value="ticket.*" selected>`, `name="user_id" type="number" min="1" value="4"`, `<option value="ticket" selected>`,
		`value="31"`, `value="2025-03-01"`, `value="2025-03-31"`, `<option value="asc" selected>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `<option value="desc" selected>`) || strings.Contains(body, `<option value="login" selected>`) {
		t.Error("solo debe quedar seleccionada la opción activa")
	}
	// El formulario es GET, para que la búsqueda se pueda enlazar, y no lleva campo CSRF ni cuerpo.
	if !strings.Contains(body, `method="get" action="/app/audit"`) {
		t.Errorf("el formulario debe ser GET a /app/audit:\n%s", body)
	}
}

func TestAuditPagePager(t *testing.T) {
	body := renderBody(t, "audit", auditPage(Page{Total: 120, PrevURL: "/app/audit?offset=0", NextURL: "/app/audit?offset=100"}))
	if !strings.Contains(body, `href="/app/audit?offset=0"`) || !strings.Contains(body, `href="/app/audit?offset=100"`) {
		t.Errorf("paginador:\n%s", body)
	}
	if body = renderBody(t, "audit", auditPage(Page{Total: 3, NextURL: "/app/audit?offset=50"})); strings.Contains(body, "Anterior") {
		t.Error("sin PrevURL no hay enlace «Anterior»")
	}
}

func TestNavigationLinksToAuditOnlyForAdmins(t *testing.T) {
	has := func(role models.Role) bool {
		return strings.Contains(renderBody(t, "home", Page{Title: "x", User: &models.User{ID: 1, Name: "U", Email: "u@x.test", Role: role}}), `href="/app/audit"`)
	}
	if !has(models.RoleGlobalAdmin) || !has(models.RoleOrgAdmin) {
		t.Error("los administradores ven el enlace a Auditoría")
	}
	if has(models.RoleAgent) || has(models.RoleCustomer) {
		t.Error("agentes y clientes no ven el enlace a Auditoría")
	}
	if strings.Contains(renderBody(t, "login", Page{Title: "x"}), `href="/app/audit"`) {
		t.Error("un visitante no ve el enlace a Auditoría")
	}
}
