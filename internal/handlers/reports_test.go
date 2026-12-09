package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"ticketflow/internal/export"
	"ticketflow/internal/models"
	"ticketflow/internal/services"
	"ticketflow/internal/templates"
)

var fixedNow = time.Date(2025, 3, 10, 12, 0, 0, 0, time.UTC)

type recReports struct {
	tickets  []*models.Ticket
	report   *models.MonthlyReport
	err      error
	query    services.TicketQuery
	monthly  services.MonthlyQuery
	exported int
	maxRows  int
	recorded []services.ExportRecord
}

func (r *recReports) RecordExport(_ context.Context, _ *models.User, rec services.ExportRecord) {
	r.recorded = append(r.recorded, rec)
}

func (r *recReports) ExportTickets(_ context.Context, _ *models.User, q services.TicketQuery) ([]*models.Ticket, error) {
	r.query = q
	r.exported++
	if r.err != nil {
		return nil, r.err
	}
	return r.tickets, nil
}

func (r *recReports) MonthlyReport(_ context.Context, _ *models.User, q services.MonthlyQuery) (*models.MonthlyReport, error) {
	r.monthly = q
	r.exported++
	if r.err != nil {
		return nil, r.err
	}
	if r.report != nil {
		return r.report, nil
	}
	return &models.MonthlyReport{Month: "2025-02", From: time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC), Agents: []models.MonthlyAgentRow{}}, nil
}

func (r *recReports) MaxRows() int {
	if r.maxRows > 0 {
		return r.maxRows
	}
	return 100
}

func sampleTicketsForExport() []*models.Ticket {
	assignee := int64(9)
	return []*models.Ticket{
		{ID: 1, OrganizationName: "Acme", Title: "VPN caída", Description: "No conecta", Priority: models.PriorityHigh, Status: models.StatusOpen,
			Category: "red", Tags: []string{"vpn"}, CreatorName: "Carlos", CreatedAt: time.Date(2025, 2, 1, 9, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2025, 2, 1, 9, 0, 0, 0, time.UTC)},
		{ID: 2, OrganizationName: "Acme", Title: "Impresora", Description: "Atascada", Priority: models.PriorityLow, Status: models.StatusClosed,
			Category: "hardware", Tags: []string{}, CreatorName: "Carlos", AssigneeID: &assignee, AssigneeName: "Alicia",
			CreatedAt: time.Date(2025, 2, 3, 9, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2025, 2, 4, 9, 0, 0, 0, time.UTC)},
	}
}

func exportRouter(t *testing.T, rep ReportService, logs io.Writer) http.Handler {
	t.Helper()
	renderer, err := templates.New()
	if err != nil {
		t.Fatal(err)
	}
	static, _ := templates.Static()
	h, err := NewRouter(Deps{
		Auth: userAuth{user: &models.User{ID: 1, Name: "Ana Admin", Role: models.RoleGlobalAdmin, Active: true, OrganizationActive: true}},
		Orgs: stubOrgs{}, Members: stubMembers{}, Tickets: stubTickets{}, Reports: rep, Audit: stubAudit{}, Notifications: stubNotifications{}, Renderer: renderer, Static: static,
		Logger: slog.New(slog.NewTextHandler(logs, nil)), Now: func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// ---------- Parseo de parámetros ----------

func exportOpts(t *testing.T, raw string) (exportRequest, services.TicketQuery) {
	t.Helper()
	v, _ := url.ParseQuery(raw)
	req, q, err := parseTicketExport(v, fixedNow)
	if err != nil {
		t.Fatalf("parseTicketExport(%q): %v", raw, err)
	}
	return req, q
}

func exportOptsErr(t *testing.T, raw string) *queryError {
	t.Helper()
	v, _ := url.ParseQuery(raw)
	_, _, err := parseTicketExport(v, fixedNow)
	var qe *queryError
	if !errors.As(err, &qe) {
		t.Fatalf("parseTicketExport(%q): se esperaba un queryError, got %v", raw, err)
	}
	return qe
}

func TestParseTicketExportDefaults(t *testing.T) {
	req, q := exportOpts(t, "")
	if req.Format != export.CSV || req.BaseName != "tickets-2025-03-10" {
		t.Errorf("valores por defecto: %+v", req)
	}
	if q.Q != "" || q.Statuses != nil || q.Sort != "" {
		t.Errorf("consulta vacía: %+v", q)
	}
	// Los campos vacíos de un formulario se tratan como ausentes.
	req, _ = exportOpts(t, "format=&filename=&q=&status=&sort=&dir=")
	if req.Format != export.CSV || req.BaseName != "tickets-2025-03-10" {
		t.Errorf("campos vacíos: %+v", req)
	}
}

func TestParseTicketExportFormatsAndFileNames(t *testing.T) {
	for raw, want := range map[string]exportRequest{
		"format=csv":                       {export.CSV, "tickets-2025-03-10"},
		"format=PDF":                       {export.PDF, "tickets-2025-03-10"},
		"format=%20zip%20":                 {export.ZIP, "tickets-2025-03-10"},
		"format=pdf&filename=Mi+informe":   {export.PDF, "Mi informe"},
		"format=csv&filename=informe.csv":  {export.CSV, "informe"},
		"format=zip&filename=informe.zip":  {export.ZIP, "informe"},
		"format=pdf&filename=informe.csv":  {export.PDF, "informe.csv"},
		"filename=resumen+%C3%B1and%C3%BA": {export.CSV, "resumen ñandú"},
		"format=zip&filename=%20%20":       {export.ZIP, "tickets-2025-03-10"},
	} {
		if req, _ := exportOpts(t, raw); req != want {
			t.Errorf("?%s: %+v, se esperaba %+v", raw, req, want)
		}
	}
}

func TestParseTicketExportFiltersAreTheSameAsTheList(t *testing.T) {
	raw := "q=vpn&status=open,closed&priority=urgent&category=Red&tag=a&assignee_id=none&created_from=2025-01-01&sort=title&dir=desc&format=pdf&filename=x"
	_, q := exportOpts(t, raw)
	want := parse(t, "q=vpn&status=open,closed&priority=urgent&category=Red&tag=a&assignee_id=none&created_from=2025-01-01&sort=title&dir=desc")
	if q.Q != want.Q || len(q.Statuses) != 2 || len(q.Priorities) != 1 || q.Category != want.Category || !q.Unassigned ||
		q.CreatedFrom == nil || !q.CreatedFrom.Equal(*want.CreatedFrom) || q.Sort != "title" || q.Dir != "desc" {
		t.Errorf("consulta: %+v", q)
	}
}

func TestParseTicketExportErrors(t *testing.T) {
	cases := map[string]string{
		"format=xlsx":                          "format",
		"format=csv,pdf":                       "format",
		"format=csv&format=pdf":                "format",
		"filename=a&filename=b":                "filename",
		"filename=../secreto":                  "filename",
		"filename=a/b":                         "filename",
		"filename=con%0D%0AX-Evil:+1":          "filename",
		"filename=CON":                         "filename",
		"filename=.oculto":                     "filename",
		"filename=" + strings.Repeat("a", 101): "filename",
		"limit=10":                             "limit",
		"offset=5":                             "offset",
		"limit=10&offset=5":                    "limit",
		"foo=bar":                              "foo",
		"created_from=ayer":                    "created_from",
		"q=a&q=b":                              "q",
		"assignee_id=abc":                      "assignee_id",
	}
	for raw, param := range cases {
		if qe := exportOptsErr(t, raw); qe.Param != param {
			t.Errorf("?%s: parámetro %q (%s), se esperaba %q", raw, qe.Param, qe.Message, param)
		}
	}
	// El formato se comprueba antes que el nombre, que depende de él.
	if qe := exportOptsErr(t, "format=bad&filename=../x"); qe.Param != "format" {
		t.Errorf("primero el formato: %q", qe.Param)
	}
}

func TestParseMonthlyExportAndQuery(t *testing.T) {
	parseM := func(raw string) (exportRequest, services.MonthlyQuery, error) {
		v, _ := url.ParseQuery(raw)
		return parseMonthlyExport(v, fixedNow)
	}
	req, q, err := parseM("")
	if err != nil || req.Format != export.CSV || req.BaseName != "informe-mensual-2025-03" || q.Month != "" || q.OrganizationID != nil {
		t.Errorf("valores por defecto: (%+v, %+v, %v)", req, q, err)
	}
	req, q, err = parseM("month=2025-02&organization_id=4&format=zip&filename=Febrero")
	if err != nil || req.Format != export.ZIP || req.BaseName != "Febrero" || q.Month != "2025-02" || q.OrganizationID == nil || *q.OrganizationID != 4 {
		t.Errorf("completo: (%+v, %+v, %v)", req, q, err)
	}
	if req, _, _ = parseM("month=2024-12"); req.BaseName != "informe-mensual-2024-12" {
		t.Errorf("el nombre por defecto lleva el mes pedido: %q", req.BaseName)
	}
	// Un mes mal formado no se usa para el nombre (el servicio lo rechazará).
	if req, q, err = parseM("month=%27%3B--"); err != nil || req.BaseName != "informe-mensual-2025-03" || q.Month != "';--" {
		t.Errorf("mes mal formado: (%+v, %+v, %v)", req, q, err)
	}
	for raw, param := range map[string]string{
		"format=rar": "format", "filename=a/b": "filename", "foo=1": "foo", "q=vpn": "q", "limit=1": "limit",
		"organization_id=abc": "organization_id", "organization_id=0": "organization_id", "month=a&month=b": "month",
	} {
		_, _, err := parseM(raw)
		var qe *queryError
		if !errors.As(err, &qe) || qe.Param != param {
			t.Errorf("?%s: %v, se esperaba un error en %q", raw, err, param)
		}
	}

	// El informe sin exportar solo admite month y organization_id.
	for raw, ok := range map[string]bool{"": true, "month=2025-02": true, "month=2025-02&organization_id=3": true, "format=csv": false, "filename=x": false, "status=open": false} {
		v, _ := url.ParseQuery(raw)
		if _, err := parseMonthlyQuery(v); (err == nil) != ok {
			t.Errorf("parseMonthlyQuery(%q): %v", raw, err)
		}
	}
}

// ---------- API: respuestas ----------

func TestExportRoutesRequireBearerToken(t *testing.T) {
	h := exportRouter(t, &recReports{}, io.Discard)
	for _, path := range []string{"/api/v1/tickets/export", "/api/v1/reports/monthly", "/api/v1/reports/monthly/export"} {
		r := do(h, "GET", path, "", nil)
		if r.Code != http.StatusUnauthorized || errorCode(t, r) != "missing_token" {
			t.Errorf("%s sin token: estado %d / %q", path, r.Code, errorCode(t, r))
		}
	}
}

func TestExportTicketsCSVResponse(t *testing.T) {
	rep := &recReports{tickets: sampleTicketsForExport()}
	h := exportRouter(t, rep, io.Discard)

	r := do(h, "GET", "/api/v1/tickets/export?q=vpn&status=open&filename=Mi+informe", "", bearer)
	if r.Code != http.StatusOK {
		t.Fatalf("estado %d: %s", r.Code, r.Body.String())
	}
	if ct := r.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type: %q", ct)
	}
	disp, params, err := mime.ParseMediaType(r.Header().Get("Content-Disposition"))
	if err != nil || disp != "attachment" || params["filename"] != "Mi informe.csv" {
		t.Errorf("Content-Disposition: %q (%v)", r.Header().Get("Content-Disposition"), err)
	}
	if n, _ := strconv.Atoi(r.Header().Get("Content-Length")); n != r.Body.Len() || n == 0 {
		t.Errorf("Content-Length %q, cuerpo %d bytes", r.Header().Get("Content-Length"), r.Body.Len())
	}
	if r.Header().Get("X-Content-Type-Options") != "nosniff" || r.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("cabeceras de seguridad: %v", r.Header())
	}

	rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(r.Body.Bytes(), []byte("\xEF\xBB\xBF")))).ReadAll()
	if err != nil || len(rows) != 3 || rows[1][2] != "VPN caída" || rows[2][9] != "Alicia" {
		t.Errorf("CSV: (%v, %v)", rows, err)
	}
	// Los criterios llegan al servicio y format/filename no.
	if rep.query.Q != "vpn" || len(rep.query.Statuses) != 1 {
		t.Errorf("consulta: %+v", rep.query)
	}
}

func TestExportTicketsPDFAndZIPResponses(t *testing.T) {
	h := exportRouter(t, &recReports{tickets: sampleTicketsForExport()}, io.Discard)

	r := do(h, "GET", "/api/v1/tickets/export?format=pdf", "", bearer)
	if r.Code != 200 || r.Header().Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(r.Body.Bytes(), []byte("%PDF-")) {
		t.Errorf("PDF: estado %d, tipo %q", r.Code, r.Header().Get("Content-Type"))
	}
	if _, p, _ := mime.ParseMediaType(r.Header().Get("Content-Disposition")); p["filename"] != "tickets-2025-03-10.pdf" {
		t.Errorf("nombre por defecto: %q", p["filename"])
	}

	r = do(h, "GET", "/api/v1/tickets/export?format=zip&filename=paquete", "", bearer)
	if r.Code != 200 || r.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("ZIP: estado %d, tipo %q", r.Code, r.Header().Get("Content-Type"))
	}
	if _, p, _ := mime.ParseMediaType(r.Header().Get("Content-Disposition")); p["filename"] != "paquete.zip" {
		t.Errorf("nombre del ZIP: %q", p["filename"])
	}
	zr, err := zip.NewReader(bytes.NewReader(r.Body.Bytes()), int64(r.Body.Len()))
	if err != nil || len(zr.File) != 2 {
		t.Fatalf("ZIP: (%v, %v)", zr, err)
	}
	names := []string{zr.File[0].Name, zr.File[1].Name}
	if !(names[0] == "paquete.csv" && names[1] == "paquete.pdf") {
		t.Errorf("entradas: %v", names)
	}
	if !zr.File[0].Modified.Equal(fixedNow) {
		t.Errorf("fecha de las entradas: %v", zr.File[0].Modified)
	}
}

func TestExportMonthlyReportResponses(t *testing.T) {
	agent := int64(3)
	rep := &recReports{report: &models.MonthlyReport{
		Month: "2025-02", From: time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2025, 2, 28, 23, 59, 59, 0, time.UTC),
		Agents: []models.MonthlyAgentRow{{AgentID: &agent, AgentName: "Alicia", Open: 1, Closed: 2, Total: 3}, {Open: 1, Total: 1}},
		Totals: models.MonthlyAgentRow{Open: 2, Closed: 2, Total: 4},
	}}
	h := exportRouter(t, rep, io.Discard)

	r := do(h, "GET", "/api/v1/reports/monthly?month=2025-02&organization_id=2", "", bearer)
	if r.Code != 200 || !strings.HasPrefix(r.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("JSON: estado %d", r.Code)
	}
	var body struct {
		Month  string `json:"month"`
		From   string `json:"from"`
		To     string `json:"to"`
		Agents []struct {
			AgentID   *int64 `json:"agent_id"`
			AgentName string `json:"agent_name"`
			Open      int    `json:"open"`
			Closed    int    `json:"closed"`
			Total     int    `json:"total"`
		} `json:"agents"`
		Totals struct {
			Total int `json:"total"`
		} `json:"totals"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Month != "2025-02" || body.From != "2025-02-01T00:00:00Z" || body.To != "2025-02-28T23:59:59Z" ||
		len(body.Agents) != 2 || body.Agents[0].AgentName != "Alicia" || body.Agents[0].Closed != 2 || body.Agents[1].AgentID != nil || body.Totals.Total != 4 {
		t.Errorf("cuerpo: %s", r.Body.String())
	}
	if rep.monthly.Month != "2025-02" || rep.monthly.OrganizationID == nil || *rep.monthly.OrganizationID != 2 {
		t.Errorf("consulta: %+v", rep.monthly)
	}

	for format, ct := range map[string]string{"csv": "text/csv; charset=utf-8", "pdf": "application/pdf", "zip": "application/zip"} {
		r = do(h, "GET", "/api/v1/reports/monthly/export?month=2025-02&format="+format, "", bearer)
		if r.Code != 200 || r.Header().Get("Content-Type") != ct {
			t.Errorf("%s: estado %d, tipo %q", format, r.Code, r.Header().Get("Content-Type"))
			continue
		}
		_, p, _ := mime.ParseMediaType(r.Header().Get("Content-Disposition"))
		if p["filename"] != "informe-mensual-2025-02."+format {
			t.Errorf("%s: nombre %q", format, p["filename"])
		}
	}
	r = do(h, "GET", "/api/v1/reports/monthly/export?month=2025-02&filename=Febrero+2025", "", bearer)
	if _, p, _ := mime.ParseMediaType(r.Header().Get("Content-Disposition")); p["filename"] != "Febrero 2025.csv" {
		t.Errorf("nombre elegido: %q", p["filename"])
	}
}

func TestExportErrorResponses(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{services.ErrExportTooLarge, http.StatusUnprocessableEntity, "export_too_large"},
		{&services.ValidationError{Fields: map[string]string{"month": "mes mal"}}, http.StatusBadRequest, "invalid_query"},
		{&services.ValidationError{Fields: map[string]string{"sort": "orden mal"}}, http.StatusBadRequest, "invalid_query"},
		{services.ErrNotFound, http.StatusNotFound, "not_found"},
		{services.ErrForbidden, http.StatusForbidden, "forbidden"},
		{errors.New("fallo con 10.0.0.9"), http.StatusInternalServerError, "internal_error"},
	}
	for _, c := range cases {
		h := exportRouter(t, &recReports{err: c.err}, io.Discard)
		for _, path := range []string{"/api/v1/tickets/export", "/api/v1/reports/monthly", "/api/v1/reports/monthly/export"} {
			r := do(h, "GET", path, "", bearer)
			if r.Code != c.status || errorCode(t, r) != c.code {
				t.Errorf("%s con %v: estado %d / %q", path, c.err, r.Code, errorCode(t, r))
			}
			if strings.Contains(r.Body.String(), "10.0.0.9") {
				t.Errorf("%s filtra el error interno", path)
			}
			if cd := r.Header().Get("Content-Disposition"); cd != "" {
				t.Errorf("%s: un error no debe ser una descarga (%q)", path, cd)
			}
		}
	}
}

func TestInvalidExportParametersNeverReachTheService(t *testing.T) {
	rep := &recReports{tickets: sampleTicketsForExport()}
	h := exportRouter(t, rep, io.Discard)
	for _, q := range []string{"format=exe", "filename=../x", "limit=5", "foo=1", "created_from=ayer", "filename=a%0D%0Ab"} {
		r := do(h, "GET", "/api/v1/tickets/export?"+q, "", bearer)
		if r.Code != http.StatusBadRequest || errorCode(t, r) != "invalid_query" {
			t.Errorf("?%s: estado %d / %q", q, r.Code, errorCode(t, r))
		}
	}
	for _, q := range []string{"format=exe", "filename=CON", "organization_id=x", "foo=1"} {
		if r := do(h, "GET", "/api/v1/reports/monthly/export?"+q, "", bearer); r.Code != http.StatusBadRequest {
			t.Errorf("informe ?%s: estado %d", q, r.Code)
		}
	}
	if rep.exported != 0 {
		t.Errorf("el servicio se llamó %d veces con parámetros inválidos", rep.exported)
	}
	// El nombre de un error indica qué parámetro falla.
	r := do(h, "GET", "/api/v1/tickets/export?format=exe", "", bearer)
	if !strings.Contains(r.Body.String(), `"format"`) {
		t.Errorf("el error debe nombrar el parámetro: %s", r.Body.String())
	}
}

func TestExportRoutesDoNotShadowTheTicketIDRoute(t *testing.T) {
	rep := &recReports{tickets: sampleTicketsForExport()}
	h := exportRouter(t, rep, io.Discard)
	if r := do(h, "GET", "/api/v1/tickets/export", "", bearer); r.Code != 200 || rep.exported != 1 {
		t.Errorf("/tickets/export: estado %d", r.Code)
	}
	// Solo se admite GET y POST/PUT/DELETE siguen sin ser exportaciones.
	for _, m := range []string{"POST", "PUT"} {
		if r := do(h, m, "/api/v1/reports/monthly", "{}", bearer); r.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /reports/monthly: estado %d", m, r.Code)
		}
	}
}

func TestExportEventIsLoggedWithoutTheQuery(t *testing.T) {
	var logs bytes.Buffer
	h := exportRouter(t, &recReports{tickets: sampleTicketsForExport()}, &logs)
	do(h, "GET", "/api/v1/tickets/export?q=texto-secreto&format=zip&filename=nombre-privado", "", bearer)
	out := logs.String()
	for _, want := range []string{"exportación", "user_id=1", "kind=tickets", "format=zip", "rows=2"} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en el log:\n%s", want, out)
		}
	}
	for _, secret := range []string{"texto-secreto", "nombre-privado", "VPN caída"} {
		if strings.Contains(out, secret) {
			t.Errorf("el log contiene %q", secret)
		}
	}
}

// ---------- Panel web ----------

var webCookie = map[string]string{"Cookie": "ticketflow_session=t"}

func TestWebExportPagesRequireLogin(t *testing.T) {
	rep := &recReports{}
	h := exportRouter(t, rep, io.Discard)
	for _, path := range []string{"/app/export", "/app/export/tickets", "/app/export/monthly"} {
		if r := do(h, "GET", path, "", nil); r.Code != http.StatusSeeOther || r.Header().Get("Location") != "/app/login" {
			t.Errorf("%s: estado %d, Location %q", path, r.Code, r.Header().Get("Location"))
		}
	}
	if rep.exported != 0 {
		t.Error("sin sesión no se debe generar nada")
	}
}

func TestWebExportPageForm(t *testing.T) {
	h := exportRouter(t, &recReports{maxRows: 777}, io.Discard)
	r := do(h, "GET", "/app/export?q=vpn&status=open&priority=high&category=Red&tag=a&created_from=2025-01-01&sort=title&dir=asc", "", webCookie)
	if r.Code != 200 {
		t.Fatalf("estado %d", r.Code)
	}
	body := r.Body.String()
	for _, want := range []string{
		`action="/app/export/tickets"`, `action="/app/export/monthly"`, `method="get"`, "hasta 777 por archivo",
		`value="vpn"`, `name="status" value="open" checked`, `name="priority" value="high" checked`, `value="Red"`, `value="2025-01-01"`,
		`<option value="title" selected>`, `<option value="asc" selected>`,
		`name="format"`, `<option value="csv"`, `<option value="pdf"`, `<option value="zip"`, `name="filename"`,
		`type="month"`, `value="2025-03"`, `href="/app/export"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
}

func TestWebDownloadReturnsAnAttachment(t *testing.T) {
	rep := &recReports{tickets: sampleTicketsForExport()}
	h := exportRouter(t, rep, io.Discard)

	r := do(h, "GET", "/app/export/tickets?q=vpn&format=pdf&filename=Resumen+de+marzo", "", webCookie)
	if r.Code != 200 || r.Header().Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(r.Body.Bytes(), []byte("%PDF-")) {
		t.Fatalf("descarga: estado %d, tipo %q", r.Code, r.Header().Get("Content-Type"))
	}
	if _, p, _ := mime.ParseMediaType(r.Header().Get("Content-Disposition")); p["filename"] != "Resumen de marzo.pdf" {
		t.Errorf("nombre: %q", p["filename"])
	}
	if rep.query.Q != "vpn" {
		t.Errorf("el panel aplica la búsqueda: %+v", rep.query)
	}

	r = do(h, "GET", "/app/export/monthly?month=2025-02&format=zip", "", webCookie)
	if r.Code != 200 || r.Header().Get("Content-Type") != "application/zip" || rep.monthly.Month != "2025-02" {
		t.Errorf("informe mensual: estado %d, consulta %+v", r.Code, rep.monthly)
	}
}

func TestWebDownloadErrorsReturnToTheForm(t *testing.T) {
	cases := []struct {
		name, path, want string
		status           int
		err              error
	}{
		{"formato", "/app/export/tickets?format=exe", "debe ser csv, pdf o zip", 400, nil},
		{"nombre", "/app/export/tickets?filename=../x", "nombre de archivo no válido", 400, nil},
		{"filtro", "/app/export/tickets?created_from=ayer", "Búsqueda no válida", 400, nil},
		{"límite", "/app/export/tickets?limit=5", "no se admite en las exportaciones", 400, nil},
		{"demasiado grande", "/app/export/tickets", "supera el máximo de 100 tickets", 422, services.ErrExportTooLarge},
		{"validación del servicio", "/app/export/tickets?sort=x", "Búsqueda no válida", 400, &services.ValidationError{Fields: map[string]string{"sort": "orden mal"}}},
		{"informe: formato", "/app/export/monthly?month=2025-02&format=exe", "debe ser csv, pdf o zip", 400, nil},
		{"informe: nombre", "/app/export/monthly?month=2025-02&filename=a/b", "nombre de archivo no válido", 400, nil},
		{"informe: mes", "/app/export/monthly?month=febrero", "el mes debe tener el formato AAAA-MM", 400, &services.ValidationError{Fields: map[string]string{"month": "el mes debe tener el formato AAAA-MM, por ejemplo 2025-03"}}},
	}
	for _, c := range cases {
		h := exportRouter(t, &recReports{err: c.err}, io.Discard)
		r := do(h, "GET", c.path, "", webCookie)
		if r.Code != c.status || !strings.Contains(r.Body.String(), c.want) || !strings.Contains(r.Body.String(), "<h1>Exportar</h1>") {
			t.Errorf("%s: estado %d, esperaba %d con %q", c.name, r.Code, c.status, c.want)
		}
		if r.Header().Get("Content-Disposition") != "" {
			t.Errorf("%s: un error no debe ser una descarga", c.name)
		}
	}
	// Los errores del servicio que no son de formulario siguen su camino normal.
	for _, c := range []struct {
		err    error
		status int
	}{{services.ErrNotFound, 404}, {services.ErrForbidden, 403}, {errors.New("fallo"), 500}} {
		h := exportRouter(t, &recReports{err: c.err}, io.Discard)
		if r := do(h, "GET", "/app/export/tickets", "", webCookie); r.Code != c.status {
			t.Errorf("%v: estado %d, se esperaba %d", c.err, r.Code, c.status)
		}
	}
}

func TestWebDownloadErrorPageKeepsTheUserInput(t *testing.T) {
	h := exportRouter(t, &recReports{}, io.Discard)
	r := do(h, "GET", "/app/export/tickets?q=mi+b%C3%BAsqueda&status=closed&format=exe&filename=nombre", "", webCookie)
	body := r.Body.String()
	for _, want := range []string{`value="mi búsqueda"`, `name="status" value="closed" checked`, `value="nombre"`} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	r = do(h, "GET", "/app/export/monthly?month=2024-11&format=exe&filename=informe", "", webCookie)
	body = r.Body.String()
	if !strings.Contains(body, `value="2024-11"`) || !strings.Contains(body, `value="informe"`) {
		t.Errorf("el formulario del informe conserva los valores:\n%s", body)
	}
	// Los errores del informe aparecen en su formulario, no en el de tickets.
	i := strings.Index(body, "Informe mensual</h2>")
	if i < 0 || !strings.Contains(body[i:], "debe ser csv, pdf o zip") || strings.Contains(body[:i], "debe ser csv, pdf o zip") {
		t.Error("el error del informe debe mostrarse junto al formulario del informe")
	}
}

func TestWebExportEscapesUserInput(t *testing.T) {
	h := exportRouter(t, &recReports{}, io.Discard)
	evil := `"><script>alert(1)</script>`
	r := do(h, "GET", "/app/export/tickets?format=exe&filename="+url.QueryEscape(evil)+"&q="+url.QueryEscape(evil), "", webCookie)
	if strings.Contains(r.Body.String(), "<script>alert") {
		t.Errorf("el HTML no escapó la entrada del usuario:\n%s", r.Body.String())
	}
}
