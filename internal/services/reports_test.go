package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"ticketflow/internal/models"
)

func (w *tkWorld) reports(max int) *ReportService { return NewReportService(w.tickets, max) }

// ---------- Exportación de tickets ----------

func TestNewReportServiceDefaultsTheLimit(t *testing.T) {
	w := newTkWorld(t)
	for _, n := range []int{0, -3} {
		if got := w.reports(n).MaxRows(); got != DefaultExportMaxRows {
			t.Errorf("maxRows=%d → %d", n, got)
		}
	}
	if got := w.reports(7).MaxRows(); got != 7 {
		t.Errorf("MaxRows = %d", got)
	}
}

func titlesOf(tickets []*models.Ticket) []string {
	out := make([]string, len(tickets))
	for i, tk := range tickets {
		out[i] = tk.Title
	}
	return out
}

func TestExportTicketsRespectsVisibilityOfEachRole(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	r := w.reports(100)
	w.create(t, w.acmeCustomer, "Acme cliente 1")
	w.create(t, w.acmeCustomer2, "Acme cliente 2")
	w.create(t, w.acmeAgent, "Acme agente")
	w.create(t, w.globexCustomer, "Globex cliente")

	cases := []struct {
		name  string
		actor *models.User
		q     TicketQuery
		want  []string
		err   error
	}{
		{"global: todo", w.global, TicketQuery{}, []string{"Acme cliente 1", "Acme cliente 2", "Acme agente", "Globex cliente"}, nil},
		{"global: una organización", w.global, TicketQuery{OrganizationID: &w.globex.ID}, []string{"Globex cliente"}, nil},
		{"administrador de Acme", w.acmeAdmin, TicketQuery{}, []string{"Acme cliente 1", "Acme cliente 2", "Acme agente"}, nil},
		{"agente de Acme", w.acmeAgent, TicketQuery{}, []string{"Acme cliente 1", "Acme cliente 2", "Acme agente"}, nil},
		{"agente de Globex", w.globexAgent, TicketQuery{}, []string{"Globex cliente"}, nil},
		{"cliente: solo los suyos", w.acmeCustomer, TicketQuery{}, []string{"Acme cliente 1"}, nil},
		{"otro cliente: solo los suyos", w.acmeCustomer2, TicketQuery{}, []string{"Acme cliente 2"}, nil},
		{"sin organización", w.selfAdded, TicketQuery{}, nil, nil},
		{"administrador de otra organización", w.globexAdmin, TicketQuery{OrganizationID: &w.acme.ID}, nil, ErrNotFound},
		{"cliente de otra organización", w.acmeCustomer, TicketQuery{OrganizationID: &w.globex.ID}, nil, ErrNotFound},
		{"sin actor", nil, TicketQuery{}, nil, ErrForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := r.ExportTickets(ctx, c.actor, c.q)
			if !isErr(err, c.err) {
				t.Fatalf("err = %v, want %v", err, c.err)
			}
			if c.err == nil && !sameStrings(titlesOf(got), c.want) {
				t.Errorf("got %v, want %v", titlesOf(got), c.want)
			}
		})
	}
	// Una búsqueda por texto no amplía lo que ve un cliente.
	if got, _ := r.ExportTickets(ctx, w.acmeCustomer, TicketQuery{Q: "cliente 2"}); len(got) != 0 {
		t.Errorf("el cliente exportó un ticket ajeno: %v", titlesOf(got))
	}
}

func TestExportTicketsUsesTheSameFiltersAndOrderAsTheList(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	r := w.reports(100)
	mk := func(title, desc string, prio models.TicketPriority, tags ...string) {
		w.clock.Advance(time.Hour)
		if _, err := w.tickets.Create(ctx, w.acmeCustomer, CreateTicketInput{Title: title, Description: desc, Priority: prio, Tags: tags}); err != nil {
			t.Fatal(err)
		}
	}
	mk("Alfa", "El ÁRBOL", models.PriorityLow, "vpn")
	mk("Beta", "Servidor", models.PriorityHigh, "vpn", "red")
	mk("Gamma", "Impresora", models.PriorityUrgent)

	queries := []TicketQuery{
		{},
		{Q: "árbol"},
		{Q: "servidor impresora"},
		{Tags: []string{"vpn"}},
		{Tags: []string{"vpn", "red"}},
		{Priorities: []models.TicketPriority{models.PriorityHigh, models.PriorityUrgent}},
		{Sort: "title", Dir: "desc"},
		{Sort: "priority", Dir: "desc"},
		{Sort: "priority"},
		{Unassigned: true, Sort: "title"},
	}
	for _, q := range queries {
		exported, err := r.ExportTickets(ctx, w.acmeAdmin, q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		listed, err := w.tickets.List(ctx, w.acmeAdmin, q)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(titlesOf(exported), titlesOf(listed.Items)) {
			t.Errorf("%+v: exportación %v, listado %v", q, titlesOf(exported), titlesOf(listed.Items))
		}
	}
}

func TestExportTicketsIgnoresPagination(t *testing.T) {
	w := newTkWorld(t)
	r := w.reports(100)
	for i := range 12 {
		w.clock.Advance(time.Minute)
		w.create(t, w.acmeAgent, fmt.Sprintf("T%02d", i))
	}
	got, err := r.ExportTickets(context.Background(), w.acmeAdmin, TicketQuery{Limit: 3, Offset: 5, Sort: "id"})
	if err != nil || len(got) != 12 || got[0].Title != "T00" {
		t.Errorf("la exportación incluye todos: (%d, %v)", len(got), err)
	}
	// Más de 200 (el máximo de una página del listado) también se exporta entero.
	big := w.reports(500)
	for i := range 250 {
		w.clock.Advance(time.Second)
		err := w.tickets.tickets.Create(context.Background(), &models.Ticket{
			OrganizationID: w.acme.ID, Title: fmt.Sprint("Masivo ", i), Description: "d", Priority: models.PriorityLow, Status: models.StatusOpen,
			Category: "x", CreatorID: w.acmeAgent.ID, CreatedAt: w.clock.Now(), UpdatedAt: w.clock.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	all, err := big.ExportTickets(context.Background(), w.acmeAdmin, TicketQuery{})
	if err != nil || len(all) != 262 {
		t.Errorf("exportación grande: (%d, %v)", len(all), err)
	}
}

func TestExportTicketsEnforcesTheMaximum(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	for i := range 5 {
		w.clock.Advance(time.Minute)
		w.create(t, w.acmeAgent, fmt.Sprintf("T%d", i))
	}
	// Con exactamente el máximo se exporta; con uno más se rechaza (no se trunca).
	if got, err := w.reports(5).ExportTickets(ctx, w.acmeAdmin, TicketQuery{}); err != nil || len(got) != 5 {
		t.Errorf("justo en el máximo: (%d, %v)", len(got), err)
	}
	got, err := w.reports(4).ExportTickets(ctx, w.acmeAdmin, TicketQuery{})
	if !errors.Is(err, ErrExportTooLarge) || got != nil {
		t.Errorf("un ticket por encima del máximo: (%v, %v)", got, err)
	}
	// Acotar la búsqueda lo permite.
	if got, err := w.reports(4).ExportTickets(ctx, w.acmeAdmin, TicketQuery{Q: "T3"}); err != nil || len(got) != 1 {
		t.Errorf("búsqueda acotada: (%v, %v)", got, err)
	}
	// El límite cuenta lo que ve el usuario, no lo que hay en total.
	if got, err := w.reports(1).ExportTickets(ctx, w.globexAgent, TicketQuery{}); err != nil || len(got) != 0 {
		t.Errorf("otra organización: (%v, %v)", got, err)
	}
}

func TestExportTicketsValidatesTheQuery(t *testing.T) {
	w := newTkWorld(t)
	r := w.reports(100)
	now := w.clock.Now()
	before := now.Add(-time.Hour)
	for name, c := range map[string]struct {
		q     TicketQuery
		field string
	}{
		"estado inválido":    {TicketQuery{Statuses: []models.TicketStatus{"x"}}, "status"},
		"orden inválido":     {TicketQuery{Sort: "password_hash"}, "sort"},
		"inyección en orden": {TicketQuery{Sort: "id; DROP TABLE tickets"}, "sort"},
		"sentido inválido":   {TicketQuery{Dir: "up"}, "dir"},
		"fechas invertidas":  {TicketQuery{CreatedFrom: &now, CreatedTo: &before}, "created_from"},
		"etiqueta inválida":  {TicketQuery{Tags: []string{"a b"}}, "tag"},
	} {
		if _, err := r.ExportTickets(context.Background(), w.acmeAdmin, c.q); fieldsOf(t, err)[c.field] == "" {
			t.Errorf("%s: se esperaba un error en %s: %v", name, c.field, err)
		}
	}
}

// ---------- Informe mensual ----------

// monthlyWorld crea tickets en fechas y estados conocidos de Acme y Globex.
//
//	Acme, febrero de 2025:
//	  Alicia (agente):  1 open, 1 resolved, 2 closed       (4)
//	  Admin (org_admin): 1 in_progress                      (1)
//	  sin agente:        1 open, 1 on_hold                  (2)
//	Acme, enero y marzo: un ticket de Alicia cada mes.
//	Globex, febrero: 1 open de su agente.
func monthlyWorld(t *testing.T) *tkWorld {
	t.Helper()
	w := newTkWorld(t)
	ctx := context.Background()
	mk := func(created time.Time, owner *models.User, assignee *models.User, status models.TicketStatus) {
		t.Helper()
		w.clock.t = created
		var tk *models.Ticket
		var err error
		if owner.IsGlobalAdmin() {
			tk, err = w.tickets.Create(ctx, owner, CreateTicketInput{Title: "T", Description: "d", OrganizationID: &w.acme.ID})
		} else {
			tk, err = w.tickets.Create(ctx, owner, CreateTicketInput{Title: "T", Description: "d"})
		}
		if err != nil {
			t.Fatal(err)
		}
		if assignee != nil {
			if _, err := w.tickets.Assign(ctx, w.global, tk.ID, assignee.ID); err != nil {
				t.Fatal(err)
			}
		}
		if status != models.StatusOpen {
			if _, err := w.tickets.ChangeStatus(ctx, w.global, tk.ID, status); err != nil {
				t.Fatal(err)
			}
		}
	}
	day := func(m time.Month, d, h, min, s int) time.Time { return time.Date(2025, m, d, h, min, s, 0, time.UTC) }

	mk(day(time.February, 1, 0, 0, 0), w.acmeCustomer, w.acmeAgent, models.StatusOpen) // límite inferior
	mk(day(time.February, 5, 10, 0, 0), w.acmeCustomer, w.acmeAgent, models.StatusResolved)
	mk(day(time.February, 9, 10, 0, 0), w.acmeCustomer, w.acmeAgent, models.StatusClosed)
	mk(day(time.February, 28, 23, 59, 59), w.acmeCustomer, w.acmeAgent, models.StatusClosed) // límite superior
	mk(day(time.February, 12, 10, 0, 0), w.acmeCustomer, w.acmeAdmin, models.StatusInProgress)
	mk(day(time.February, 14, 10, 0, 0), w.acmeCustomer, nil, models.StatusOpen)
	mk(day(time.February, 15, 10, 0, 0), w.acmeCustomer2, nil, models.StatusOnHold)
	mk(day(time.January, 31, 23, 59, 59), w.acmeCustomer, w.acmeAgent, models.StatusClosed) // un segundo antes
	mk(day(time.March, 1, 0, 0, 0), w.acmeCustomer, w.acmeAgent, models.StatusOpen)         // un segundo después
	mk(day(time.February, 10, 10, 0, 0), w.globexCustomer, w.globexAgent, models.StatusOpen)
	w.clock.t = time.Date(2025, 3, 10, 12, 0, 0, 0, time.UTC)
	return w
}

func rowFor(r *models.MonthlyReport, agent *models.User) *models.MonthlyAgentRow {
	for i := range r.Agents {
		if agent == nil && r.Agents[i].AgentID == nil {
			return &r.Agents[i]
		}
		if agent != nil && r.Agents[i].AgentID != nil && *r.Agents[i].AgentID == agent.ID {
			return &r.Agents[i]
		}
	}
	return nil
}

func TestMonthlyReportCountsOpenAndClosedPerAgent(t *testing.T) {
	w := monthlyWorld(t)
	rep, err := w.reports(100).MonthlyReport(context.Background(), w.acmeAdmin, MonthlyQuery{Month: "2025-02"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Month != "2025-02" || !rep.From.Equal(time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)) || !rep.To.Equal(time.Date(2025, 2, 28, 23, 59, 59, 0, time.UTC)) {
		t.Errorf("periodo: %s %v – %v", rep.Month, rep.From, rep.To)
	}
	if len(rep.Agents) != 3 {
		t.Fatalf("filas: %+v", rep.Agents)
	}

	alicia := rowFor(rep, w.acmeAgent)
	if alicia == nil || alicia.AgentName != "Usuario agent@acme.test" ||
		alicia.Open != 1 || alicia.Resolved != 1 || alicia.Closed != 2 || alicia.InProgress != 0 || alicia.OnHold != 0 || alicia.Total != 4 {
		t.Errorf("agente: %+v", alicia)
	}
	admin := rowFor(rep, w.acmeAdmin)
	if admin == nil || admin.InProgress != 1 || admin.Total != 1 || admin.Open != 0 || admin.Closed != 0 {
		t.Errorf("administrador: %+v", admin)
	}
	none := rowFor(rep, nil)
	if none == nil || none.AgentName != "" || none.Open != 1 || none.OnHold != 1 || none.Total != 2 {
		t.Errorf("sin agente: %+v", none)
	}
	if want := (models.MonthlyAgentRow{Open: 2, InProgress: 1, OnHold: 1, Resolved: 1, Closed: 2, Total: 7}); rep.Totals != want {
		t.Errorf("totales: %+v, se esperaba %+v", rep.Totals, want)
	}
	// Los totales cuadran con la suma de las filas, y cada fila consigo misma.
	var sum models.MonthlyAgentRow
	for _, r := range rep.Agents {
		if r.Total != r.Open+r.InProgress+r.OnHold+r.Resolved+r.Closed {
			t.Errorf("la fila %+v no cuadra", r)
		}
		sum.Open += r.Open
		sum.InProgress += r.InProgress
		sum.OnHold += r.OnHold
		sum.Resolved += r.Resolved
		sum.Closed += r.Closed
		sum.Total += r.Total
	}
	if sum != rep.Totals {
		t.Errorf("suma de filas %+v ≠ totales %+v", sum, rep.Totals)
	}
}

func TestMonthlyReportMonthBoundaries(t *testing.T) {
	w := monthlyWorld(t)
	ctx := context.Background()
	r := w.reports(100)
	total := func(month string) int {
		rep, err := r.MonthlyReport(ctx, w.acmeAdmin, MonthlyQuery{Month: month})
		if err != nil {
			t.Fatalf("%s: %v", month, err)
		}
		return rep.Totals.Total
	}
	// Los tickets de las 00:00:00 del día 1 y de las 23:59:59 del último día cuentan
	// en su mes; los de un segundo antes y un segundo después, en el contiguo.
	if got := total("2025-01"); got != 1 {
		t.Errorf("enero: %d", got)
	}
	if got := total("2025-02"); got != 7 {
		t.Errorf("febrero: %d", got)
	}
	if got := total("2025-03"); got != 1 {
		t.Errorf("marzo: %d", got)
	}
	if got := total("2025-04"); got != 0 {
		t.Errorf("abril: %d", got)
	}
	if got := total("2020-01"); got != 0 {
		t.Errorf("un mes lejano: %d", got)
	}
	// Año bisiesto: febrero de 2024 termina el día 29.
	rep, _ := r.MonthlyReport(ctx, w.acmeAdmin, MonthlyQuery{Month: "2024-02"})
	if !rep.To.Equal(time.Date(2024, 2, 29, 23, 59, 59, 0, time.UTC)) {
		t.Errorf("febrero de 2024 termina en %v", rep.To)
	}
	rep, _ = r.MonthlyReport(ctx, w.acmeAdmin, MonthlyQuery{Month: "2025-12"})
	if !rep.To.Equal(time.Date(2025, 12, 31, 23, 59, 59, 0, time.UTC)) {
		t.Errorf("diciembre termina en %v", rep.To)
	}
}

func TestMonthlyReportDefaultsToTheCurrentMonth(t *testing.T) {
	w := monthlyWorld(t) // el reloj marca el 10 de marzo de 2025
	rep, err := w.reports(100).MonthlyReport(context.Background(), w.acmeAdmin, MonthlyQuery{})
	if err != nil || rep.Month != "2025-03" || rep.Totals.Total != 1 {
		t.Errorf("(%+v, %v)", rep, err)
	}
	if rep, _ = w.reports(100).MonthlyReport(context.Background(), w.acmeAdmin, MonthlyQuery{Month: "  2025-02  "}); rep.Month != "2025-02" {
		t.Errorf("el mes se recorta: %q", rep.Month)
	}
}

func TestMonthlyReportValidatesTheMonth(t *testing.T) {
	w := monthlyWorld(t)
	for _, m := range []string{"2025", "2025-2", "2025-13", "2025-00", "25-02", "febrero", "2025/02", "2025-02-01", "' OR 1=1", "20250", "２０２５-０２", "2025-02-"} {
		_, err := w.reports(100).MonthlyReport(context.Background(), w.acmeAdmin, MonthlyQuery{Month: m})
		if fieldsOf(t, err)["month"] == "" {
			t.Errorf("mes %q: se esperaba un error de validación: %v", m, err)
		}
	}
	// Los espacios y saltos de línea alrededor se recortan.
	for _, m := range []string{" 2025-02", "2025-02 ", "2025-02\n"} {
		if rep, err := w.reports(100).MonthlyReport(context.Background(), w.acmeAdmin, MonthlyQuery{Month: m}); err != nil || rep.Month != "2025-02" {
			t.Errorf("mes %q: (%v, %v)", m, rep, err)
		}
	}
}

func TestMonthlyReportRespectsVisibilityOfEachRole(t *testing.T) {
	w := monthlyWorld(t)
	ctx := context.Background()
	r := w.reports(100)
	q := MonthlyQuery{Month: "2025-02"}

	cases := []struct {
		name   string
		actor  *models.User
		q      MonthlyQuery
		total  int
		agents int
		err    error
	}{
		{"global: todas las organizaciones", w.global, q, 8, 4, nil},
		{"global: solo Globex", w.global, MonthlyQuery{Month: "2025-02", OrganizationID: &w.globex.ID}, 1, 1, nil},
		{"global: solo Acme", w.global, MonthlyQuery{Month: "2025-02", OrganizationID: &w.acme.ID}, 7, 3, nil},
		{"administrador de Acme", w.acmeAdmin, q, 7, 3, nil},
		{"agente de Acme: los tickets de su organización", w.acmeAgent, q, 7, 3, nil},
		{"administrador de Globex", w.globexAdmin, q, 1, 1, nil},
		{"cliente: solo sus tickets", w.acmeCustomer, q, 6, 3, nil}, // 6 de los 7: falta el del otro cliente
		{"otro cliente", w.acmeCustomer2, q, 1, 1, nil},
		{"cliente de Globex", w.globexCustomer, q, 1, 1, nil},
		{"sin organización", w.selfAdded, q, 0, 0, nil},
		{"administrador de Acme pide Globex", w.acmeAdmin, MonthlyQuery{Month: "2025-02", OrganizationID: &w.globex.ID}, 0, 0, ErrNotFound},
		{"cliente pide otra organización", w.acmeCustomer, MonthlyQuery{Month: "2025-02", OrganizationID: &w.globex.ID}, 0, 0, ErrNotFound},
		{"propia organización indicada", w.acmeAdmin, MonthlyQuery{Month: "2025-02", OrganizationID: &w.acme.ID}, 7, 3, nil},
		{"sin actor", nil, q, 0, 0, ErrForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rep, err := r.MonthlyReport(ctx, c.actor, c.q)
			if !isErr(err, c.err) {
				t.Fatalf("err = %v, want %v", err, c.err)
			}
			if c.err == nil && (rep.Totals.Total != c.total || len(rep.Agents) != c.agents) {
				t.Errorf("total %d en %d filas; se esperaban %d en %d: %+v", rep.Totals.Total, len(rep.Agents), c.total, c.agents, rep.Agents)
			}
		})
	}

	// Un cliente no cuenta los tickets de otros ni ve a otros agentes si no le tocaron.
	rep, _ := r.MonthlyReport(ctx, w.acmeCustomer, q)
	if row := rowFor(rep, nil); row == nil || row.OnHold != 0 || row.Open != 1 {
		t.Errorf("fila sin agente del cliente: %+v", row)
	}
	if rowFor(rep, w.globexAgent) != nil {
		t.Error("el cliente ve un agente de otra organización")
	}
}

func TestMonthlyReportRowOrder(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	mkAgent := func(email, name string) *models.User {
		u, err := w.svc.CreateUser(ctx, CreateUserInput{Email: email, Name: name, Password: pw, Role: models.RoleAgent, OrganizationID: &w.acme.ID})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	zoe, ana, bea, ana2 := mkAgent("zoe@acme.test", "Zoe"), mkAgent("ana@acme.test", "ana"), mkAgent("bea@acme.test", "Álvaro"), mkAgent("ana2@acme.test", "ana")
	for _, a := range []*models.User{zoe, ana, bea, ana2} {
		tk := w.create(t, w.acmeCustomer, "T "+a.Name)
		w.mustAssign(t, w.acmeAdmin, tk.ID, a)
	}
	w.create(t, w.acmeCustomer, "sin agente") // va al final aunque no tenga nombre

	rep, err := w.reports(100).MonthlyReport(ctx, w.acmeAdmin, MonthlyQuery{Month: w.clock.Now().Format("2006-01")})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rep.Agents {
		if r.AgentID == nil {
			got = append(got, "(sin agente)")
		} else {
			got = append(got, fmt.Sprint(r.AgentName, "#", *r.AgentID))
		}
	}
	want := []string{
		fmt.Sprint("ana#", ana.ID), fmt.Sprint("ana#", ana2.ID), // empate de nombre: por id
		fmt.Sprint("Zoe#", zoe.ID), "(sin agente)",
	}
	// «Álvaro» se ordena con las minúsculas Unicode: después de «zoe» en un orden por bytes.
	// Lo importante es que el orden sea estable, sin distinguir mayúsculas y con «sin agente» al final.
	if got[len(got)-1] != "(sin agente)" || !strings.HasPrefix(got[0], "ana#") || !strings.HasPrefix(got[1], "ana#") {
		t.Errorf("orden: %v (referencia: %v)", got, want)
	}
	if !slices.IsSortedFunc(rep.Agents[:len(rep.Agents)-1], func(a, b models.MonthlyAgentRow) int {
		return strings.Compare(strings.ToLower(a.AgentName), strings.ToLower(b.AgentName))
	}) {
		t.Errorf("las filas de agentes deben ir ordenadas por nombre sin distinguir mayúsculas: %v", got)
	}
	if *rep.Agents[0].AgentID > *rep.Agents[1].AgentID {
		t.Error("a igual nombre, por identificador")
	}
}

func TestMonthlyReportWithoutTickets(t *testing.T) {
	w := newTkWorld(t)
	rep, err := w.reports(100).MonthlyReport(context.Background(), w.acmeAdmin, MonthlyQuery{Month: "2025-02"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Agents == nil || len(rep.Agents) != 0 || rep.Totals.Total != 0 {
		t.Errorf("informe vacío: %+v", rep)
	}
}

func TestMonthlyReportOnlyListsAgentsWithTicketsThatMonth(t *testing.T) {
	w := monthlyWorld(t)
	rep, _ := w.reports(100).MonthlyReport(context.Background(), w.acmeAdmin, MonthlyQuery{Month: "2025-03"})
	if len(rep.Agents) != 1 || rowFor(rep, w.acmeAgent) == nil || rowFor(rep, w.acmeAdmin) != nil {
		t.Errorf("marzo: %+v", rep.Agents)
	}
}
