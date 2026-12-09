package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
)

func parse(t *testing.T, raw string) services.TicketQuery {
	t.Helper()
	v, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	q, err := parseTicketQuery(v)
	if err != nil {
		t.Fatalf("parseTicketQuery(%q): %v", raw, err)
	}
	return q
}

func parseErr(t *testing.T, raw string) *queryError {
	t.Helper()
	v, _ := url.ParseQuery(raw)
	_, err := parseTicketQuery(v)
	var qe *queryError
	if !errors.As(err, &qe) {
		t.Fatalf("parseTicketQuery(%q): se esperaba un queryError, got %v", raw, err)
	}
	return qe
}

func TestParseTicketQueryAllParameters(t *testing.T) {
	q := parse(t, "q=error+vpn&status=open&status=in_progress&priority=high,urgent&category=Red&tag=vpn&tag=remoto"+
		"&assignee_id=7&organization_id=3&created_from=2025-01-10&created_to=2025-01-31&updated_from=2025-02-01T10:00:00Z"+
		"&updated_to=2025-02-28&sort=priority&dir=desc&limit=25&offset=50")

	if q.Q != "error vpn" || q.Category != "Red" || q.Sort != "priority" || q.Dir != "desc" || q.Limit != 25 || q.Offset != 50 {
		t.Errorf("escalares: %+v", q)
	}
	if !slices.Equal(q.Statuses, []models.TicketStatus{"open", "in_progress"}) ||
		!slices.Equal(q.Priorities, []models.TicketPriority{"high", "urgent"}) ||
		!slices.Equal(q.Tags, []string{"vpn", "remoto"}) {
		t.Errorf("listas: %v %v %v", q.Statuses, q.Priorities, q.Tags)
	}
	if q.AssigneeID == nil || *q.AssigneeID != 7 || q.Unassigned || q.OrganizationID == nil || *q.OrganizationID != 3 {
		t.Errorf("identificadores: %+v", q)
	}
	utc := func(y int, m time.Month, d, h, min, s int) time.Time {
		return time.Date(y, m, d, h, min, s, 0, time.UTC)
	}
	if !q.CreatedFrom.Equal(utc(2025, 1, 10, 0, 0, 0)) {
		t.Errorf("created_from (fecha sin hora = inicio del día): %v", q.CreatedFrom)
	}
	if !q.CreatedTo.Equal(utc(2025, 1, 31, 23, 59, 59)) {
		t.Errorf("created_to (fecha sin hora = fin del día): %v", q.CreatedTo)
	}
	if !q.UpdatedFrom.Equal(utc(2025, 2, 1, 10, 0, 0)) || !q.UpdatedTo.Equal(utc(2025, 2, 28, 23, 59, 59)) {
		t.Errorf("rango de actualización: %v – %v", q.UpdatedFrom, q.UpdatedTo)
	}
}

func TestParseTicketQueryDefaultsAndEmptyValues(t *testing.T) {
	zero := parse(t, "")
	if zero.Q != "" || zero.Statuses != nil || zero.Tags != nil || zero.AssigneeID != nil || zero.Unassigned ||
		zero.CreatedFrom != nil || zero.Limit != 0 || zero.Offset != 0 {
		t.Errorf("sin parámetros: %+v", zero)
	}
	// Un formulario HTML envía todos los campos aunque estén vacíos.
	empty := parse(t, "q=&status=&priority=&category=&tag=&assignee_id=&organization_id=&created_from=&created_to=&sort=&dir=&limit=&offset=")
	if empty.Q != "" || empty.Statuses != nil || empty.Priorities != nil || empty.Tags != nil || empty.AssigneeID != nil ||
		empty.CreatedFrom != nil || empty.CreatedTo != nil || empty.Sort != "" {
		t.Errorf("valores vacíos deben ignorarse: %+v", empty)
	}
	if got := parse(t, "q=%20%20hola%20%20").Q; got != "hola" {
		t.Errorf("q debe recortarse: %q", got)
	}
}

func TestParseTicketQueryAssigneeAndLists(t *testing.T) {
	if q := parse(t, "assignee_id=none"); !q.Unassigned || q.AssigneeID != nil {
		t.Errorf("none: %+v", q)
	}
	if q := parse(t, "status=%20open%20,%20,closed&tag=a,b&tag=c"); !slices.Equal(q.Statuses, []models.TicketStatus{"open", "closed"}) ||
		!slices.Equal(q.Tags, []string{"a", "b", "c"}) {
		t.Errorf("listas con comas y espacios: %v %v", q.Statuses, q.Tags)
	}
	// Los valores no se validan aquí: lo hace el servicio.
	if q := parse(t, "status=nonsense&sort=whatever"); q.Statuses[0] != "nonsense" || q.Sort != "whatever" {
		t.Errorf("el parseo no valida enumeraciones: %+v", q)
	}
}

func TestParseTicketQueryTimeZones(t *testing.T) {
	q := parse(t, "created_from="+url.QueryEscape("2025-03-01T12:00:00+02:00")+"&created_to="+url.QueryEscape("2025-03-01T12:00:00+02:00"))
	want := time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC)
	if !q.CreatedFrom.Equal(want) || q.CreatedFrom.Location() != time.UTC {
		t.Errorf("RFC 3339 con zona horaria debe pasarse a UTC: %v", q.CreatedFrom)
	}
	if !q.CreatedTo.Equal(want) {
		t.Errorf("RFC 3339 en created_to es inclusivo tal cual: %v", q.CreatedTo)
	}
}

func TestParseTicketQueryErrors(t *testing.T) {
	cases := map[string]string{
		"unknown=1":                     "unknown",
		"sort=id&order=asc":             "order",
		"q=a&q=b":                       "q",
		"sort=id&sort=title":            "sort",
		"limit=-1":                      "limit",
		"limit=abc":                     "limit",
		"limit=1.5":                     "limit",
		"offset=-3":                     "offset",
		"offset=x":                      "offset",
		"assignee_id=abc":               "assignee_id",
		"assignee_id=0":                 "assignee_id",
		"assignee_id=-4":                "assignee_id",
		"organization_id=abc":           "organization_id",
		"organization_id=0":             "organization_id",
		"created_from=ayer":             "created_from",
		"created_from=2025-13-40":       "created_from",
		"created_to=10/01/2025":         "created_to",
		"updated_from=2025-01-01T25:00": "updated_from",
		"updated_to=mañana":             "updated_to",
		"assignee_id=1&assignee_id=2":   "assignee_id",
	}
	for raw, param := range cases {
		if qe := parseErr(t, raw); qe.Param != param || qe.Message == "" {
			t.Errorf("%q: parámetro %q (%s), se esperaba %q", raw, qe.Param, qe.Message, param)
		}
	}
}

// ---------- API ----------

type recTickets struct {
	stubTickets
	query       services.TicketQuery
	listed      bool
	statsCalled bool
	create      services.CreateTicketInput
	update      services.UpdateTicketInput
	assignedTo  int64
	statusSet   models.TicketStatus
	listErr     error
}

func (r *recTickets) List(_ context.Context, _ *models.User, q services.TicketQuery) (*models.Page[*models.Ticket], error) {
	r.query, r.listed = q, true
	if r.listErr != nil {
		return nil, r.listErr
	}
	return &models.Page[*models.Ticket]{Items: []*models.Ticket{}, Limit: 50}, nil
}
func (r *recTickets) Stats(_ context.Context, _ *models.User, q services.TicketQuery) (*models.TicketStats, error) {
	r.query, r.statsCalled = q, true
	if r.listErr != nil {
		return nil, r.listErr
	}
	return &models.TicketStats{ByStatus: map[models.TicketStatus]int{}}, nil
}
func (r *recTickets) Create(_ context.Context, _ *models.User, in services.CreateTicketInput) (*models.Ticket, error) {
	r.create = in
	return &models.Ticket{ID: 1, Title: in.Title, Tags: []string{}}, nil
}
func (r *recTickets) Update(_ context.Context, _ *models.User, _ int64, in services.UpdateTicketInput) (*models.Ticket, error) {
	r.update = in
	return &models.Ticket{ID: 1, Tags: []string{}}, nil
}
func (r *recTickets) Assign(_ context.Context, _ *models.User, _ int64, assignee int64) (*models.Ticket, error) {
	r.assignedTo = assignee
	return &models.Ticket{ID: 1, Tags: []string{}}, nil
}
func (r *recTickets) ChangeStatus(_ context.Context, _ *models.User, _ int64, s models.TicketStatus) (*models.Ticket, error) {
	r.statusSet = s
	return &models.Ticket{ID: 1, Status: s, Tags: []string{}}, nil
}
func (r *recTickets) Unassign(context.Context, *models.User, int64) (*models.Ticket, error) {
	return &models.Ticket{ID: 1, Tags: []string{}}, nil
}
func (r *recTickets) Delete(context.Context, *models.User, int64) error { return nil }

func ticketRouter(t *testing.T, tk TicketService) http.Handler {
	t.Helper()
	return routerWithTickets(t, tk)
}

func TestTicketRoutesRequireBearerToken(t *testing.T) {
	h := ticketRouter(t, &recTickets{})
	for _, rt := range [][2]string{
		{"POST", "/api/v1/tickets"}, {"GET", "/api/v1/tickets"}, {"GET", "/api/v1/tickets/stats"},
		{"GET", "/api/v1/tickets/1"}, {"PATCH", "/api/v1/tickets/1"}, {"PUT", "/api/v1/tickets/1/status"},
		{"PUT", "/api/v1/tickets/1/assignee"}, {"DELETE", "/api/v1/tickets/1/assignee"}, {"DELETE", "/api/v1/tickets/1"},
	} {
		rec := do(h, rt[0], rt[1], `{}`, nil)
		if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "missing_token" {
			t.Errorf("%s %s sin token: estado %d / %q", rt[0], rt[1], rec.Code, errorCode(t, rec))
		}
	}
}

func TestTicketErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{services.ErrForbidden, http.StatusForbidden, "forbidden"},
		{services.ErrNotFound, http.StatusNotFound, "not_found"},
		{services.ErrOrganizationRequired, http.StatusForbidden, "organization_required"},
		{services.ErrOrganizationInactive, http.StatusConflict, "organization_inactive"},
		{&services.ValidationError{Fields: map[string]string{"title": "mal"}}, http.StatusUnprocessableEntity, "validation_error"},
		{errors.New("fallo con 10.0.0.9"), http.StatusInternalServerError, "internal_error"},
	}
	routes := []struct{ method, path, body string }{
		{"POST", "/api/v1/tickets", `{"title":"T","description":"D"}`},
		{"GET", "/api/v1/tickets/1", ""},
		{"PATCH", "/api/v1/tickets/1", `{"title":"T"}`},
		{"PUT", "/api/v1/tickets/1/status", `{"status":"open"}`},
		{"PUT", "/api/v1/tickets/1/assignee", `{"assignee_id":2}`},
		{"DELETE", "/api/v1/tickets/1/assignee", ""},
		{"DELETE", "/api/v1/tickets/1", ""},
	}
	for _, c := range cases {
		h := ticketRouter(t, stubTickets{err: c.err})
		for _, rt := range routes {
			rec := do(h, rt.method, rt.path, rt.body, bearer)
			if rec.Code != c.status || errorCode(t, rec) != c.code {
				t.Errorf("%s %s con %v: estado %d / %q, se esperaba %d / %q", rt.method, rt.path, c.err, rec.Code, errorCode(t, rec), c.status, c.code)
			}
			if strings.Contains(rec.Body.String(), "10.0.0.9") {
				t.Errorf("%s %s filtra el error interno", rt.method, rt.path)
			}
		}
	}
}

func TestTicketListParametersReachTheService(t *testing.T) {
	rec := &recTickets{}
	h := ticketRouter(t, rec)

	r := do(h, "GET", "/api/v1/tickets?q=vpn&status=open,closed&priority=urgent&tag=a&assignee_id=none&sort=title&dir=desc&limit=5&offset=10", "", bearer)
	if r.Code != http.StatusOK || !rec.listed {
		t.Fatalf("estado %d", r.Code)
	}
	q := rec.query
	if q.Q != "vpn" || len(q.Statuses) != 2 || len(q.Priorities) != 1 || !q.Unassigned || q.Sort != "title" || q.Dir != "desc" || q.Limit != 5 || q.Offset != 10 {
		t.Errorf("consulta: %+v", q)
	}

	r = do(h, "GET", "/api/v1/tickets/stats?priority=high&tag=a", "", bearer)
	if r.Code != http.StatusOK || !rec.statsCalled || len(rec.query.Priorities) != 1 {
		t.Errorf("stats: estado %d, consulta %+v", r.Code, rec.query)
	}
	if !strings.Contains(r.Body.String(), `"by_status"`) || !strings.Contains(r.Body.String(), `"total"`) {
		t.Errorf("cuerpo de stats: %s", r.Body.String())
	}
}

func TestTicketListRejectsBadParametersBeforeCallingTheService(t *testing.T) {
	for _, q := range []string{"unknown=1", "limit=-1", "offset=x", "created_from=ayer", "assignee_id=0", "q=a&q=b"} {
		rec := &recTickets{}
		h := ticketRouter(t, rec)
		for _, path := range []string{"/api/v1/tickets?", "/api/v1/tickets/stats?"} {
			r := do(h, "GET", path+q, "", bearer)
			if r.Code != http.StatusBadRequest || errorCode(t, r) != "invalid_query" || rec.listed || rec.statsCalled {
				t.Errorf("%s%s: estado %d / %q, servicio llamado=%v", path, q, r.Code, errorCode(t, r), rec.listed || rec.statsCalled)
			}
		}
	}
}

func TestTicketListValidationErrorsAre400NotValidation422(t *testing.T) {
	rec := &recTickets{listErr: &services.ValidationError{Fields: map[string]string{"sort": "campo de ordenación no válido"}}}
	h := ticketRouter(t, rec)
	for _, path := range []string{"/api/v1/tickets?sort=x", "/api/v1/tickets/stats?sort=x"} {
		r := do(h, "GET", path, "", bearer)
		if r.Code != http.StatusBadRequest || errorCode(t, r) != "invalid_query" || !strings.Contains(r.Body.String(), `"sort"`) {
			t.Errorf("%s: estado %d, cuerpo %s", path, r.Code, r.Body.String())
		}
	}
	// El resto de errores del servicio se traducen como siempre.
	rec.listErr = services.ErrNotFound
	if r := do(h, "GET", "/api/v1/tickets?organization_id=9", "", bearer); r.Code != http.StatusNotFound {
		t.Errorf("estado %d", r.Code)
	}
}

func TestTicketStatsRouteIsNotCapturedByIDRoute(t *testing.T) {
	rec := &recTickets{}
	h := ticketRouter(t, rec)
	if r := do(h, "GET", "/api/v1/tickets/stats", "", bearer); r.Code != http.StatusOK || !rec.statsCalled {
		t.Errorf("estado %d, stats llamado=%v", r.Code, rec.statsCalled)
	}
}

func TestTicketRequestBodies(t *testing.T) {
	rec := &recTickets{}
	h := ticketRouter(t, rec)

	r := do(h, "POST", "/api/v1/tickets", `{"title":"T","description":"D","priority":"high","category":"Red","tags":["a","b"],"organization_id":4}`, bearer)
	if r.Code != http.StatusCreated {
		t.Fatalf("crear: estado %d", r.Code)
	}
	c := rec.create
	if c.Title != "T" || c.Description != "D" || c.Priority != "high" || c.Category != "Red" || !slices.Equal(c.Tags, []string{"a", "b"}) ||
		c.OrganizationID == nil || *c.OrganizationID != 4 {
		t.Errorf("crear: %+v", c)
	}

	// En PATCH, un campo ausente o null no se modifica; una lista vacía borra las etiquetas.
	do(h, "PATCH", "/api/v1/tickets/1", `{"title":"Nuevo","tags":null}`, bearer)
	if rec.update.Title == nil || *rec.update.Title != "Nuevo" || rec.update.Tags != nil || rec.update.Priority != nil || rec.update.Description != nil {
		t.Errorf("campos ausentes o null: %+v", rec.update)
	}
	do(h, "PATCH", "/api/v1/tickets/1", `{"tags":[]}`, bearer)
	if rec.update.Tags == nil || len(*rec.update.Tags) != 0 {
		t.Errorf("tags vacío debe llegar como lista vacía: %+v", rec.update.Tags)
	}
	do(h, "PATCH", "/api/v1/tickets/1", `{"description":""}`, bearer)
	if rec.update.Description == nil || *rec.update.Description != "" {
		t.Errorf("una cadena vacía debe llegar (y el servicio la rechaza): %+v", rec.update.Description)
	}

	do(h, "PUT", "/api/v1/tickets/1/status", `{"status":"resolved"}`, bearer)
	if rec.statusSet != models.StatusResolved {
		t.Errorf("estado: %q", rec.statusSet)
	}
	do(h, "PUT", "/api/v1/tickets/1/assignee", `{"assignee_id":9}`, bearer)
	if rec.assignedTo != 9 {
		t.Errorf("agente: %d", rec.assignedTo)
	}
	if r := do(h, "DELETE", "/api/v1/tickets/1", "", bearer); r.Code != http.StatusNoContent || r.Body.Len() != 0 {
		t.Errorf("eliminar: estado %d, cuerpo %q", r.Code, r.Body.String())
	}
	if r := do(h, "DELETE", "/api/v1/tickets/1/assignee", "", bearer); r.Code != http.StatusOK {
		t.Errorf("quitar agente: estado %d", r.Code)
	}
}

func TestTicketRequestBodyErrors(t *testing.T) {
	h := ticketRouter(t, &recTickets{})
	cases := []struct {
		name, method, path, body string
		status                   int
		code                     string
	}{
		{"campo desconocido al crear", "POST", "/api/v1/tickets", `{"title":"T","description":"D","status":"closed"}`, 400, "invalid_json"},
		{"creador en el cuerpo", "POST", "/api/v1/tickets", `{"title":"T","description":"D","creator_id":1}`, 400, "invalid_json"},
		{"agente en el cuerpo al crear", "POST", "/api/v1/tickets", `{"title":"T","description":"D","assignee_id":2}`, 400, "invalid_json"},
		{"prioridad con tipo incorrecto", "POST", "/api/v1/tickets", `{"title":"T","description":"D","priority":3}`, 400, "invalid_json"},
		{"etiquetas con tipo incorrecto", "POST", "/api/v1/tickets", `{"title":"T","description":"D","tags":"a,b"}`, 400, "invalid_json"},
		{"organización con tipo incorrecto", "POST", "/api/v1/tickets", `{"title":"T","description":"D","organization_id":"x"}`, 400, "invalid_json"},
		{"cuerpo vacío", "POST", "/api/v1/tickets", ``, 400, "invalid_json"},
		{"estado en PATCH", "PATCH", "/api/v1/tickets/1", `{"status":"closed"}`, 400, "invalid_json"},
		{"agente en PATCH", "PATCH", "/api/v1/tickets/1", `{"assignee_id":2}`, 400, "invalid_json"},
		{"campo desconocido en estado", "PUT", "/api/v1/tickets/1/status", `{"status":"open","x":1}`, 400, "invalid_json"},
		{"asignar sin agente", "PUT", "/api/v1/tickets/1/assignee", `{}`, 422, "validation_error"},
		{"asignar con null", "PUT", "/api/v1/tickets/1/assignee", `{"assignee_id":null}`, 422, "validation_error"},
		{"agente con tipo incorrecto", "PUT", "/api/v1/tickets/1/assignee", `{"assignee_id":"2"}`, 400, "invalid_json"},
		{"id no numérico", "GET", "/api/v1/tickets/abc", ``, 404, "not_found"},
		{"id cero", "GET", "/api/v1/tickets/0", ``, 404, "not_found"},
		{"id negativo en PATCH", "PATCH", "/api/v1/tickets/-1", `{"title":"T"}`, 404, "not_found"},
		{"id desbordado", "DELETE", "/api/v1/tickets/99999999999999999999", ``, 404, "not_found"},
		{"id no numérico en estado", "PUT", "/api/v1/tickets/x/status", `{"status":"open"}`, 404, "not_found"},
		{"id no numérico en agente", "DELETE", "/api/v1/tickets/x/assignee", ``, 404, "not_found"},
	}
	for _, c := range cases {
		r := do(h, c.method, c.path, c.body, bearer)
		if r.Code != c.status || errorCode(t, r) != c.code {
			t.Errorf("%s: estado %d / %q, se esperaba %d / %q", c.name, r.Code, errorCode(t, r), c.status, c.code)
		}
	}
	for _, rt := range [][2]string{{"PUT", "/api/v1/tickets"}, {"POST", "/api/v1/tickets/1"}, {"GET", "/api/v1/tickets/1/status"}, {"POST", "/api/v1/tickets/stats"}} {
		if r := do(h, rt[0], rt[1], "", bearer); r.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: estado %d, se esperaba 405", rt[0], rt[1], r.Code)
		}
	}
}

// ---------- Panel web ----------

func TestWebTicketPagesRequireLogin(t *testing.T) {
	h := ticketRouter(t, &recTickets{})
	for _, path := range []string{"/app/tickets", "/app/tickets/new", "/app/tickets/1"} {
		if r := do(h, "GET", path, "", nil); r.Code != http.StatusSeeOther || r.Header().Get("Location") != "/app/login" {
			t.Errorf("GET %s: estado %d, Location %q", path, r.Code, r.Header().Get("Location"))
		}
	}
	form := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	for _, path := range []string{"/app/tickets", "/app/tickets/1", "/app/tickets/1/status", "/app/tickets/1/assignee", "/app/tickets/1/delete"} {
		if r := do(h, "POST", path, "title=x", form); r.Code != http.StatusSeeOther || r.Header().Get("Location") != "/app/login" {
			t.Errorf("POST %s: estado %d, Location %q", path, r.Code, r.Header().Get("Location"))
		}
	}
}

func TestWebTicketListShowsQueryErrorsWithoutCallingTheService(t *testing.T) {
	rec := &recTickets{}
	h := ticketRouter(t, rec)
	cookie := map[string]string{"Cookie": "ticketflow_session=t"}
	r := do(h, "GET", "/app/tickets?created_from=ayer", "", cookie)
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "Búsqueda no válida") || rec.listed {
		t.Errorf("estado %d, servicio llamado=%v", r.Code, rec.listed)
	}
	if strings.Contains(r.Body.String(), "ayer") && strings.Contains(r.Body.String(), "<script") {
		t.Error("la página no debe reflejar HTML del usuario")
	}

	// Un error de validación del servicio (por ejemplo un campo de orden desconocido) también se muestra.
	rec.listErr = &services.ValidationError{Fields: map[string]string{"sort": "campo de ordenación no válido"}}
	r = do(h, "GET", "/app/tickets?sort=x", "", cookie)
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "Búsqueda no válida") || !strings.Contains(r.Body.String(), "sort") {
		t.Errorf("error de validación: estado %d", r.Code)
	}
}

func TestWebTicketFormParsing(t *testing.T) {
	rec := &recTickets{}
	h := ticketRouter(t, rec)
	cookie := map[string]string{"Cookie": "ticketflow_session=t", "Content-Type": "application/x-www-form-urlencoded"}

	r := do(h, "POST", "/app/tickets", "title=Mi+ticket&description=Algo&priority=high&category=Red&tags=vpn%2C+remoto%2C%2C&organization_id=4", cookie)
	if r.Code != http.StatusSeeOther || r.Header().Get("Location") != "/app/tickets/1?notice=created" {
		t.Fatalf("estado %d, Location %q", r.Code, r.Header().Get("Location"))
	}
	c := rec.create
	if c.Title != "Mi ticket" || c.Priority != "high" || c.Category != "Red" || !slices.Equal(c.Tags, []string{"vpn", "remoto"}) ||
		c.OrganizationID == nil || *c.OrganizationID != 4 {
		t.Errorf("formulario: %+v", c)
	}
	if r := do(h, "POST", "/app/tickets", "title=T&description=D&organization_id=abc", cookie); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("organización no numérica: estado %d", r.Code)
	}

	// La categoría vacía en la edición deja la actual; las etiquetas vacías las borran.
	do(h, "POST", "/app/tickets/1", "title=T&description=D&priority=low&category=&tags=", cookie)
	if rec.update.Category != nil || rec.update.Tags == nil || len(*rec.update.Tags) != 0 || *rec.update.Priority != models.PriorityLow {
		t.Errorf("edición: category=%v tags=%v", rec.update.Category, rec.update.Tags)
	}

	if r := do(h, "POST", "/app/tickets/1/assignee", "assignee_id=abc", cookie); r.Header().Get("Location") != "/app/tickets/1?error=assignee" {
		t.Errorf("agente no numérico: Location %q", r.Header().Get("Location"))
	}
	if r := do(h, "POST", "/app/tickets/1/assignee", "assignee_id=7", cookie); r.Header().Get("Location") != "/app/tickets/1?notice=assigned" || rec.assignedTo != 7 {
		t.Errorf("asignar: Location %q, agente %d", r.Header().Get("Location"), rec.assignedTo)
	}
	if r := do(h, "POST", "/app/tickets/1/assignee", "assignee_id=", cookie); r.Header().Get("Location") != "/app/tickets/1?notice=unassigned" {
		t.Errorf("desasignar: Location %q", r.Header().Get("Location"))
	}
	if r := do(h, "POST", "/app/tickets/1/status", "status=resolved", cookie); r.Header().Get("Location") != "/app/tickets/1?notice=status" || rec.statusSet != models.StatusResolved {
		t.Errorf("estado: Location %q", r.Header().Get("Location"))
	}
	if r := do(h, "POST", "/app/tickets/1/delete", "", cookie); r.Header().Get("Location") != "/app/tickets?notice=deleted" {
		t.Errorf("eliminar: Location %q", r.Header().Get("Location"))
	}
}

func TestWebTicketForbiddenAndNotFoundPages(t *testing.T) {
	cookie := map[string]string{"Cookie": "ticketflow_session=t", "Content-Type": "application/x-www-form-urlencoded"}
	for _, c := range []struct {
		err    error
		status int
		text   string
	}{
		{services.ErrForbidden, http.StatusForbidden, "Acceso denegado"},
		{services.ErrNotFound, http.StatusNotFound, "No encontrado"},
	} {
		h := ticketRouter(t, stubTickets{err: c.err})
		for _, rt := range [][2]string{
			{"GET", "/app/tickets/1"}, {"POST", "/app/tickets/1/status"}, {"POST", "/app/tickets/1/assignee"}, {"POST", "/app/tickets/1/delete"},
		} {
			r := do(h, rt[0], rt[1], "status=open&assignee_id=2", cookie)
			if r.Code != c.status || !strings.Contains(r.Body.String(), c.text) {
				t.Errorf("%s %s con %v: estado %d", rt[0], rt[1], c.err, r.Code)
			}
		}
	}
	h := ticketRouter(t, &recTickets{})
	if r := do(h, "GET", "/app/tickets/abc", "", cookie); r.Code != http.StatusNotFound {
		t.Errorf("id no numérico: estado %d", r.Code)
	}
}
