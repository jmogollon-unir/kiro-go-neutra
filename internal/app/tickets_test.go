package app

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// Los tickets de fixtures/tickets.json se numeran en el orden del archivo:
// 1-8 son de Acme y 9-12 de Globex. El cliente de Acme creó 1, 2, 4, 5 y 8;
// el agente creó 3 y 7; el administrador creó 6.
//
//	id  estado       prioridad  categoría  agente        creado
//	1   open         high       red        -             2025-01-10
//	2   in_progress  low        hardware   agente        2025-01-12
//	3   on_hold      medium     accesos    agente        2025-01-15
//	4   in_progress  urgent     software   orgadmin      2025-02-01
//	5   resolved     medium     software   agente        2025-02-03
//	6   closed       medium     accesos    agente        2025-02-10
//	7   open         low        correo     -             2025-03-01
//	8   open         high       hardware   -             2025-03-05

type ticketJSON struct {
	ID int `json:"id"`
}

// ticketIDs lista los identificadores de los tickets que devuelve el listado, en orden.
func (a *testApp) ticketIDs(token, query string) ([]int, int) {
	a.t.Helper()
	status, raw := a.api("GET", "/api/v1/tickets?"+query, token, nil)
	if status != http.StatusOK {
		a.t.Fatalf("GET /tickets?%s: estado %d: %s", query, status, raw)
	}
	body := decode(a.t, raw)
	var ids []int
	for _, it := range body["items"].([]any) {
		ids = append(ids, int(it.(m)["id"].(float64)))
	}
	return ids, int(body["total"].(float64))
}

func sameInts(a, b []int) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func (a *testApp) tpath(id int, rest string) string {
	return fmt.Sprintf("/api/v1/tickets/%d%s", id, rest)
}

// ---------- Fixtures y visibilidad ----------

func TestTicketFixturesAndVisibilityByRole(t *testing.T) {
	a := newTestApp(t, testConfig())
	cases := []struct {
		name string
		who  cred
		want []int
	}{
		{"administrador global", global, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}},
		{"administrador de Acme", acmeAdmin, []int{1, 2, 3, 4, 5, 6, 7, 8}},
		{"agente de Acme", acmeAgent, []int{1, 2, 3, 4, 5, 6, 7, 8}},
		{"cliente de Acme: solo los suyos", acmeCustomer, []int{1, 2, 4, 5, 8}},
		{"administrador de Globex", globexAdmin, []int{9, 10, 11, 12}},
		{"agente de Globex", globexAgent, []int{9, 10, 11, 12}},
		{"cliente de Globex: solo los suyos", globexCustomer, []int{9, 10}},
	}
	for _, c := range cases {
		ids, total := a.ticketIDs(a.token(c.who), "limit=200")
		if !sameInts(ids, c.want) || total != len(c.want) {
			t.Errorf("%s: %v (total %d), se esperaba %v", c.name, ids, total, c.want)
		}
	}
}

func TestTicketGetByIDRespectsScope(t *testing.T) {
	a := newTestApp(t, testConfig())
	cases := []struct {
		name   string
		who    cred
		id     int
		status int
	}{
		{"global, de Acme", global, 1, 200},
		{"global, de Globex", global, 9, 200},
		{"administrador, de su organización", acmeAdmin, 3, 200},
		{"agente, creado por un cliente", acmeAgent, 1, 200},
		{"cliente, el suyo", acmeCustomer, 1, 200},
		{"cliente, uno creado por el agente de su organización", acmeCustomer, 3, 404},
		{"cliente, uno creado por el administrador", acmeCustomer, 6, 404},
		{"administrador de Acme, de Globex", acmeAdmin, 9, 404},
		{"agente de Acme, de Globex", acmeAgent, 9, 404},
		{"cliente de Acme, de Globex", acmeCustomer, 9, 404},
		{"cliente de Globex, de Acme", globexCustomer, 1, 404},
		{"administrador de Globex, de Acme", globexAdmin, 1, 404},
		{"cliente de Globex, el otro de su organización", globexCustomer, 11, 404},
		{"inexistente", global, 999, 404},
		{"identificador no numérico", global, 0, 404},
	}
	for _, c := range cases {
		status, raw := a.api("GET", a.tpath(c.id, ""), a.token(c.who), nil)
		if status != c.status {
			t.Errorf("%s: estado %d (%s), se esperaba %d", c.name, status, raw, c.status)
		}
		if c.status == 404 && errCode(t, raw) != "not_found" {
			t.Errorf("%s: código %q", c.name, errCode(t, raw))
		}
	}

	status, raw := a.api("GET", a.tpath(4, ""), a.token(acmeAdmin), nil)
	tk := decode(t, raw)
	if status != 200 || tk["title"] != "Error 500 en el portal de facturación" || tk["priority"] != "urgent" || tk["status"] != "in_progress" ||
		tk["category"] != "software" || tk["organization_name"] != "Acme Soporte" || tk["creator_name"] != "Carlos Cliente" ||
		tk["assignee_name"] != "Oscar Administrador de Organización" || tk["created_at"] != "2025-02-01T14:45:00Z" {
		t.Errorf("ticket 4: %s", raw)
	}
	tags := tk["tags"].([]any)
	if len(tags) != 2 || tags[0] != "facturación" || tags[1] != "producción" {
		t.Errorf("etiquetas: %v", tags)
	}
	for _, id := range []int{1, 7} { // sin agente
		_, raw = a.api("GET", a.tpath(id, ""), a.token(acmeAdmin), nil)
		if decode(t, raw)["assignee_id"] != nil {
			t.Errorf("el ticket %d no tiene agente: %s", id, raw)
		}
	}
}

func TestTicketRoutesRequireAuthentication(t *testing.T) {
	a := newTestApp(t, testConfig())
	for _, rt := range [][2]string{
		{"GET", "/api/v1/tickets"}, {"GET", "/api/v1/tickets/stats"}, {"GET", "/api/v1/tickets/1"},
		{"POST", "/api/v1/tickets"}, {"DELETE", "/api/v1/tickets/1"},
	} {
		status, raw := a.api(rt[0], rt[1], "", nil)
		expect(t, rt[0]+" "+rt[1], status, raw, http.StatusUnauthorized, "missing_token")
	}
	status, raw := a.api("GET", "/api/v1/tickets", "token-inventado", nil)
	expect(t, "token inválido", status, raw, http.StatusUnauthorized, "invalid_token")
}

// ---------- Listado: búsqueda y filtros ----------

func TestTicketListTextSearch(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin, g := a.token(acmeAdmin), a.token(global)
	cases := []struct {
		query string
		want  []int
	}{
		{"q=vpn", []int{1}},
		{"q=VPN", []int{1}},
		{"q=Vpn+CONECTARME", []int{1}},
		{"q=facturación", []int{4}},
		{"q=FACTURACIÓN", []int{4}},
		{"q=%C3%93SCAR+N%C3%9A%C3%91EZ", []int{6}},
		{"q=óscar", []int{6}},
		{"q=producción", []int{4}},    // solo en la descripción
		{"q=correo", []int{6, 7}},     // título y descripción
		{"q=pantalla+rota", []int{8}}, // dos palabras en el mismo ticket
		{"q=pantalla+vpn", nil},       // todas las palabras en un mismo ticket
		{"q=acme", nil},               // el nombre de la organización no se busca
		{"q=nada-que-coincida", nil},
		{"q=%25", nil},             // un % es literal, no un comodín
		{"q=_", nil},               // un _ es literal
		{"q=%27+OR+1%3D1+--", nil}, // sin inyección
		{"q=%27%29%3B+DROP+TABLE+tickets%3B+--", nil},
		{"q=", []int{1, 2, 3, 4, 5, 6, 7, 8}},
	}
	for _, c := range cases {
		if ids, total := a.ticketIDs(admin, c.query); !sameInts(ids, c.want) || total != len(c.want) {
			t.Errorf("?%s: %v (total %d), se esperaba %v", c.query, ids, total, c.want)
		}
	}
	// El texto se busca solo dentro del ámbito del usuario.
	if ids, _ := a.ticketIDs(admin, "q=licencias"); len(ids) != 0 {
		t.Errorf("un administrador de Acme encontró tickets de Globex: %v", ids)
	}
	if ids, _ := a.ticketIDs(g, "q=licencias"); !sameInts(ids, []int{12}) {
		t.Errorf("el administrador global sí los ve: %v", ids)
	}
	if ids, _ := a.ticketIDs(g, "q=%25"); !sameInts(ids, []int{9}) { // "99 %" en el ticket 9
		t.Errorf("el símbolo %% se busca literalmente: %v", ids)
	}
	if ids, _ := a.ticketIDs(a.token(acmeCustomer), "q=correo"); len(ids) != 0 {
		t.Errorf("el cliente no debe encontrar tickets de otros: %v", ids)
	}
	if status, _ := a.api("GET", "/api/v1/tickets?limit=1", admin, nil); status != 200 {
		t.Error("la tabla debe seguir intacta")
	}
}

func TestTicketListFilters(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin, g := a.token(acmeAdmin), a.token(global)
	agentID := a.userID(admin, acmeID, acmeAgent.email)
	adminID := a.userID(admin, acmeID, acmeAdmin.email)

	cases := []struct {
		name  string
		query string
		want  []int
	}{
		{"un estado", "status=open", []int{1, 7, 8}},
		{"estados repetidos", "status=in_progress&status=on_hold", []int{2, 3, 4}},
		{"estados separados por comas", "status=open,closed", []int{1, 6, 7, 8}},
		{"una prioridad", "priority=urgent", []int{4}},
		{"varias prioridades", "priority=high,low", []int{1, 2, 7, 8}},
		{"categoría", "category=hardware", []int{2, 8}},
		{"categoría sin distinguir mayúsculas", "category=SOFTWARE", []int{4, 5}},
		{"una etiqueta", "tag=vpn", []int{1}},
		{"etiqueta con mayúsculas y acento", "tag=PRODUCCIÓN", []int{4}},
		{"varias etiquetas: todas", "tag=permisos&tag=finanzas", []int{3}},
		{"etiquetas que no coinciden juntas", "tag=permisos,vpn", nil},
		{"etiqueta inexistente", "tag=no-existe", nil},
		{"por agente", fmt.Sprintf("assignee_id=%d", agentID), []int{2, 3, 5, 6}},
		{"por otro agente", fmt.Sprintf("assignee_id=%d", adminID), []int{4}},
		{"sin asignar", "assignee_id=none", []int{1, 7, 8}},
		{"creado desde", "created_from=2025-02-10", []int{6, 7, 8}},
		{"creado hasta incluye todo el día", "created_to=2025-01-12", []int{1, 2}},
		{"rango de creación", "created_from=2025-02-01&created_to=2025-02-10", []int{4, 5, 6}},
		{"rango con instantes exactos", "created_from=2025-02-10T09:00:00Z&created_to=2025-02-10T09:00:00Z", []int{6}},
		{"un segundo después excluye", "created_from=2025-02-10T09:00:01Z", []int{7, 8}},
		{"rango de actualización", "updated_from=2025-03-01&updated_to=2025-03-31", []int{7, 8}},
		{"rango vacío", "created_from=2026-01-01", nil},
		{"organización propia indicada", fmt.Sprintf("organization_id=%d", acmeID), []int{1, 2, 3, 4, 5, 6, 7, 8}},
		{"combinados", fmt.Sprintf("status=in_progress&priority=urgent&category=software&tag=producción&q=portal&assignee_id=%d&created_from=2025-02-01", adminID), []int{4}},
		{"combinados sin coincidencia", "status=open&priority=urgent", nil},
		{"combinados: agente y estado", fmt.Sprintf("assignee_id=%d&status=resolved,closed", agentID), []int{5, 6}},
	}
	for _, c := range cases {
		ids, total := a.ticketIDs(admin, c.query)
		if !sameInts(ids, c.want) || total != len(c.want) {
			t.Errorf("%s (?%s): %v (total %d), se esperaba %v", c.name, c.query, ids, total, c.want)
		}
	}

	// Solo el administrador global puede elegir organización.
	if ids, _ := a.ticketIDs(g, fmt.Sprintf("organization_id=%d&limit=200", globexID)); !sameInts(ids, []int{9, 10, 11, 12}) {
		t.Errorf("global en Globex: %v", ids)
	}
	if ids, _ := a.ticketIDs(g, "tag=vpn&limit=200"); !sameInts(ids, []int{1}) {
		t.Errorf("global con etiqueta: %v", ids)
	}
	if ids, _ := a.ticketIDs(g, "category=red"); !sameInts(ids, []int{1, 10}) {
		t.Errorf("la categoría atraviesa organizaciones para el administrador global: %v", ids)
	}
	status, raw := a.api("GET", fmt.Sprintf("/api/v1/tickets?organization_id=%d", globexID), admin, nil)
	expect(t, "otra organización", status, raw, http.StatusNotFound, "not_found")
	status, raw = a.api("GET", fmt.Sprintf("/api/v1/tickets?organization_id=%d", acmeID), a.token(acmeCustomer), nil)
	if status != 200 {
		t.Errorf("un cliente puede indicar su propia organización: %d %s", status, raw)
	}
}

func TestTicketFiltersDoNotWidenCustomerScope(t *testing.T) {
	a := newTestApp(t, testConfig())
	cust := a.token(acmeCustomer)
	agentID := a.userID(a.token(acmeAdmin), acmeID, acmeAgent.email)
	// Tickets 3, 6 y 7 no los creó el cliente.
	for _, q := range []string{"status=on_hold", "status=closed", "category=accesos", "tag=finanzas", "q=carpeta", "category=correo", "assignee_id=none&q=correo"} {
		for _, id := range []int{3, 6, 7} {
			ids, _ := a.ticketIDs(cust, q)
			if slices.Contains(ids, id) {
				t.Errorf("?%s: el cliente ve el ticket %d, que no es suyo", q, id)
			}
		}
	}
	if ids, _ := a.ticketIDs(cust, fmt.Sprintf("assignee_id=%d", agentID)); !sameInts(ids, []int{2, 5}) {
		t.Errorf("sus tickets asignados al agente: %v", ids)
	}
}

func TestTicketListQueryErrors(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.token(acmeAdmin)
	for name, q := range map[string]string{
		"parámetro desconocido":     "foo=bar",
		"campo de orden inválido":   "sort=password_hash",
		"orden vacío con dir":       "sort=search_text",
		"dir inválido":              "dir=up",
		"estado inválido":           "status=nope",
		"prioridad inválida":        "priority=critical",
		"límite negativo":           "limit=-1",
		"límite no numérico":        "limit=abc",
		"offset no numérico":        "offset=x",
		"fecha inválida":            "created_from=ayer",
		"fecha imposible":           "created_to=2025-02-30",
		"fechas invertidas":         "created_from=2025-03-01&created_to=2025-01-01",
		"agente no numérico":        "assignee_id=abc",
		"agente y sin asignar":      "assignee_id=1,none",
		"etiqueta inválida":         "tag=dos+palabras",
		"parámetro repetido":        "q=a&q=b",
		"demasiadas palabras":       "q=a+b+c+d+e+f+g+h+i+j+k",
		"inyección en sort":         "sort=id%3BDROP+TABLE+tickets",
		"inyección con subconsulta": "sort=(SELECT+password_hash+FROM+users)",
		"inyección en dir":          "sort=id&dir=asc%3BDROP+TABLE+tickets",
	} {
		status, raw := a.api("GET", "/api/v1/tickets?"+q, admin, nil)
		if status != http.StatusBadRequest || errCode(t, raw) != "invalid_query" {
			t.Errorf("%s (?%s): estado %d (%s)", name, q, status, raw)
		}
		status, raw = a.api("GET", "/api/v1/tickets/stats?"+q, admin, nil)
		if name != "campo de orden inválido" && name != "orden vacío con dir" && name != "dir inválido" && name != "estado inválido" &&
			name != "inyección en sort" && name != "inyección con subconsulta" && name != "inyección en dir" {
			if status != http.StatusBadRequest {
				t.Errorf("stats %s: estado %d (%s)", name, status, raw)
			}
		}
	}
	status, raw := a.api("GET", "/api/v1/tickets?sort=title&bogus=1", admin, nil)
	if status != 400 || !strings.Contains(string(raw), "bogus") {
		t.Errorf("el error debe nombrar el parámetro: %d %s", status, raw)
	}
	// Los intentos de inyección no dañaron nada.
	if ids, total := a.ticketIDs(admin, ""); total != 8 || len(ids) != 8 {
		t.Errorf("la tabla debe seguir intacta: %v", ids)
	}
}

// ---------- Listado: orden y paginación ----------

func TestTicketListSorting(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.token(acmeAdmin)
	cases := []struct {
		query string
		want  []int
	}{
		{"", []int{8, 7, 6, 5, 4, 3, 2, 1}},                // por defecto: más recientes primero
		{"dir=asc", []int{1, 2, 3, 4, 5, 6, 7, 8}},         // solo dir
		{"sort=created_at", []int{1, 2, 3, 4, 5, 6, 7, 8}}, // con sort y sin dir: ascendente
		{"sort=created_at&dir=desc", []int{8, 7, 6, 5, 4, 3, 2, 1}},
		{"sort=id&dir=desc", []int{8, 7, 6, 5, 4, 3, 2, 1}},
		{"sort=id&dir=ASC", []int{1, 2, 3, 4, 5, 6, 7, 8}}, // dir sin distinguir mayúsculas
		{"sort=updated_at", []int{1, 2, 3, 4, 5, 6, 7, 8}},
		{"sort=title", []int{3, 6, 7, 4, 2, 1, 8, 5}}, // alfabético
		{"sort=title&dir=desc", []int{5, 8, 1, 2, 4, 7, 6, 3}},
		{"sort=priority&dir=desc", []int{4, 8, 1, 6, 5, 3, 7, 2}}, // urgent, high, medium, low
		{"sort=priority", []int{2, 7, 3, 5, 6, 1, 8, 4}},
		{"sort=status", []int{1, 7, 8, 2, 4, 3, 5, 6}}, // flujo: open → closed
		{"sort=status&dir=desc", []int{6, 5, 3, 4, 2, 8, 7, 1}},
		{"sort=category", []int{3, 6, 7, 2, 8, 1, 4, 5}},
		{"sort=creator_id", []int{6, 3, 7, 1, 2, 4, 5, 8}},
		{"sort=assignee_id", []int{1, 7, 8, 4, 2, 3, 5, 6}}, // sin asignar primero
		{"sort=organization_id", []int{1, 2, 3, 4, 5, 6, 7, 8}},
	}
	for _, c := range cases {
		if ids, _ := a.ticketIDs(admin, c.query); !slices.Equal(ids, c.want) {
			t.Errorf("?%s: %v, se esperaba %v", c.query, ids, c.want)
		}
	}

	// Cada campo permitido funciona en los dos sentidos, y description también.
	for _, field := range []string{"id", "title", "description", "priority", "status", "category", "organization_id", "creator_id", "assignee_id", "created_at", "updated_at"} {
		for _, dir := range []string{"asc", "desc"} {
			if ids, total := a.ticketIDs(admin, "sort="+field+"&dir="+dir); total != 8 || len(ids) != 8 {
				t.Errorf("sort=%s&dir=%s: %v", field, dir, ids)
			}
		}
	}

	// Ordenar con filtros activos y desde otra organización.
	g := a.token(global)
	if ids, _ := a.ticketIDs(g, "sort=organization_id&dir=desc&limit=4"); !sameInts(ids, []int{9, 10, 11, 12}) {
		t.Errorf("Globex primero: %v", ids)
	}
	if ids, _ := a.ticketIDs(admin, "status=open,in_progress&sort=priority&dir=desc"); !slices.Equal(ids, []int{4, 8, 1, 7, 2}) {
		t.Errorf("filtrado y ordenado: %v", ids)
	}
}

func TestTicketListPagination(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.token(acmeAdmin)

	var seen []int
	for offset := 0; offset < 8; offset += 3 {
		ids, total := a.ticketIDs(admin, fmt.Sprintf("limit=3&offset=%d&sort=priority&dir=desc", offset))
		if total != 8 {
			t.Errorf("total = %d", total)
		}
		seen = append(seen, ids...)
	}
	if !slices.Equal(seen, []int{4, 8, 1, 6, 5, 3, 7, 2}) {
		t.Errorf("las páginas deben encadenarse sin repetir ni saltar: %v", seen)
	}

	status, raw := a.api("GET", "/api/v1/tickets?limit=2&offset=2", admin, nil)
	page := decode(t, raw)
	if status != 200 || page["limit"].(float64) != 2 || page["offset"].(float64) != 2 || page["total"].(float64) != 8 || len(page["items"].([]any)) != 2 {
		t.Errorf("metadatos: %s", raw)
	}
	_, raw = a.api("GET", "/api/v1/tickets", admin, nil)
	if p := decode(t, raw); p["limit"].(float64) != 50 || p["offset"].(float64) != 0 {
		t.Errorf("valores por defecto: %s", raw)
	}
	_, raw = a.api("GET", "/api/v1/tickets?limit=100000", admin, nil)
	if decode(t, raw)["limit"].(float64) != 200 {
		t.Errorf("el límite máximo es 200: %s", raw)
	}
	_, raw = a.api("GET", "/api/v1/tickets?offset=100", admin, nil)
	if p := decode(t, raw); len(p["items"].([]any)) != 0 || p["total"].(float64) != 8 {
		t.Errorf("fuera de rango: %s", raw)
	}
}

// ---------- Recuento por estado ----------

func TestTicketStatsEndpoint(t *testing.T) {
	a := newTestApp(t, testConfig())
	stats := func(tok, query string) (int, map[string]float64, float64) {
		status, raw := a.api("GET", "/api/v1/tickets/stats?"+query, tok, nil)
		body := decode(t, raw)
		by := map[string]float64{}
		if m, ok := body["by_status"].(map[string]any); ok {
			for k, v := range m {
				by[k] = v.(float64)
			}
		}
		total, _ := body["total"].(float64)
		return status, by, total
	}
	want := func(open, prog, hold, res, closed float64) map[string]float64 {
		return map[string]float64{"open": open, "in_progress": prog, "on_hold": hold, "resolved": res, "closed": closed}
	}
	cases := []struct {
		name  string
		who   cred
		query string
		by    map[string]float64
		total float64
	}{
		{"administrador de Acme", acmeAdmin, "", want(3, 2, 1, 1, 1), 8},
		{"agente de Acme", acmeAgent, "", want(3, 2, 1, 1, 1), 8},
		{"cliente: solo sus tickets", acmeCustomer, "", want(2, 2, 0, 1, 0), 5},
		{"global: todos", global, "", want(5, 3, 1, 2, 1), 12},
		{"global: una organización", global, fmt.Sprintf("organization_id=%d", globexID), want(2, 1, 0, 1, 0), 4},
		{"administrador de Globex", globexAdmin, "", want(2, 1, 0, 1, 0), 4},
		{"con filtro de prioridad", acmeAdmin, "priority=high", want(2, 0, 0, 0, 0), 2},
		{"con búsqueda", acmeAdmin, "q=correo", want(1, 0, 0, 0, 1), 2},
		{"con etiqueta y categoría", acmeAdmin, "category=software", want(0, 1, 0, 1, 0), 2},
		{"sin coincidencias", acmeAdmin, "q=nada-que-coincida", want(0, 0, 0, 0, 0), 0},
		{"el filtro de estado se ignora", acmeAdmin, "status=closed", want(3, 2, 1, 1, 1), 8},
		{"el orden y la paginación se ignoran", acmeAdmin, "sort=title&dir=desc&limit=1&offset=5", want(3, 2, 1, 1, 1), 8},
		{"con rango de fechas", acmeAdmin, "created_from=2025-02-01&created_to=2025-02-28", want(0, 1, 0, 1, 1), 3},
	}
	for _, c := range cases {
		status, by, total := stats(a.token(c.who), c.query)
		if status != 200 || total != c.total || len(by) != 5 || !equalMaps(by, c.by) {
			t.Errorf("%s: estado %d, %v (total %v), se esperaba %v (total %v)", c.name, status, by, total, c.by, c.total)
		}
	}
	if status, _, _ := stats(a.token(acmeAdmin), fmt.Sprintf("organization_id=%d", globexID)); status != http.StatusNotFound {
		t.Errorf("otra organización: estado %d", status)
	}
}

func equalMaps(a, b map[string]float64) bool {
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return len(a) == len(b)
}

// ---------- Crear ----------

func TestAPICreateTicket(t *testing.T) {
	a := newTestApp(t, testConfig())
	cust := a.token(acmeCustomer)
	custID := a.userID(a.token(acmeAdmin), acmeID, acmeCustomer.email)

	status, raw := a.api("POST", "/api/v1/tickets", cust, m{
		"title": "  Pantalla azul al arrancar ", "description": "Aparece nada más encender el equipo.",
		"priority": "high", "category": "Hardware", "tags": []string{"Portátil", " ARRANQUE ", "portátil"},
	})
	tk := decode(t, raw)
	if status != http.StatusCreated || tk["title"] != "Pantalla azul al arrancar" || tk["priority"] != "high" || tk["status"] != "open" ||
		tk["category"] != "Hardware" || int(tk["organization_id"].(float64)) != acmeID || int(tk["creator_id"].(float64)) != custID ||
		tk["assignee_id"] != nil || tk["creator_name"] != "Carlos Cliente" || tk["organization_name"] != "Acme Soporte" {
		t.Fatalf("crear: %d %s", status, raw)
	}
	if tags := tk["tags"].([]any); len(tags) != 2 || tags[0] != "arranque" || tags[1] != "portátil" {
		t.Errorf("etiquetas normalizadas: %v", tags)
	}
	created, _ := time.Parse(time.RFC3339, tk["created_at"].(string))
	if time.Since(created) > time.Minute || tk["created_at"] != tk["updated_at"] {
		t.Errorf("fechas: %v / %v", tk["created_at"], tk["updated_at"])
	}
	id := int(tk["id"].(float64))

	// Valores por defecto.
	_, raw = a.api("POST", "/api/v1/tickets", cust, m{"title": "Mínimo", "description": "Solo lo necesario"})
	if min := decode(t, raw); min["priority"] != "medium" || min["category"] != "general" || len(min["tags"].([]any)) != 0 {
		t.Errorf("valores por defecto: %s", raw)
	}

	// Aparece donde debe y solo ahí.
	if ids, total := a.ticketIDs(cust, "limit=200"); total != 7 || !slices.Contains(ids, id) {
		t.Errorf("el cliente debe ver el nuevo ticket: %v", ids)
	}
	if _, total := a.ticketIDs(a.token(acmeAdmin), ""); total != 10 {
		t.Errorf("el administrador debe ver 10: %d", total)
	}
	if _, total := a.ticketIDs(a.token(globexAdmin), ""); total != 4 {
		t.Errorf("Globex no debe ver tickets de Acme: %d", total)
	}
	if ids, _ := a.ticketIDs(a.token(acmeAdmin), "q=pantalla+azul"); !sameInts(ids, []int{id}) {
		t.Errorf("el ticket nuevo debe encontrarse por texto: %v", ids)
	}
	if ids, _ := a.ticketIDs(a.token(acmeAdmin), "tag=portátil"); !sameInts(ids, []int{8, id}) { // el ticket 8 ya tenía esa etiqueta
		t.Errorf("y por etiqueta: %v", ids)
	}
}

func TestAPICreateTicketByEveryRole(t *testing.T) {
	a := newTestApp(t, testConfig())
	for name, c := range map[string]cred{"agente": acmeAgent, "administrador de organización": acmeAdmin, "cliente de Globex": globexCustomer} {
		tok := a.token(c)
		status, raw := a.api("POST", "/api/v1/tickets", tok, m{"title": "Creado por " + name, "description": "d"})
		tk := decode(t, raw)
		me := decode(t, func() []byte { _, r := a.api("GET", "/api/v1/auth/me", tok, nil); return r }())
		if status != 201 || tk["creator_id"] != me["id"] || tk["organization_id"] != me["organization_id"] {
			t.Errorf("%s: %d %s", name, status, raw)
		}
	}

	// El administrador global elige la organización.
	g := a.token(global)
	status, raw := a.api("POST", "/api/v1/tickets", g, m{"title": "T", "description": "d"})
	expect(t, "global sin organización", status, raw, http.StatusUnprocessableEntity, "validation_error")
	status, raw = a.api("POST", "/api/v1/tickets", g, m{"title": "T", "description": "d", "organization_id": 999})
	expect(t, "organización inexistente", status, raw, http.StatusNotFound, "not_found")
	status, raw = a.api("POST", "/api/v1/tickets", g, m{"title": "En Globex", "description": "d", "organization_id": globexID})
	if tk := decode(t, raw); status != 201 || int(tk["organization_id"].(float64)) != globexID {
		t.Errorf("global en Globex: %d %s", status, raw)
	}

	// Los demás no pueden crear en otra organización.
	status, raw = a.api("POST", "/api/v1/tickets", a.token(acmeAgent), m{"title": "T", "description": "d", "organization_id": globexID})
	expect(t, "agente en otra organización", status, raw, http.StatusNotFound, "not_found")
	if status, _ = a.api("POST", "/api/v1/tickets", a.token(acmeAgent), m{"title": "T", "description": "d", "organization_id": acmeID}); status != 201 {
		t.Errorf("indicar la propia organización es válido: %d", status)
	}

	// Organización desactivada.
	a.api("POST", a.orgPath(globexID, "/deactivate"), g, nil)
	status, raw = a.api("POST", "/api/v1/tickets", g, m{"title": "T", "description": "d", "organization_id": globexID})
	expect(t, "organización desactivada", status, raw, http.StatusConflict, "organization_inactive")
}

func TestAPICreateTicketValidationAndForbiddenFields(t *testing.T) {
	a := newTestApp(t, testConfig())
	cust := a.token(acmeCustomer)
	long := strings.Repeat("a", 201)
	for name, c := range map[string]struct {
		body  m
		field string
	}{
		"sin título":           {m{"description": "d"}, "title"},
		"título largo":         {m{"title": long, "description": "d"}, "title"},
		"sin descripción":      {m{"title": "T"}, "description"},
		"prioridad inválida":   {m{"title": "T", "description": "d", "priority": "critical"}, "priority"},
		"categoría larga":      {m{"title": "T", "description": "d", "category": strings.Repeat("c", 51)}, "category"},
		"etiqueta inválida":    {m{"title": "T", "description": "d", "tags": []string{"a b"}}, "tags"},
		"demasiadas etiquetas": {m{"title": "T", "description": "d", "tags": []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}}, "tags"},
	} {
		status, raw := a.api("POST", "/api/v1/tickets", cust, c.body)
		if status != 422 || decode(t, raw)["error"].(m)["fields"].(m)[c.field] == nil {
			t.Errorf("%s: %d %s", name, status, raw)
		}
	}
	// Estado, creador, agente, fechas e identificador no se pueden fijar al crear.
	for _, field := range []string{"status", "creator_id", "assignee_id", "created_at", "updated_at", "id"} {
		status, raw := a.api("POST", "/api/v1/tickets", cust, m{"title": "T", "description": "d", field: 1})
		expect(t, "campo "+field, status, raw, http.StatusBadRequest, "invalid_json")
	}
	if _, total := a.ticketIDs(a.token(acmeAdmin), ""); total != 8 {
		t.Errorf("las peticiones rechazadas no deben crear tickets: total %d", total)
	}
}

func TestAPICustomerWithoutOrganizationCannotCreateTickets(t *testing.T) {
	a := newTestApp(t, testConfig())
	a.api("POST", "/api/v1/auth/register", "", m{"email": "libre@example.com", "name": "Libre", "password": "clave-larga-1"})
	tok := a.login("libre@example.com", "clave-larga-1")

	status, raw := a.api("POST", "/api/v1/tickets", tok, m{"title": "T", "description": "d"})
	expect(t, "crear", status, raw, http.StatusForbidden, "organization_required")
	if ids, total := a.ticketIDs(tok, ""); total != 0 || len(ids) != 0 {
		t.Errorf("sin organización no hay tickets: %v", ids)
	}
	if status, _ = a.api("GET", a.tpath(1, ""), tok, nil); status != 404 {
		t.Errorf("ver un ticket ajeno: %d", status)
	}
}

// ---------- Actualizar ----------

func TestAPIUpdateTicket(t *testing.T) {
	a := newTestApp(t, testConfig())
	cust, agent := a.token(acmeCustomer), a.token(acmeAgent)

	status, raw := a.api("PATCH", a.tpath(1, ""), cust, m{"title": "Sin acceso a la red privada", "tags": []string{"Red", "VPN"}})
	tk := decode(t, raw)
	if status != 200 || tk["title"] != "Sin acceso a la red privada" || tk["priority"] != "high" || tk["category"] != "red" ||
		tk["status"] != "open" || len(tk["tags"].([]any)) != 2 {
		t.Fatalf("editar como cliente: %d %s", status, raw)
	}
	updated, _ := time.Parse(time.RFC3339, tk["updated_at"].(string))
	created, _ := time.Parse(time.RFC3339, tk["created_at"].(string))
	if !updated.After(created) || tk["created_at"] != "2025-01-10T09:30:00Z" {
		t.Errorf("updated_at debe avanzar y created_at no: %v / %v", tk["updated_at"], tk["created_at"])
	}

	// El índice de búsqueda sigue al cambio.
	admin := a.token(acmeAdmin)
	if ids, _ := a.ticketIDs(admin, "q=privada"); !sameInts(ids, []int{1}) {
		t.Errorf("el título nuevo debe encontrarse: %v", ids)
	}
	if ids, _ := a.ticketIDs(admin, "q=conectarme"); len(ids) != 0 {
		t.Errorf("el título viejo ya no debe encontrarse: %v", ids)
	}
	if ids, _ := a.ticketIDs(admin, "q=rechaza"); !sameInts(ids, []int{1}) { // la descripción no cambió
		t.Errorf("la descripción debe seguir buscándose: %v", ids)
	}

	status, raw = a.api("PATCH", a.tpath(1, ""), agent, m{"priority": "urgent", "category": "Redes", "description": "Nueva descripción"})
	if tk = decode(t, raw); status != 200 || tk["priority"] != "urgent" || tk["category"] != "Redes" || tk["description"] != "Nueva descripción" || tk["title"] != "Sin acceso a la red privada" {
		t.Errorf("editar como agente: %d %s", status, raw)
	}
	status, raw = a.api("PATCH", a.tpath(1, ""), agent, m{"tags": []string{}})
	if tk = decode(t, raw); status != 200 || len(tk["tags"].([]any)) != 0 {
		t.Errorf("una lista vacía borra las etiquetas: %d %s", status, raw)
	}
	if ids, _ := a.ticketIDs(admin, "tag=vpn"); len(ids) != 0 {
		t.Errorf("la etiqueta borrada ya no debe filtrar: %v", ids)
	}
}

func TestAPIUpdateTicketPermissionsAndValidation(t *testing.T) {
	a := newTestApp(t, testConfig())
	cust := a.token(acmeCustomer)

	for name, c := range map[string]struct {
		who cred
		id  int
	}{
		"cliente en un ticket que no creó":   {acmeCustomer, 3},
		"cliente de otra organización":       {globexCustomer, 1},
		"agente de otra organización":        {globexAgent, 1},
		"administrador de otra organización": {globexAdmin, 1},
	} {
		status, raw := a.api("PATCH", a.tpath(c.id, ""), a.token(c.who), m{"title": "Intruso"})
		expect(t, name, status, raw, http.StatusNotFound, "not_found")
	}
	_, raw := a.api("GET", a.tpath(3, ""), a.token(acmeAdmin), nil)
	if decode(t, raw)["title"] == "Intruso" {
		t.Error("una edición rechazada modificó el ticket")
	}

	for name, c := range map[string]struct {
		body  m
		field string
	}{
		"sin campos":          {m{}, "body"},
		"título vacío":        {m{"title": " "}, "title"},
		"descripción vacía":   {m{"description": ""}, "description"},
		"prioridad inválida":  {m{"priority": "critical"}, "priority"},
		"categoría vacía":     {m{"category": ""}, "category"},
		"etiquetas inválidas": {m{"tags": []string{"a;b"}}, "tags"},
	} {
		status, raw := a.api("PATCH", a.tpath(1, ""), cust, c.body)
		if status != 422 || decode(t, raw)["error"].(m)["fields"].(m)[c.field] == nil {
			t.Errorf("%s: %d %s", name, status, raw)
		}
	}
	for _, field := range []string{"status", "assignee_id", "creator_id", "organization_id", "created_at"} {
		status, raw := a.api("PATCH", a.tpath(1, ""), cust, m{field: 1})
		expect(t, "campo "+field, status, raw, http.StatusBadRequest, "invalid_json")
	}
	// Un cambio con un campo inválido no se aplica a medias.
	a.api("PATCH", a.tpath(1, ""), cust, m{"title": "Parcial", "priority": "critical"})
	if _, raw = a.api("GET", a.tpath(1, ""), cust, nil); decode(t, raw)["title"] == "Parcial" {
		t.Error("se aplicó una actualización parcial")
	}
	status, raw := a.api("PATCH", a.tpath(999, ""), a.token(global), m{"title": "T"})
	expect(t, "ticket inexistente", status, raw, http.StatusNotFound, "not_found")
}

// ---------- Estado ----------

func TestAPIChangeTicketStatus(t *testing.T) {
	a := newTestApp(t, testConfig())
	cust, agent, admin := a.token(acmeCustomer), a.token(acmeAgent), a.token(acmeAdmin)
	set := func(tok string, id int, s string) (int, []byte) {
		return a.api("PUT", a.tpath(id, "/status"), tok, m{"status": s})
	}

	// El personal pasa a cualquier estado.
	for _, s := range []string{"in_progress", "on_hold", "resolved", "closed", "open"} {
		status, raw := set(agent, 1, s)
		if tk := decode(t, raw); status != 200 || tk["status"] != s {
			t.Errorf("agente → %s: %d %s", s, status, raw)
		}
	}
	if status, raw := set(admin, 7, "resolved"); status != 200 || decode(t, raw)["status"] != "resolved" {
		t.Errorf("administrador: %d %s", status, raw)
	}

	// El cliente solo puede cerrar o reabrir los suyos.
	for _, s := range []string{"in_progress", "on_hold", "resolved"} {
		status, raw := set(cust, 1, s)
		expect(t, "cliente → "+s, status, raw, http.StatusForbidden, "forbidden")
	}
	if status, raw := set(cust, 1, "closed"); status != 200 || decode(t, raw)["status"] != "closed" {
		t.Errorf("cerrar: %d %s", status, raw)
	}
	if status, raw := set(cust, 1, "open"); status != 200 || decode(t, raw)["status"] != "open" {
		t.Errorf("reabrir: %d %s", status, raw)
	}
	status, raw := set(cust, 3, "closed")
	expect(t, "cliente en un ticket que no creó", status, raw, http.StatusNotFound, "not_found")
	status, raw = set(a.token(globexAgent), 1, "closed")
	expect(t, "agente de otra organización", status, raw, http.StatusNotFound, "not_found")
	for _, bad := range []string{"", "done", "OPEN", "in progress"} {
		status, raw = set(agent, 1, bad)
		expect(t, "estado "+bad, status, raw, http.StatusUnprocessableEntity, "validation_error")
	}
	status, raw = set(agent, 999, "open")
	expect(t, "ticket inexistente", status, raw, http.StatusNotFound, "not_found")

	// El recuento por estado se actualiza.
	_, raw = a.api("GET", "/api/v1/tickets/stats", admin, nil)
	if by := decode(t, raw)["by_status"].(m); by["open"].(float64) != 2 || by["resolved"].(float64) != 2 {
		t.Errorf("recuento tras los cambios: %s", raw)
	}
}

// ---------- Asignación ----------

func TestAPIAssignTicket(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin, agent, cust := a.token(acmeAdmin), a.token(acmeAgent), a.token(acmeCustomer)
	agentID := a.userID(admin, acmeID, acmeAgent.email)
	adminID := a.userID(admin, acmeID, acmeAdmin.email)
	custID := a.userID(admin, acmeID, acmeCustomer.email)
	globexAgentID := a.userID(a.token(global), globexID, globexAgent.email)

	status, raw := a.api("PUT", a.tpath(1, "/assignee"), agent, m{"assignee_id": agentID})
	tk := decode(t, raw)
	if status != 200 || int(tk["assignee_id"].(float64)) != agentID || tk["assignee_name"] != "Alicia Agente de Soporte" {
		t.Fatalf("asignar: %d %s", status, raw)
	}
	if ids, _ := a.ticketIDs(admin, fmt.Sprintf("assignee_id=%d", agentID)); !sameInts(ids, []int{1, 2, 3, 5, 6}) {
		t.Errorf("el filtro por agente debe reflejar la asignación: %v", ids)
	}
	if ids, _ := a.ticketIDs(admin, "assignee_id=none"); !sameInts(ids, []int{7, 8}) {
		t.Errorf("sin asignar: %v", ids)
	}
	if status, raw = a.api("PUT", a.tpath(1, "/assignee"), admin, m{"assignee_id": adminID}); status != 200 || decode(t, raw)["assignee_name"] == "" {
		t.Errorf("un administrador de la organización también puede tener tickets: %d %s", status, raw)
	}

	status, raw = a.api("PUT", a.tpath(1, "/assignee"), cust, m{"assignee_id": agentID})
	expect(t, "cliente asigna", status, raw, http.StatusForbidden, "forbidden")
	status, raw = a.api("PUT", a.tpath(3, "/assignee"), cust, m{"assignee_id": agentID})
	expect(t, "cliente en un ticket ajeno", status, raw, http.StatusNotFound, "not_found")
	status, raw = a.api("PUT", a.tpath(1, "/assignee"), a.token(globexAgent), m{"assignee_id": globexAgentID})
	expect(t, "agente de otra organización", status, raw, http.StatusNotFound, "not_found")

	for name, id := range map[string]int{"un cliente": custID, "un agente de otra organización": globexAgentID, "un usuario inexistente": 99999} {
		status, raw = a.api("PUT", a.tpath(8, "/assignee"), agent, m{"assignee_id": id})
		if status != 422 || decode(t, raw)["error"].(m)["fields"].(m)["assignee_id"] == nil {
			t.Errorf("asignar a %s: %d %s", name, status, raw)
		}
	}
	status, raw = a.api("PUT", a.tpath(8, "/assignee"), agent, m{})
	expect(t, "sin agente", status, raw, http.StatusUnprocessableEntity, "validation_error")
	if _, raw = a.api("GET", a.tpath(8, ""), agent, nil); decode(t, raw)["assignee_id"] != nil {
		t.Error("las asignaciones inválidas no deben aplicarse")
	}

	// Quitar el agente.
	status, raw = a.api("DELETE", a.tpath(1, "/assignee"), cust, nil)
	expect(t, "cliente quita el agente", status, raw, http.StatusForbidden, "forbidden")
	status, raw = a.api("DELETE", a.tpath(1, "/assignee"), agent, nil)
	if tk = decode(t, raw); status != 200 || tk["assignee_id"] != nil {
		t.Errorf("quitar el agente: %d %s", status, raw)
	}
	status, raw = a.api("DELETE", a.tpath(1, "/assignee"), agent, nil)
	if status != 200 {
		t.Errorf("repetir es idempotente: %d %s", status, raw)
	}

	// El administrador global asigna con agentes de la organización del ticket.
	g := a.token(global)
	if status, _ = a.api("PUT", a.tpath(9, "/assignee"), g, m{"assignee_id": agentID}); status != 422 {
		t.Errorf("un agente de Acme no puede llevar tickets de Globex: %d", status)
	}
	if status, _ = a.api("PUT", a.tpath(9, "/assignee"), g, m{"assignee_id": globexAgentID}); status != 200 {
		t.Errorf("agente de Globex: %d", status)
	}

	// Un agente desactivado deja de ser asignable.
	a.api("POST", a.orgPath(acmeID, fmt.Sprintf("/users/%d/deactivate", agentID)), admin, nil)
	if status, _ = a.api("PUT", a.tpath(8, "/assignee"), admin, m{"assignee_id": agentID}); status != 422 {
		t.Errorf("agente desactivado: %d", status)
	}
}

// ---------- Eliminar ----------

func TestAPIDeleteTicket(t *testing.T) {
	a := newTestApp(t, testConfig())
	agent, cust, admin := a.token(acmeAgent), a.token(acmeCustomer), a.token(acmeAdmin)

	status, raw := a.api("DELETE", a.tpath(1, ""), agent, nil)
	expect(t, "agente", status, raw, http.StatusForbidden, "forbidden")
	status, raw = a.api("DELETE", a.tpath(1, ""), cust, nil)
	expect(t, "cliente dueño", status, raw, http.StatusForbidden, "forbidden")
	status, raw = a.api("DELETE", a.tpath(3, ""), cust, nil)
	expect(t, "cliente en un ticket ajeno", status, raw, http.StatusNotFound, "not_found")
	status, raw = a.api("DELETE", a.tpath(1, ""), a.token(globexAdmin), nil)
	expect(t, "administrador de otra organización", status, raw, http.StatusNotFound, "not_found")
	if status, _ = a.api("GET", a.tpath(1, ""), admin, nil); status != 200 {
		t.Fatal("un borrado rechazado eliminó el ticket")
	}

	if status, raw = a.api("DELETE", a.tpath(1, ""), admin, nil); status != http.StatusNoContent || len(raw) != 0 {
		t.Fatalf("administrador: %d %s", status, raw)
	}
	status, raw = a.api("GET", a.tpath(1, ""), admin, nil)
	expect(t, "tras eliminar", status, raw, http.StatusNotFound, "not_found")
	status, raw = a.api("DELETE", a.tpath(1, ""), admin, nil)
	expect(t, "eliminar dos veces", status, raw, http.StatusNotFound, "not_found")
	if _, total := a.ticketIDs(admin, ""); total != 7 {
		t.Errorf("total tras eliminar: %d", total)
	}
	if ids, _ := a.ticketIDs(admin, "tag=vpn"); len(ids) != 0 {
		t.Errorf("las etiquetas del ticket eliminado no deben seguir filtrando: %v", ids)
	}
	if ids, _ := a.ticketIDs(admin, "q=vpn"); len(ids) != 0 {
		t.Errorf("el ticket eliminado no debe encontrarse: %v", ids)
	}
	_, raw = a.api("GET", "/api/v1/tickets/stats", admin, nil)
	if by := decode(t, raw)["by_status"].(m); by["open"].(float64) != 2 {
		t.Errorf("el recuento debe bajar: %s", raw)
	}

	// El administrador global elimina en cualquier organización.
	if status, _ = a.api("DELETE", a.tpath(9, ""), a.token(global), nil); status != http.StatusNoContent {
		t.Errorf("administrador global: %d", status)
	}
	if _, total := a.ticketIDs(a.token(globexAdmin), ""); total != 3 {
		t.Errorf("Globex: %d", total)
	}
}

func TestTicketDataSurvivesOrganizationAndUserChanges(t *testing.T) {
	a := newTestApp(t, testConfig())
	g, admin := a.token(global), a.token(acmeAdmin)
	custID := a.userID(admin, acmeID, acmeCustomer.email)

	// Un cliente desactivado conserva sus tickets, que el personal sigue viendo.
	a.api("POST", a.orgPath(acmeID, fmt.Sprintf("/users/%d/deactivate", custID)), admin, nil)
	if _, total := a.ticketIDs(admin, ""); total != 8 {
		t.Errorf("tickets visibles: %d", total)
	}
	// Con la organización desactivada, solo el administrador global puede consultarlos.
	a.api("POST", a.orgPath(acmeID, "/deactivate"), g, nil)
	if status, _ := a.api("GET", "/api/v1/tickets", admin, nil); status != 401 {
		t.Errorf("el administrador de una organización desactivada no puede entrar: %d", status)
	}
	if ids, _ := a.ticketIDs(g, fmt.Sprintf("organization_id=%d&limit=200", acmeID)); len(ids) != 8 {
		t.Errorf("el administrador global sigue viéndolos: %v", ids)
	}
}

// ---------- Panel web ----------

func TestWebTicketListByRole(t *testing.T) {
	a := newTestApp(t, testConfig())

	_, body := a.webAs(acmeCustomer).do("GET", "/app/tickets", nil, nil)
	for _, want := range []string{"No puedo conectarme a la VPN", "Portátil con la pantalla rota", "5 ticket(s) en total", `href="/app/tickets/new"`, `href="/app/tickets"`} {
		if !strings.Contains(body, want) {
			t.Errorf("cliente: falta %q", want)
		}
	}
	for _, notWant := range []string{"El correo no sincroniza", "Alta de nuevo empleado", "Servidor de archivos", `name="assignee_id"`, "<th>Organización</th>"} {
		if strings.Contains(body, notWant) {
			t.Errorf("cliente: no debe aparecer %q", notWant)
		}
	}

	_, body = a.webAs(acmeAgent).do("GET", "/app/tickets", nil, nil)
	for _, want := range []string{"El correo no sincroniza en el móvil", "Alta de nuevo empleado", "8 ticket(s) en total", `name="assignee_id"`, "Alicia Agente de Soporte", "Sin asignar"} {
		if !strings.Contains(body, want) {
			t.Errorf("agente: falta %q", want)
		}
	}
	if strings.Contains(body, "Servidor de archivos") || strings.Contains(body, "Copia de seguridad") {
		t.Error("el agente no debe ver tickets de otra organización")
	}

	_, body = a.webAs(global).do("GET", "/app/tickets", nil, nil)
	for _, want := range []string{"12 ticket(s) en total", "<th>Organización</th>", "Globex Industrial", "Acme Soporte", "Servidor de archivos sin espacio"} {
		if !strings.Contains(body, want) {
			t.Errorf("administrador global: falta %q", want)
		}
	}
	if strings.Contains(body, `name="assignee_id"`) {
		t.Error("el administrador global no filtra por agente (hay varias organizaciones)")
	}
}

func TestWebTicketListSearchFormAndFilters(t *testing.T) {
	a := newTestApp(t, testConfig())
	w := a.webAs(acmeAdmin)

	_, body := w.do("GET", "/app/tickets?q=VPN&status=open&priority=high&category=RED&tag=vpn&created_from=2025-01-01&created_to=2025-01-31&sort=title&dir=asc", nil, nil)
	for _, want := range []string{
		"No puedo conectarme a la VPN", "1 ticket(s) en total",
		`value="VPN"`, `value="RED"`, `value="vpn"`, `value="2025-01-01"`, `value="2025-01-31"`,
		`name="status" value="open" checked`, `name="priority" value="high" checked`,
		`<option value="title" selected>`, `<option value="asc" selected>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	for _, notWant := range []string{"Impresora de planta", `name="status" value="closed" checked`} {
		if strings.Contains(body, notWant) {
			t.Errorf("no debe aparecer %q", notWant)
		}
	}

	// El formulario vacío (todos los campos presentes pero sin valor) lista todo.
	_, body = w.do("GET", "/app/tickets?q=&category=&tag=&assignee_id=&created_from=&created_to=&sort=created_at&dir=desc", nil, nil)
	if !strings.Contains(body, "8 ticket(s) en total") {
		t.Error("los campos vacíos deben ignorarse")
	}

	// Filtrar por agente y «sin asignar» desde el formulario.
	agentID := a.userID(a.token(acmeAdmin), acmeID, acmeAgent.email)
	_, body = w.do("GET", fmt.Sprintf("/app/tickets?assignee_id=%d", agentID), nil, nil)
	if !strings.Contains(body, "4 ticket(s) en total") || !strings.Contains(body, fmt.Sprintf(`<option value="%d" selected>`, agentID)) {
		t.Error("filtro por agente")
	}
	_, body = w.do("GET", "/app/tickets?assignee_id=none", nil, nil)
	if !strings.Contains(body, "3 ticket(s) en total") || !strings.Contains(body, `<option value="none" selected>`) {
		t.Error("filtro sin asignar")
	}

	// Los recuentos por estado enlazan al listado filtrado.
	_, body = w.do("GET", "/app/tickets?q=correo", nil, nil)
	if !strings.Contains(body, "Abierto<strong>1</strong>") || !strings.Contains(body, "Cerrado<strong>1</strong>") ||
		!strings.Contains(body, "Resuelto<strong>0</strong>") || !strings.Contains(body, "status=open") {
		t.Errorf("recuentos por estado:\n%s", body)
	}
}

func TestWebTicketListInvalidSearch(t *testing.T) {
	a := newTestApp(t, testConfig())
	w := a.webAs(acmeAdmin)
	for _, q := range []string{"created_from=ayer", "sort=password_hash", "dir=up", "status=nope", "foo=bar", "limit=-1", "q=a&q=b"} {
		resp, body := w.do("GET", "/app/tickets?"+q, nil, nil)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Búsqueda no válida") {
			t.Errorf("?%s: estado %d", q, resp.StatusCode)
		}
		if strings.Contains(body, "No puedo conectarme") {
			t.Errorf("?%s: una búsqueda no válida no debe listar tickets", q)
		}
	}
	// Las respuestas con errores siguen siendo HTML seguro.
	resp, body := w.do("GET", "/app/tickets?"+url.Values{"<script>alert(1)</script>": {"1"}}.Encode(), nil, nil)
	if resp.StatusCode != 400 || strings.Contains(body, "<script>alert(1)") {
		t.Errorf("el nombre del parámetro debe escaparse: estado %d", resp.StatusCode)
	}
}

func TestWebTicketListSortLinksAndPagination(t *testing.T) {
	a := newTestApp(t, testConfig())
	w := a.webAs(acmeAdmin)

	_, body := w.do("GET", "/app/tickets", nil, nil)
	if !strings.Contains(body, `href="/app/tickets?dir=asc&amp;sort=title"`) || !strings.Contains(body, `href="/app/tickets?dir=asc&amp;sort=created_at"`) {
		t.Errorf("enlaces de cabecera por defecto:\n%s", body)
	}
	// Al ordenar por una columna ascendente, el mismo enlace pasa a descendente.
	_, body = w.do("GET", "/app/tickets?sort=title&dir=asc", nil, nil)
	if !strings.Contains(body, `href="/app/tickets?dir=desc&amp;sort=title"`) {
		t.Errorf("el enlace de la columna activa debe invertir el orden:\n%s", body)
	}
	first := strings.Index(body, "Acceso a la carpeta compartida")
	last := strings.Index(body, "Sesión caducada constantemente")
	if first < 0 || last < 0 || first > last {
		t.Error("el listado debe estar ordenado alfabéticamente por título")
	}
	// Los filtros activos se conservan al ordenar.
	_, body = w.do("GET", "/app/tickets?status=open&sort=priority&dir=desc", nil, nil)
	if !strings.Contains(body, "status=open") || !strings.Contains(body, "sort=title") {
		t.Error("los enlaces de cabecera conservan los filtros")
	}

	_, body = w.do("GET", "/app/tickets?limit=3", nil, nil)
	if !strings.Contains(body, "Siguiente »") || strings.Contains(body, "« Anterior") || !strings.Contains(body, "offset=3") || !strings.Contains(body, "limit=3") {
		t.Errorf("primera página:\n%s", body)
	}
	_, body = w.do("GET", "/app/tickets?limit=3&offset=3", nil, nil)
	if !strings.Contains(body, "Siguiente »") || !strings.Contains(body, "« Anterior") || !strings.Contains(body, "offset=0") {
		t.Errorf("página intermedia:\n%s", body)
	}
	_, body = w.do("GET", "/app/tickets?limit=3&offset=6", nil, nil)
	if strings.Contains(body, "Siguiente »") || !strings.Contains(body, "« Anterior") {
		t.Errorf("última página:\n%s", body)
	}
}

func TestWebCreateTicket(t *testing.T) {
	a := newTestApp(t, testConfig())
	w := a.webAs(acmeCustomer)

	resp, body := w.do("GET", "/app/tickets/new", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(body, `action="/app/tickets"`) || !strings.Contains(body, `<option value="medium" selected>`) ||
		strings.Contains(body, `name="organization_id"`) {
		t.Fatalf("formulario: estado %d", resp.StatusCode)
	}

	// Errores: se conservan los datos escritos.
	resp, body = w.do("POST", "/app/tickets", url.Values{"title": {""}, "description": {"Descripción conservada"}, "priority": {"high"}, "tags": {"a b"}}, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "el título es obligatorio") ||
		!strings.Contains(body, "Descripción conservada") || !strings.Contains(body, `<option value="high" selected>`) || !strings.Contains(body, "hasta 10 etiquetas") {
		t.Errorf("errores de validación: estado %d", resp.StatusCode)
	}

	resp, _ = w.do("POST", "/app/tickets", url.Values{
		"title": {"Teclado sin respuesta"}, "description": {"Varias teclas no funcionan."}, "priority": {"low"},
		"category": {"hardware"}, "tags": {"Teclado, periféricos"},
	}, nil)
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(location(resp), "/app/tickets/") || !strings.HasSuffix(location(resp), "?notice=created") {
		t.Fatalf("crear: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	resp, body = w.do("GET", location(resp), nil, nil)
	for _, want := range []string{"Ticket creado.", `value="Teclado sin respuesta"`, "Varias teclas no funcionan.", `<option value="low" selected>`, `value="periféricos, teclado"`, "Abierto", "sin asignar"} {
		if !strings.Contains(body, want) {
			t.Errorf("página del ticket: falta %q", want)
		}
	}
	if ids, _ := a.ticketIDs(a.token(acmeAdmin), "q=teclado&tag=periféricos"); len(ids) != 1 {
		t.Errorf("el ticket creado en el panel debe verse en la API: %v", ids)
	}

	// Cliente sin organización.
	a.api("POST", "/api/v1/auth/register", "", m{"email": "libre@example.com", "name": "Libre", "password": "clave-larga-1"})
	free := a.webAs(cred{"libre@example.com", "clave-larga-1"})
	resp, body = free.do("POST", "/app/tickets", url.Values{"title": {"T"}, "description": {"d"}}, nil)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "no pertenece a ninguna organización") {
		t.Errorf("sin organización: estado %d", resp.StatusCode)
	}
	if _, body = free.do("GET", "/app/tickets", nil, nil); !strings.Contains(body, "0 ticket(s) en total") {
		t.Error("sin organización el listado está vacío")
	}
}

func TestWebGlobalAdminCreatesTicketInChosenOrganization(t *testing.T) {
	a := newTestApp(t, testConfig())
	g := a.webAs(global)

	_, body := g.do("GET", "/app/tickets/new", nil, nil)
	if !strings.Contains(body, `name="organization_id"`) || !strings.Contains(body, "Acme Soporte") || !strings.Contains(body, "Globex Industrial") {
		t.Fatal("el administrador global debe elegir la organización")
	}
	resp, body := g.do("POST", "/app/tickets", url.Values{"title": {"T"}, "description": {"d"}}, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "debe indicar la organización") {
		t.Errorf("sin organización: estado %d", resp.StatusCode)
	}
	if resp, _ = g.do("POST", "/app/tickets", url.Values{"title": {"T"}, "description": {"d"}, "organization_id": {"abc"}}, nil); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("organización no numérica: estado %d", resp.StatusCode)
	}
	resp, _ = g.do("POST", "/app/tickets", url.Values{"title": {"En Globex"}, "description": {"d"}, "organization_id": {fmt.Sprint(globexID)}}, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("estado %d", resp.StatusCode)
	}
	if ids, _ := a.ticketIDs(a.token(globexAdmin), "q=globex"); len(ids) != 1 {
		t.Errorf("el ticket debe estar en Globex: %v", ids)
	}
	if ids, _ := a.ticketIDs(a.token(acmeAdmin), "q=globex"); len(ids) != 0 {
		t.Errorf("y no en Acme: %v", ids)
	}
}

func TestWebEditTicket(t *testing.T) {
	a := newTestApp(t, testConfig())
	cust := a.webAs(acmeCustomer)

	resp, body := cust.do("GET", "/app/tickets/1", nil, nil)
	for _, want := range []string{"Ticket #1", `value="No puedo conectarme a la VPN"`, "Desde esta mañana la VPN", `<option value="high" selected>`, `value="red"`, `value="remoto, vpn"`, "Acme Soporte", "Carlos Cliente", "10/01/2025 09:30"} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}

	resp, _ = cust.do("POST", "/app/tickets/1", url.Values{
		"title": {"VPN sin acceso"}, "description": {"Descripción nueva"}, "priority": {"urgent"}, "category": {"redes"}, "tags": {"vpn"},
	}, nil)
	if resp.StatusCode != http.StatusSeeOther || location(resp) != "/app/tickets/1?notice=updated" {
		t.Fatalf("guardar: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	_, body = cust.do("GET", location(resp), nil, nil)
	for _, want := range []string{"Cambios guardados.", `value="VPN sin acceso"`, "Descripción nueva", `<option value="urgent" selected>`, `value="redes"`, `value="vpn"`} {
		if !strings.Contains(body, want) {
			t.Errorf("tras guardar: falta %q", want)
		}
	}

	// Una categoría vacía deja la actual; los errores conservan lo escrito y muestran el ticket.
	cust.do("POST", "/app/tickets/1", url.Values{"title": {"VPN sin acceso"}, "description": {"Descripción nueva"}, "priority": {"urgent"}, "category": {""}, "tags": {"vpn"}}, nil)
	if _, raw := a.api("GET", a.tpath(1, ""), a.token(acmeAdmin), nil); decode(t, raw)["category"] != "redes" {
		t.Errorf("la categoría vacía no debe borrar la actual: %s", raw)
	}
	resp, body = cust.do("POST", "/app/tickets/1", url.Values{"title": {"  "}, "description": {"Lo que escribí"}, "priority": {"low"}, "tags": {""}}, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "el título es obligatorio") ||
		!strings.Contains(body, "Lo que escribí") || !strings.Contains(body, "Ticket #1") {
		t.Errorf("errores: estado %d", resp.StatusCode)
	}
	if _, raw := a.api("GET", a.tpath(1, ""), a.token(acmeAdmin), nil); decode(t, raw)["title"] != "VPN sin acceso" {
		t.Error("una edición inválida no debe guardarse")
	}

	// Ámbito.
	if resp, body = cust.do("GET", "/app/tickets/3", nil, nil); resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "No encontrado") {
		t.Errorf("ticket de otro usuario: estado %d", resp.StatusCode)
	}
	if resp, _ = cust.do("POST", "/app/tickets/3", url.Values{"title": {"x"}, "description": {"y"}, "priority": {"low"}}, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("editar el de otro: estado %d", resp.StatusCode)
	}
	other := a.webAs(globexAdmin)
	if resp, _ = other.do("GET", "/app/tickets/1", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("otra organización: estado %d", resp.StatusCode)
	}
	if resp, _ = cust.do("GET", "/app/tickets/999", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("inexistente: estado %d", resp.StatusCode)
	}
	if _, raw := a.api("GET", a.tpath(3, ""), a.token(acmeAdmin), nil); decode(t, raw)["title"] == "x" {
		t.Error("una edición fuera de ámbito modificó el ticket")
	}
}

func TestWebTicketStatusAssignmentAndDeletionByRole(t *testing.T) {
	a := newTestApp(t, testConfig())
	agentID := a.userID(a.token(acmeAdmin), acmeID, acmeAgent.email)
	custID := a.userID(a.token(acmeAdmin), acmeID, acmeCustomer.email)

	// Cliente: solo abrir o cerrar; sin asignar ni eliminar.
	cust := a.webAs(acmeCustomer)
	_, body := cust.do("GET", "/app/tickets/1", nil, nil)
	if !strings.Contains(body, `action="/app/tickets/1/status"`) || !strings.Contains(body, `<option value="closed">`) || strings.Contains(body, `<option value="resolved"`) ||
		strings.Contains(body, "/assignee") || strings.Contains(body, "/delete") {
		t.Errorf("página del cliente:\n%s", body)
	}
	if resp, body := cust.do("POST", "/app/tickets/1/status", url.Values{"status": {"resolved"}}, nil); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "Acceso denegado") {
		t.Errorf("cliente → resuelto: estado %d", resp.StatusCode)
	}
	if resp, _ := cust.do("POST", "/app/tickets/1/status", url.Values{"status": {"closed"}}, nil); resp.StatusCode != http.StatusSeeOther || location(resp) != "/app/tickets/1?notice=status" {
		t.Errorf("cliente → cerrado: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	if resp, _ := cust.do("POST", "/app/tickets/1/assignee", url.Values{"assignee_id": {fmt.Sprint(agentID)}}, nil); resp.StatusCode != http.StatusForbidden {
		t.Errorf("cliente asigna: estado %d", resp.StatusCode)
	}
	if resp, _ := cust.do("POST", "/app/tickets/1/delete", url.Values{}, nil); resp.StatusCode != http.StatusForbidden {
		t.Errorf("cliente elimina: estado %d", resp.StatusCode)
	}

	// Agente: estado y asignación, sin eliminar.
	agent := a.webAs(acmeAgent)
	_, body = agent.do("GET", "/app/tickets/1", nil, nil)
	if !strings.Contains(body, `<option value="resolved">`) || !strings.Contains(body, `action="/app/tickets/1/assignee"`) ||
		!strings.Contains(body, "Alicia Agente de Soporte") || strings.Contains(body, "/delete") {
		t.Errorf("página del agente:\n%s", body)
	}
	if resp, _ := agent.do("POST", "/app/tickets/1/status", url.Values{"status": {"on_hold"}}, nil); location(resp) != "/app/tickets/1?notice=status" {
		t.Errorf("agente → en espera: Location %q", location(resp))
	}
	if _, raw := a.api("GET", a.tpath(1, ""), a.token(acmeAdmin), nil); decode(t, raw)["status"] != "on_hold" {
		t.Errorf("el estado debe haber cambiado: %s", raw)
	}
	if resp, _ := agent.do("POST", "/app/tickets/1/status", url.Values{"status": {"inventado"}}, nil); location(resp) != "/app/tickets/1?error=status" {
		t.Errorf("estado inválido: Location %q", location(resp))
	}
	resp, _ := agent.do("POST", "/app/tickets/1/assignee", url.Values{"assignee_id": {fmt.Sprint(agentID)}}, nil)
	if location(resp) != "/app/tickets/1?notice=assigned" {
		t.Errorf("asignar: Location %q", location(resp))
	}
	_, body = agent.do("GET", "/app/tickets/1?notice=assigned", nil, nil)
	if !strings.Contains(body, "Agente asignado.") || !strings.Contains(body, "asignado a Alicia Agente de Soporte") ||
		!strings.Contains(body, fmt.Sprintf(`<option value="%d" selected>`, agentID)) {
		t.Errorf("tras asignar:\n%s", body)
	}
	resp, _ = agent.do("POST", "/app/tickets/1/assignee", url.Values{"assignee_id": {fmt.Sprint(custID)}}, nil)
	if location(resp) != "/app/tickets/1?error=assignee" {
		t.Errorf("asignar a un cliente: Location %q", location(resp))
	}
	_, body = agent.do("GET", "/app/tickets/1?error=assignee", nil, nil)
	if !strings.Contains(body, "El agente seleccionado no es válido") {
		t.Error("falta el mensaje de agente no válido")
	}
	resp, _ = agent.do("POST", "/app/tickets/1/assignee", url.Values{"assignee_id": {""}}, nil)
	if location(resp) != "/app/tickets/1?notice=unassigned" {
		t.Errorf("desasignar: Location %q", location(resp))
	}
	if resp, _ = agent.do("POST", "/app/tickets/1/delete", url.Values{}, nil); resp.StatusCode != http.StatusForbidden {
		t.Errorf("agente elimina: estado %d", resp.StatusCode)
	}

	// Administrador de organización: puede eliminar.
	admin := a.webAs(acmeAdmin)
	if _, body = admin.do("GET", "/app/tickets/1", nil, nil); !strings.Contains(body, `action="/app/tickets/1/delete"`) {
		t.Error("el administrador debe ver el botón de eliminar")
	}
	resp, _ = admin.do("POST", "/app/tickets/1/delete", url.Values{}, nil)
	if resp.StatusCode != http.StatusSeeOther || location(resp) != "/app/tickets?notice=deleted" {
		t.Fatalf("eliminar: estado %d, Location %q", resp.StatusCode, location(resp))
	}
	if _, body = admin.do("GET", location(resp), nil, nil); !strings.Contains(body, "Ticket eliminado.") || !strings.Contains(body, "7 ticket(s) en total") {
		t.Error("tras eliminar el listado baja a 7")
	}
	if resp, _ = admin.do("GET", "/app/tickets/1", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("el ticket eliminado: estado %d", resp.StatusCode)
	}
	if resp, _ = a.webAs(globexAdmin).do("POST", "/app/tickets/2/delete", url.Values{}, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("eliminar en otra organización: estado %d", resp.StatusCode)
	}
	if _, raw := a.api("GET", a.tpath(2, ""), a.token(acmeAdmin), nil); decode(t, raw)["id"] == nil {
		t.Error("el ticket 2 debe seguir existiendo")
	}
}

func TestWebTicketAccessRequiresLogin(t *testing.T) {
	a := newTestApp(t, testConfig())
	anon := &webClient{a: a, c: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for _, path := range []string{"/app/tickets", "/app/tickets/new", "/app/tickets/1"} {
		if resp, _ := anon.do("GET", path, nil, nil); resp.StatusCode != http.StatusSeeOther || location(resp) != "/app/login" {
			t.Errorf("GET %s: estado %d, Location %q", path, resp.StatusCode, location(resp))
		}
	}
	for _, path := range []string{"/app/tickets", "/app/tickets/1", "/app/tickets/1/status", "/app/tickets/1/assignee", "/app/tickets/1/delete"} {
		if resp, _ := anon.do("POST", path, url.Values{"title": {"x"}}, nil); resp.StatusCode != http.StatusSeeOther || location(resp) != "/app/login" {
			t.Errorf("POST %s: estado %d, Location %q", path, resp.StatusCode, location(resp))
		}
	}
	if _, total := a.ticketIDs(a.token(acmeAdmin), ""); total != 8 {
		t.Errorf("las peticiones anónimas no deben cambiar nada: %d", total)
	}
}

func TestWebTicketPostsRejectCrossOriginRequests(t *testing.T) {
	a := newTestApp(t, testConfig())
	admin := a.webAs(acmeAdmin)
	agentID := a.userID(a.token(acmeAdmin), acmeID, acmeAgent.email)
	evil := map[string]string{"Sec-Fetch-Site": "cross-site"}

	for _, c := range []struct {
		path string
		form url.Values
	}{
		{"/app/tickets", url.Values{"title": {"Intruso"}, "description": {"d"}}},
		{"/app/tickets/1", url.Values{"title": {"Intruso"}, "description": {"d"}, "priority": {"low"}}},
		{"/app/tickets/1/status", url.Values{"status": {"closed"}}},
		{"/app/tickets/1/assignee", url.Values{"assignee_id": {fmt.Sprint(agentID)}}},
		{"/app/tickets/1/delete", url.Values{}},
	} {
		if resp, _ := admin.do("POST", c.path, c.form, evil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("POST %s entre orígenes: estado %d, se esperaba 403", c.path, resp.StatusCode)
		}
		if resp, _ := admin.do("POST", c.path, c.form, map[string]string{"Origin": "https://sitio-malicioso.example"}); resp.StatusCode != http.StatusForbidden {
			t.Errorf("POST %s con Origin ajeno: estado %d, se esperaba 403", c.path, resp.StatusCode)
		}
	}
	_, raw := a.api("GET", a.tpath(1, ""), a.token(acmeAdmin), nil)
	tk := decode(t, raw)
	if tk["title"] != "No puedo conectarme a la VPN" || tk["status"] != "open" || tk["assignee_id"] != nil {
		t.Errorf("ninguna petición bloqueada debía modificar el ticket: %s", raw)
	}
	if _, total := a.ticketIDs(a.token(acmeAdmin), ""); total != 8 {
		t.Errorf("total: %d", total)
	}
}

func TestStoredScriptsAreEscapedInThePanel(t *testing.T) {
	a := newTestApp(t, testConfig())
	evil := `<script>alert("xss")</script>`
	cust := a.webAs(acmeCustomer)
	resp, _ := cust.do("POST", "/app/tickets", url.Values{"title": {evil}, "description": {evil + "\n<img src=x onerror=alert(1)>"}, "category": {evil}, "tags": {"ok"}}, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("crear: estado %d", resp.StatusCode)
	}
	for name, w := range map[string]*webClient{"cliente": cust, "administrador": a.webAs(acmeAdmin), "global": a.webAs(global)} {
		for _, path := range []string{"/app/tickets", strings.TrimSuffix(location(resp), "?notice=created"), "/app/tickets?q=alert"} {
			_, body := w.do("GET", path, nil, nil)
			if strings.Contains(body, "<script>alert") || strings.Contains(body, "<img src=x") {
				t.Errorf("%s %s: el HTML no escapó el contenido guardado", name, path)
			}
		}
	}
	// El texto sí se guarda y se encuentra tal cual.
	if ids, _ := a.ticketIDs(a.token(acmeAdmin), "q=alert"); len(ids) != 1 {
		t.Errorf("el ticket debe encontrarse por su texto: %v", ids)
	}
	// En el panel, las cabeceras de seguridad siguen presentes.
	r, _ := cust.do("GET", "/app/tickets", nil, nil)
	if !strings.Contains(r.Header.Get("Content-Security-Policy"), "default-src 'self'") || r.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("faltan cabeceras de seguridad")
	}
}
