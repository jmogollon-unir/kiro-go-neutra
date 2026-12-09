package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"ticketflow/internal/models"
)

func day(month time.Month, d int) time.Time { return time.Date(2025, month, d, 10, 0, 0, 0, time.UTC) }

type tkEnv struct {
	db           *sql.DB
	tix          *TicketRepository
	users        *UserRepository
	acme, globex *models.Organization
	cust, agent  *models.User
	globexCust   *models.User
}

func newTkEnv(t *testing.T) *tkEnv {
	t.Helper()
	db := newDB(t)
	orgs, users := NewOrganizationRepository(db), NewUserRepository(db)
	e := &tkEnv{db: db, tix: NewTicketRepository(db), users: users}
	e.acme, e.globex = createOrg(t, orgs, "Acme"), createOrg(t, orgs, "Globex")
	e.cust = createMember(t, users, "cust@acme.test", models.RoleCustomer, e.acme.ID)
	e.agent = createMember(t, users, "agent@acme.test", models.RoleAgent, e.acme.ID)
	e.globexCust = createMember(t, users, "cust@globex.test", models.RoleCustomer, e.globex.ID)
	return e
}

// add inserta un ticket abierto y de prioridad media de Acme, creado por el cliente;
// mutate permite cambiar cualquier campo.
func (e *tkEnv) add(t *testing.T, title string, mutate func(*models.Ticket)) *models.Ticket {
	t.Helper()
	tk := &models.Ticket{
		OrganizationID: e.acme.ID, Title: title, Description: "descripción de " + title,
		Priority: models.PriorityMedium, Status: models.StatusOpen, Category: "general", Tags: []string{},
		CreatorID: e.cust.ID, CreatedAt: day(time.January, 1), UpdatedAt: day(time.January, 1),
	}
	if mutate != nil {
		mutate(tk)
	}
	if err := e.tix.Create(context.Background(), tk); err != nil {
		t.Fatalf("crear %q: %v", title, err)
	}
	return tk
}

func (e *tkEnv) titles(t *testing.T, f models.TicketFilter) []string {
	t.Helper()
	if f.Limit == 0 {
		f.Limit = 100
	}
	if f.Sort == "" {
		f.Sort = "id"
	}
	list, _, err := e.tix.List(context.Background(), f)
	if err != nil {
		t.Fatalf("List(%+v): %v", f, err)
	}
	out := make([]string, len(list))
	for i, tk := range list {
		out[i] = tk.Title
	}
	return out
}

func sameSet(got, want []string) bool {
	g, w := slices.Clone(got), slices.Clone(want)
	slices.Sort(g)
	slices.Sort(w)
	return slices.Equal(g, w)
}

// dataset crea tickets con valores conocidos para probar filtros y orden.
func (e *tkEnv) dataset(t *testing.T) {
	t.Helper()
	agent := e.agent.ID
	e.add(t, "VPN caída", func(k *models.Ticket) {
		k.Description, k.Priority, k.Category, k.Tags = "No conecta a la vpn de la oficina", models.PriorityHigh, "Red", []string{"vpn", "remoto"}
		k.CreatedAt = day(time.January, 10)
	})
	e.add(t, "Impresora atascada", func(k *models.Ticket) {
		k.Description, k.Priority, k.Status, k.Category, k.Tags = "Papel atascado en planta 2", models.PriorityLow, models.StatusInProgress, "hardware", []string{"impresora"}
		k.AssigneeID, k.CreatedAt = &agent, day(time.January, 12)
	})
	e.add(t, "Acceso a Finanzas", func(k *models.Ticket) {
		k.Description, k.Status, k.Category, k.Tags = "Permisos de lectura para contabilidad", models.StatusOnHold, "accesos", []string{"permisos", "finanzas"}
		k.AssigneeID, k.CreatorID, k.CreatedAt = &agent, e.agent.ID, day(time.January, 15)
	})
	e.add(t, "Error 500 facturación", func(k *models.Ticket) {
		k.Description, k.Priority, k.Status, k.Category, k.Tags = "Producción caída al emitir facturas", models.PriorityUrgent, models.StatusInProgress, "software", []string{"facturación", "producción"}
		k.AssigneeID, k.CreatedAt = &agent, day(time.February, 1)
	})
	e.add(t, "Sesión caducada", func(k *models.Ticket) {
		k.Description, k.Status, k.Category, k.Tags = "La sesión se cierra sola", models.StatusResolved, "software", []string{"sesión"}
		k.AssigneeID, k.CreatedAt = &agent, day(time.February, 3)
	})
	e.add(t, "Órdenes de compra", func(k *models.Ticket) {
		k.Description, k.Priority, k.Status, k.Category = "El ÁRBOL de aprobación no carga", models.PriorityLow, models.StatusClosed, "compras"
		k.CreatedAt = day(time.February, 10)
	})
	e.add(t, "Descuento 100% aplicado", func(k *models.Ticket) {
		k.Description, k.CreatedAt = "El campo_nombre sale vacío", day(time.March, 1)
	})
	e.add(t, "Descuento 1000 aplicado", func(k *models.Ticket) {
		k.Description, k.CreatedAt = "El campoXnombre sale vacío", day(time.March, 2)
	})
	e.add(t, "VPN de Globex", func(k *models.Ticket) {
		k.OrganizationID, k.CreatorID, k.Priority, k.Tags = e.globex.ID, e.globexCust.ID, models.PriorityUrgent, []string{"vpn"}
		k.Description, k.CreatedAt = "Sin acceso remoto", day(time.March, 5)
	})
}

func TestTicketCreateAndFind(t *testing.T) {
	e := newTkEnv(t)
	ctx := context.Background()
	agent := e.agent.ID
	tk := e.add(t, "VPN caída", func(k *models.Ticket) {
		k.Tags, k.AssigneeID, k.Category = []string{"vpn", "remoto", "a"}, &agent, "Red"
	})
	if tk.ID == 0 {
		t.Fatal("Create no rellenó el ID")
	}

	got, err := e.tix.FindByID(ctx, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "VPN caída" || got.OrganizationID != e.acme.ID || got.OrganizationName != "Acme" ||
		got.CreatorID != e.cust.ID || got.CreatorName != "Usuario cust@acme.test" ||
		got.AssigneeID == nil || *got.AssigneeID != agent || got.AssigneeName != "Usuario agent@acme.test" ||
		got.Priority != models.PriorityMedium || got.Status != models.StatusOpen || got.Category != "Red" ||
		!got.CreatedAt.Equal(day(time.January, 1)) || !got.UpdatedAt.Equal(day(time.January, 1)) {
		t.Errorf("ticket inesperado: %+v", got)
	}
	if !slices.Equal(got.Tags, []string{"a", "remoto", "vpn"}) {
		t.Errorf("las etiquetas deben leerse ordenadas: %v", got.Tags)
	}

	plain := e.add(t, "Sin etiquetas ni agente", nil)
	got, _ = e.tix.FindByID(ctx, plain.ID)
	if got.Tags == nil || len(got.Tags) != 0 || got.AssigneeID != nil || got.AssigneeName != "" {
		t.Errorf("sin etiquetas: Tags=%#v asignado=%v", got.Tags, got.AssigneeID)
	}
	if _, err := e.tix.FindByID(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("ticket inexistente: got %v", err)
	}
}

func TestTicketDatabaseConstraints(t *testing.T) {
	e := newTkEnv(t)
	ctx := context.Background()
	mk := func(mutate func(*models.Ticket)) error {
		tk := &models.Ticket{
			OrganizationID: e.acme.ID, Title: "T", Description: "D", Priority: models.PriorityLow, Status: models.StatusOpen,
			Category: "c", CreatorID: e.cust.ID, CreatedAt: day(1, 1), UpdatedAt: day(1, 1),
		}
		mutate(tk)
		return e.tix.Create(ctx, tk)
	}
	missing := int64(9999)
	for name, mutate := range map[string]func(*models.Ticket){
		"prioridad inválida":   func(k *models.Ticket) { k.Priority = "critical" },
		"estado inválido":      func(k *models.Ticket) { k.Status = "done" },
		"organización ausente": func(k *models.Ticket) { k.OrganizationID = missing },
		"creador inexistente":  func(k *models.Ticket) { k.CreatorID = missing },
		"asignado inexistente": func(k *models.Ticket) { k.AssigneeID = &missing },
	} {
		if err := mk(mutate); err == nil {
			t.Errorf("%s: se esperaba un error", name)
		}
	}
	// Una creación fallida no deja datos a medias.
	var n int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM tickets`).Scan(&n)
	if n != 0 {
		t.Errorf("quedaron %d tickets tras errores", n)
	}
}

func TestTicketListFilters(t *testing.T) {
	e := newTkEnv(t)
	e.dataset(t)
	// Un ticket modificado más tarde que el resto.
	if _, err := e.db.Exec(`UPDATE tickets SET updated_at = ? WHERE title = 'Sesión caducada'`, ts(day(time.April, 1))); err != nil {
		t.Fatal(err)
	}
	id := func(u *models.User) *int64 { return &u.ID }
	date := func(m time.Month, d, h int) *time.Time {
		v := time.Date(2025, m, d, h, 0, 0, 0, time.UTC)
		return &v
	}

	cases := []struct {
		name   string
		filter models.TicketFilter
		want   []string
	}{
		{"organización Acme", models.TicketFilter{OrganizationID: &e.acme.ID}, []string{
			"VPN caída", "Impresora atascada", "Acceso a Finanzas", "Error 500 facturación", "Sesión caducada",
			"Órdenes de compra", "Descuento 100% aplicado", "Descuento 1000 aplicado"}},
		{"organización Globex", models.TicketFilter{OrganizationID: &e.globex.ID}, []string{"VPN de Globex"}},
		{"creador", models.TicketFilter{CreatorID: id(e.agent)}, []string{"Acceso a Finanzas"}},
		{"un estado", models.TicketFilter{Statuses: []models.TicketStatus{models.StatusResolved}}, []string{"Sesión caducada"}},
		{"varios estados", models.TicketFilter{Statuses: []models.TicketStatus{models.StatusInProgress, models.StatusOnHold}},
			[]string{"Impresora atascada", "Acceso a Finanzas", "Error 500 facturación"}},
		{"una prioridad", models.TicketFilter{Priorities: []models.TicketPriority{models.PriorityUrgent}}, []string{"Error 500 facturación", "VPN de Globex"}},
		{"varias prioridades", models.TicketFilter{Priorities: []models.TicketPriority{models.PriorityHigh, models.PriorityLow}},
			[]string{"VPN caída", "Impresora atascada", "Órdenes de compra"}},
		{"categoría sin distinguir mayúsculas", models.TicketFilter{Category: "RED"}, []string{"VPN caída"}},
		{"categoría con acento y sin coincidencias", models.TicketFilter{Category: "Redes"}, nil},
		{"una etiqueta", models.TicketFilter{Tags: []string{"vpn"}}, []string{"VPN caída", "VPN de Globex"}},
		{"varias etiquetas (todas)", models.TicketFilter{Tags: []string{"vpn", "remoto"}}, []string{"VPN caída"}},
		{"etiquetas que no coinciden juntas", models.TicketFilter{Tags: []string{"vpn", "impresora"}}, nil},
		{"etiqueta con acento", models.TicketFilter{Tags: []string{"facturación"}}, []string{"Error 500 facturación"}},
		{"agente", models.TicketFilter{AssigneeID: id(e.agent)}, []string{"Impresora atascada", "Acceso a Finanzas", "Error 500 facturación", "Sesión caducada"}},
		{"sin asignar", models.TicketFilter{OrganizationID: &e.acme.ID, Unassigned: true},
			[]string{"VPN caída", "Órdenes de compra", "Descuento 100% aplicado", "Descuento 1000 aplicado"}},
		{"texto en el título", models.TicketFilter{Terms: []string{"impresora"}}, []string{"Impresora atascada"}},
		{"texto en la descripción", models.TicketFilter{Terms: []string{"contabilidad"}}, []string{"Acceso a Finanzas"}},
		{"texto sin distinguir mayúsculas", models.TicketFilter{Terms: []string{"vpn"}}, []string{"VPN caída", "VPN de Globex"}},
		{"texto: palabras que deben aparecer todas", models.TicketFilter{Terms: []string{"vpn", "oficina"}}, []string{"VPN caída"}},
		{"texto con mayúsculas no ASCII", models.TicketFilter{Terms: []string{"árbol"}}, []string{"Órdenes de compra"}},
		{"texto con inicial no ASCII", models.TicketFilter{Terms: []string{"órdenes"}}, []string{"Órdenes de compra"}},
		{"texto en título y descripción a la vez", models.TicketFilter{Terms: []string{"error", "producción"}}, []string{"Error 500 facturación"}},
		{"el % se busca literalmente", models.TicketFilter{Terms: []string{"100%"}}, []string{"Descuento 100% aplicado"}},
		{"el _ se busca literalmente", models.TicketFilter{Terms: []string{"campo_nombre"}}, []string{"Descuento 100% aplicado"}},
		{"la barra invertida se busca literalmente", models.TicketFilter{Terms: []string{`\`}}, nil},
		{"un % solo no es comodín", models.TicketFilter{Terms: []string{"%"}}, []string{"Descuento 100% aplicado"}},
		{"creado desde (inclusivo)", models.TicketFilter{CreatedFrom: date(time.March, 1, 10)},
			[]string{"Descuento 100% aplicado", "Descuento 1000 aplicado", "VPN de Globex"}},
		{"creado hasta (inclusivo)", models.TicketFilter{CreatedTo: date(time.January, 12, 10)}, []string{"VPN caída", "Impresora atascada"}},
		{"rango de creación", models.TicketFilter{CreatedFrom: date(time.January, 15, 0), CreatedTo: date(time.February, 3, 23)},
			[]string{"Acceso a Finanzas", "Error 500 facturación", "Sesión caducada"}},
		{"rango sin resultados", models.TicketFilter{CreatedFrom: date(time.April, 1, 0)}, nil},
		{"actualizado desde", models.TicketFilter{UpdatedFrom: date(time.April, 1, 0)}, []string{"Sesión caducada"}},
		{"actualizado hasta", models.TicketFilter{UpdatedTo: date(time.March, 31, 0), OrganizationID: &e.globex.ID}, []string{"VPN de Globex"}},
		{"actualizado en un rango", models.TicketFilter{UpdatedFrom: date(time.January, 1, 0), UpdatedTo: date(time.January, 1, 23), Tags: []string{"sesión"}}, nil},
		{"filtros combinados", models.TicketFilter{
			OrganizationID: &e.acme.ID, Statuses: []models.TicketStatus{models.StatusInProgress}, AssigneeID: id(e.agent),
			Priorities: []models.TicketPriority{models.PriorityUrgent}, Category: "software", Tags: []string{"producción"},
			Terms: []string{"facturas"}, CreatedFrom: date(time.February, 1, 0), CreatedTo: date(time.February, 1, 23),
		}, []string{"Error 500 facturación"}},
		{"combinados sin coincidencia", models.TicketFilter{Statuses: []models.TicketStatus{models.StatusOpen}, AssigneeID: id(e.agent)}, nil},
		{"sin filtros", models.TicketFilter{}, []string{
			"VPN caída", "Impresora atascada", "Acceso a Finanzas", "Error 500 facturación", "Sesión caducada",
			"Órdenes de compra", "Descuento 100% aplicado", "Descuento 1000 aplicado", "VPN de Globex"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := e.titles(t, c.filter); !sameSet(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
			// El total refleja el filtro, no la página.
			f := c.filter
			f.Limit, f.Sort = 1, "id"
			_, total, err := e.tix.List(context.Background(), f)
			if err != nil || total != len(c.want) {
				t.Errorf("total = %d (%v), want %d", total, err, len(c.want))
			}
		})
	}
}

func TestTicketSearchCannotInjectSQL(t *testing.T) {
	e := newTkEnv(t)
	e.dataset(t)
	ctx := context.Background()
	evil := []string{`' OR 1=1 --`, `x'); DROP TABLE tickets; --`, `" OR ""="`, `%' OR '1'='1`}

	for _, s := range evil {
		for name, f := range map[string]models.TicketFilter{
			"texto":     {Terms: []string{s}},
			"categoría": {Category: s},
			"etiqueta":  {Tags: []string{s}},
		} {
			if got := e.titles(t, f); len(got) != 0 {
				t.Errorf("%s %q devolvió %v", name, s, got)
			}
		}
	}
	// Los datos con comillas se guardan y se encuentran tal cual.
	e.add(t, `Título con ' comilla y "dobles"`, func(k *models.Ticket) { k.Description = `x'); DROP TABLE tickets; --` })
	if got := e.titles(t, models.TicketFilter{Terms: []string{`'`}}); len(got) != 1 {
		t.Errorf("la búsqueda de una comilla debe encontrar el ticket: %v", got)
	}

	var n int
	if err := e.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets`).Scan(&n); err != nil || n != 10 {
		t.Fatalf("la tabla tickets debe seguir intacta: n=%d err=%v", n, err)
	}
}

func TestTicketSortFieldsMatchModel(t *testing.T) {
	keys := make([]string, 0, len(ticketSortSQL))
	for k := range ticketSortSQL {
		keys = append(keys, k)
	}
	if !sameSet(keys, models.TicketSortFields) {
		t.Errorf("ticketSortSQL %v y models.TicketSortFields %v difieren", keys, models.TicketSortFields)
	}
}

func TestTicketSortRejectsUnknownFieldsWithoutTouchingTheDatabase(t *testing.T) {
	e := newTkEnv(t)
	e.dataset(t)
	for _, field := range []string{
		"", // vacío usa created_at
		"id; DROP TABLE tickets", "id DESC, (SELECT 1)", "t.id", "ID", "password_hash", "title--", "1", "search_text", "tags",
	} {
		_, _, err := e.tix.List(context.Background(), models.TicketFilter{Sort: field, Limit: 10})
		if field == "" {
			if err != nil {
				t.Errorf("el orden vacío debe usar created_at: %v", err)
			}
			continue
		}
		if err == nil {
			t.Errorf("sort %q debe rechazarse", field)
		}
	}
	var n int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM tickets`).Scan(&n); err != nil || n != 9 {
		t.Fatalf("la tabla debe seguir intacta: n=%d err=%v", n, err)
	}
}

func TestTicketSortOrder(t *testing.T) {
	e := newTkEnv(t)
	e.dataset(t)
	org := e.acme.ID

	cases := []struct {
		sort string
		desc bool
		want []string // prefijo esperado
	}{
		{"id", false, []string{"VPN caída", "Impresora atascada", "Acceso a Finanzas"}},
		{"id", true, []string{"Descuento 1000 aplicado", "Descuento 100% aplicado", "Órdenes de compra"}},
		{"created_at", false, []string{"VPN caída", "Impresora atascada"}},
		{"created_at", true, []string{"Descuento 1000 aplicado", "Descuento 100% aplicado", "Órdenes de compra"}},
		// Alfabético sin distinguir mayúsculas; "Órdenes" va después de las ASCII.
		{"title", false, []string{"Acceso a Finanzas", "Descuento 100% aplicado", "Descuento 1000 aplicado", "Error 500 facturación"}},
		{"title", true, []string{"Órdenes de compra", "VPN caída", "Sesión caducada"}},
		// Por gravedad, no alfabético: low < medium < high < urgent.
		{"priority", false, []string{"Impresora atascada", "Órdenes de compra"}},
		{"priority", true, []string{"Error 500 facturación", "VPN caída"}},
		// Por flujo de trabajo: open < in_progress < on_hold < resolved < closed.
		{"status", false, []string{"VPN caída", "Descuento 100% aplicado", "Descuento 1000 aplicado", "Impresora atascada"}},
		{"status", true, []string{"Órdenes de compra", "Sesión caducada", "Acceso a Finanzas"}},
		{"category", false, []string{"Acceso a Finanzas"}}, // "accesos" antes que "compras"
		{"assignee_id", false, []string{"VPN caída"}},      // los sin asignar primero
		{"assignee_id", true, []string{"Sesión caducada", "Error 500 facturación", "Acceso a Finanzas", "Impresora atascada"}},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s desc=%v", c.sort, c.desc), func(t *testing.T) {
			list, _, err := e.tix.List(context.Background(), models.TicketFilter{OrganizationID: &org, Sort: c.sort, Desc: c.desc, Limit: 20})
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range c.want {
				if i >= len(list) || list[i].Title != want {
					got := make([]string, len(list))
					for j, tk := range list {
						got[j] = tk.Title
					}
					t.Fatalf("posición %d: se esperaba %q; orden obtenido: %v", i, want, got)
				}
			}
		})
	}

	for _, field := range models.TicketSortFields {
		for _, desc := range []bool{false, true} {
			list, total, err := e.tix.List(context.Background(), models.TicketFilter{Sort: field, Desc: desc, Limit: 100})
			if err != nil || total != 9 || len(list) != 9 {
				t.Errorf("sort=%s desc=%v: (%d, %d, %v)", field, desc, len(list), total, err)
			}
		}
	}
}

func TestTicketPaginationIsStableWithTies(t *testing.T) {
	e := newTkEnv(t)
	for i := range 12 {
		e.add(t, fmt.Sprintf("Ticket %02d", i), nil) // misma fecha, misma prioridad
	}
	for _, desc := range []bool{false, true} {
		seen := map[int64]bool{}
		var order []int64
		for offset := 0; offset < 12; offset += 5 {
			page, total, err := e.tix.List(context.Background(), models.TicketFilter{Sort: "priority", Desc: desc, Limit: 5, Offset: offset})
			if err != nil || total != 12 {
				t.Fatalf("offset %d: total=%d err=%v", offset, total, err)
			}
			for _, tk := range page {
				if seen[tk.ID] {
					t.Fatalf("desc=%v: el ticket %d aparece en dos páginas", desc, tk.ID)
				}
				seen[tk.ID] = true
				order = append(order, tk.ID)
			}
		}
		if len(seen) != 12 {
			t.Errorf("desc=%v: se vieron %d de 12 tickets", desc, len(seen))
		}
		if sorted := slices.IsSorted(order); sorted == desc {
			t.Errorf("desc=%v: el desempate por id debe seguir el sentido del orden: %v", desc, order)
		}
	}
	page, total, err := e.tix.List(context.Background(), models.TicketFilter{Limit: 5, Offset: 100})
	if err != nil || total != 12 || page == nil || len(page) != 0 {
		t.Errorf("fuera de rango: (%v, %d, %v)", page, total, err)
	}
}

func TestTicketListLoadsTagsForEveryTicket(t *testing.T) {
	e := newTkEnv(t)
	e.dataset(t)
	list, _, err := e.tix.List(context.Background(), models.TicketFilter{Sort: "id", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"VPN caída": {"remoto", "vpn"}, "Impresora atascada": {"impresora"}, "Acceso a Finanzas": {"finanzas", "permisos"},
		"Órdenes de compra": {}, "VPN de Globex": {"vpn"},
	}
	for _, tk := range list {
		if tk.Tags == nil {
			t.Errorf("%s: Tags no debe ser nil", tk.Title)
		}
		if w, ok := want[tk.Title]; ok && !slices.Equal(tk.Tags, w) {
			t.Errorf("%s: etiquetas %v, se esperaban %v", tk.Title, tk.Tags, w)
		}
	}
}

func TestTicketCountByStatus(t *testing.T) {
	e := newTkEnv(t)
	e.dataset(t)
	ctx := context.Background()

	all, err := e.tix.CountByStatus(ctx, models.TicketFilter{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[models.TicketStatus]int{
		models.StatusOpen: 4, models.StatusInProgress: 2, models.StatusOnHold: 1, models.StatusResolved: 1, models.StatusClosed: 1,
	}
	if len(all) != 5 {
		t.Errorf("deben figurar los cinco estados: %v", all)
	}
	for s, n := range want {
		if all[s] != n {
			t.Errorf("%s = %d, se esperaban %d", s, all[s], n)
		}
	}

	acme, err := e.tix.CountByStatus(ctx, models.TicketFilter{OrganizationID: &e.acme.ID})
	if err != nil || acme[models.StatusOpen] != 3 {
		t.Errorf("Acme: %v (%v)", acme, err)
	}
	// El filtro de estado se ignora; el resto se aplica.
	filtered, _ := e.tix.CountByStatus(ctx, models.TicketFilter{
		Statuses: []models.TicketStatus{models.StatusClosed}, Priorities: []models.TicketPriority{models.PriorityLow},
	})
	if filtered[models.StatusInProgress] != 1 || filtered[models.StatusClosed] != 1 || filtered[models.StatusOpen] != 0 {
		t.Errorf("con prioridad baja: %v", filtered)
	}
	none, _ := e.tix.CountByStatus(ctx, models.TicketFilter{Terms: []string{"no-existe"}})
	for s, n := range none {
		if n != 0 {
			t.Errorf("%s = %d sin coincidencias", s, n)
		}
	}
	if len(none) != 5 {
		t.Errorf("sin coincidencias siguen figurando los cinco estados: %v", none)
	}
}

func TestTicketUpdateIsPartial(t *testing.T) {
	e := newTkEnv(t)
	ctx := context.Background()
	tk := e.add(t, "Original", func(k *models.Ticket) { k.Category, k.Tags = "Red", []string{"a", "b"} })
	later := day(time.May, 5)

	title, prio := "Nuevo título", models.PriorityUrgent
	if err := e.tix.Update(ctx, tk.ID, models.TicketPatch{Title: &title, Priority: &prio}, later); err != nil {
		t.Fatal(err)
	}
	got, _ := e.tix.FindByID(ctx, tk.ID)
	if got.Title != title || got.Priority != prio || got.Description != tk.Description || got.Category != "Red" ||
		!slices.Equal(got.Tags, []string{"a", "b"}) {
		t.Errorf("solo debían cambiar título y prioridad: %+v", got)
	}
	if !got.UpdatedAt.Equal(later) || !got.CreatedAt.Equal(day(time.January, 1)) {
		t.Errorf("UpdatedAt=%v CreatedAt=%v", got.UpdatedAt, got.CreatedAt)
	}

	tags := []string{"z"}
	if err := e.tix.Update(ctx, tk.ID, models.TicketPatch{Tags: &tags}, later); err != nil {
		t.Fatal(err)
	}
	if got, _ = e.tix.FindByID(ctx, tk.ID); !slices.Equal(got.Tags, []string{"z"}) {
		t.Errorf("las etiquetas deben reemplazarse: %v", got.Tags)
	}
	empty := []string{}
	_ = e.tix.Update(ctx, tk.ID, models.TicketPatch{Tags: &empty}, later)
	if got, _ = e.tix.FindByID(ctx, tk.ID); len(got.Tags) != 0 {
		t.Errorf("una lista vacía debe borrar las etiquetas: %v", got.Tags)
	}

	if err := e.tix.Update(ctx, 9999, models.TicketPatch{Title: &title}, later); !errors.Is(err, ErrNotFound) {
		t.Errorf("ticket inexistente: got %v", err)
	}
}

func TestTicketUpdateKeepsSearchIndexInSync(t *testing.T) {
	e := newTkEnv(t)
	ctx := context.Background()
	tk := e.add(t, "Servidor caído", func(k *models.Ticket) { k.Description = "El servidor de correo no responde" })
	search := func(term string) int {
		list, _, _ := e.tix.List(ctx, models.TicketFilter{Terms: []string{term}, Limit: 10})
		return len(list)
	}
	if search("servidor") != 1 || search("correo") != 1 {
		t.Fatal("el ticket debe encontrarse antes de editarlo")
	}

	title := "Router averiado"
	_ = e.tix.Update(ctx, tk.ID, models.TicketPatch{Title: &title}, day(time.June, 1))
	if search("router") != 1 || search("caído") != 0 || search("correo") != 1 {
		t.Error("al cambiar el título deben buscarse el nuevo y la descripción antigua")
	}
	desc := "Cable ÓPTICO cortado"
	_ = e.tix.Update(ctx, tk.ID, models.TicketPatch{Description: &desc}, day(time.June, 1))
	if search("óptico") != 1 || search("correo") != 0 || search("router") != 1 {
		t.Error("al cambiar la descripción deben buscarse la nueva y el título actual")
	}
}

func TestTicketConcurrentUpdatesOfDifferentFieldsDoNotOverwriteEachOther(t *testing.T) {
	e := newTkEnv(t)
	ctx := context.Background()
	tk := e.add(t, "Original", nil)

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%2 == 0 {
				title := "Título final"
				_ = e.tix.Update(ctx, tk.ID, models.TicketPatch{Title: &title}, day(time.June, 1))
			} else {
				desc := "Descripción final"
				_ = e.tix.Update(ctx, tk.ID, models.TicketPatch{Description: &desc}, day(time.June, 1))
			}
		}()
	}
	wg.Wait()
	got, _ := e.tix.FindByID(ctx, tk.ID)
	if got.Title != "Título final" || got.Description != "Descripción final" {
		t.Errorf("se perdió una actualización: %q / %q", got.Title, got.Description)
	}
}

func TestTicketSetStatusAndAssignee(t *testing.T) {
	e := newTkEnv(t)
	ctx := context.Background()
	tk := e.add(t, "T", nil)
	later := day(time.April, 4)

	if err := e.tix.SetStatus(ctx, tk.ID, models.StatusResolved, later); err != nil {
		t.Fatal(err)
	}
	got, _ := e.tix.FindByID(ctx, tk.ID)
	if got.Status != models.StatusResolved || !got.UpdatedAt.Equal(later) {
		t.Errorf("estado: %+v", got)
	}
	if err := e.tix.SetStatus(ctx, tk.ID, "done", later); err == nil {
		t.Error("un estado inválido debe rechazarse")
	}

	if err := e.tix.SetAssignee(ctx, tk.ID, &e.agent.ID, later.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = e.tix.FindByID(ctx, tk.ID)
	if got.AssigneeID == nil || *got.AssigneeID != e.agent.ID || got.AssigneeName == "" || !got.UpdatedAt.Equal(later.Add(time.Hour)) {
		t.Errorf("asignación: %+v", got)
	}
	if err := e.tix.SetAssignee(ctx, tk.ID, nil, later); err != nil {
		t.Fatal(err)
	}
	if got, _ = e.tix.FindByID(ctx, tk.ID); got.AssigneeID != nil || got.AssigneeName != "" {
		t.Errorf("desasignación: %+v", got)
	}
	missing := int64(9999)
	if err := e.tix.SetAssignee(ctx, tk.ID, &missing, later); err == nil {
		t.Error("un agente inexistente debe rechazarse")
	}

	for name, err := range map[string]error{
		"SetStatus":   e.tix.SetStatus(ctx, 9999, models.StatusOpen, later),
		"SetAssignee": e.tix.SetAssignee(ctx, 9999, nil, later),
		"Delete":      e.tix.Delete(ctx, 9999),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s con ticket inexistente: got %v", name, err)
		}
	}
}

func TestTicketDeleteRemovesTags(t *testing.T) {
	e := newTkEnv(t)
	ctx := context.Background()
	tk := e.add(t, "Con etiquetas", func(k *models.Ticket) { k.Tags = []string{"a", "b"} })
	other := e.add(t, "Otro", func(k *models.Ticket) { k.Tags = []string{"a"} })

	if err := e.tix.Delete(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tix.FindByID(ctx, tk.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("el ticket sigue existiendo: %v", err)
	}
	var n int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM ticket_tags`).Scan(&n)
	if n != 1 {
		t.Errorf("deben quedar solo las etiquetas del otro ticket: %d", n)
	}
	if _, err := e.tix.FindByID(ctx, other.ID); err != nil {
		t.Errorf("el otro ticket no debe verse afectado: %v", err)
	}
}

func TestUserListAssignable(t *testing.T) {
	e := newTkEnv(t)
	ctx := context.Background()
	admin := createMember(t, e.users, "admin@acme.test", models.RoleOrgAdmin, e.acme.ID)
	inactive := createMember(t, e.users, "baja@acme.test", models.RoleAgent, e.acme.ID)
	createMember(t, e.users, "agent@globex.test", models.RoleAgent, e.globex.ID)
	if err := e.users.SetActive(ctx, inactive.ID, false); err != nil {
		t.Fatal(err)
	}

	list, err := e.users.ListAssignable(ctx, e.acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	var emails []string
	for _, u := range list {
		emails = append(emails, u.Email)
	}
	if !slices.Equal(emails, []string{"admin@acme.test", "agent@acme.test"}) {
		t.Errorf("asignables de Acme: %v (admin id %d)", emails, admin.ID)
	}
	if empty, err := e.users.ListAssignable(ctx, 9999); err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("organización sin agentes: (%v, %v)", empty, err)
	}
}

func TestTicketCountByAssigneeAndStatus(t *testing.T) {
	e := newTkEnv(t)
	e.dataset(t)
	ctx := context.Background()

	type key struct {
		agent  int64 // 0 = sin agente
		status models.TicketStatus
	}
	counts := func(f models.TicketFilter) map[key]int {
		t.Helper()
		rows, err := e.tix.CountByAssigneeAndStatus(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		out := map[key]int{}
		for _, r := range rows {
			k := key{status: r.Status}
			if r.AssigneeID != nil {
				k.agent = *r.AssigneeID
				if r.AssigneeName != "Usuario agent@acme.test" {
					t.Errorf("nombre del agente: %q", r.AssigneeName)
				}
			} else if r.AssigneeName != "" {
				t.Errorf("sin agente el nombre debe estar vacío: %q", r.AssigneeName)
			}
			if _, dup := out[k]; dup {
				t.Errorf("grupo repetido: %+v", k)
			}
			out[k] = r.Count
		}
		return out
	}
	ag := e.agent.ID

	acme := counts(models.TicketFilter{OrganizationID: &e.acme.ID})
	want := map[key]int{
		{ag, models.StatusInProgress}: 2, {ag, models.StatusOnHold}: 1, {ag, models.StatusResolved}: 1,
		{0, models.StatusOpen}: 3, {0, models.StatusClosed}: 1,
	}
	if len(acme) != len(want) {
		t.Errorf("Acme: %v", acme)
	}
	for k, n := range want {
		if acme[k] != n {
			t.Errorf("Acme %+v = %d, se esperaban %d", k, acme[k], n)
		}
	}

	if all := counts(models.TicketFilter{}); all[key{0, models.StatusOpen}] != 4 {
		t.Errorf("sin filtro de organización se suman las de todas: %v", all)
	}

	from, to := day(time.February, 1), day(time.February, 28)
	feb := counts(models.TicketFilter{OrganizationID: &e.acme.ID, CreatedFrom: &from, CreatedTo: &to})
	if len(feb) != 3 || feb[key{ag, models.StatusInProgress}] != 1 || feb[key{ag, models.StatusResolved}] != 1 || feb[key{0, models.StatusClosed}] != 1 {
		t.Errorf("febrero: %v", feb)
	}

	// El ámbito de un cliente solo cuenta lo que creó él.
	mine := counts(models.TicketFilter{CreatorID: &e.cust.ID})
	if mine[key{ag, models.StatusOnHold}] != 0 || mine[key{ag, models.StatusInProgress}] != 2 {
		t.Errorf("tickets del cliente: %v", mine)
	}

	if empty := counts(models.TicketFilter{Terms: []string{"no-existe"}}); len(empty) != 0 {
		t.Errorf("sin coincidencias: %v", empty)
	}
	// Otros filtros del listado también se aplican.
	if urgent := counts(models.TicketFilter{Priorities: []models.TicketPriority{models.PriorityUrgent}, OrganizationID: &e.acme.ID}); len(urgent) != 1 || urgent[key{ag, models.StatusInProgress}] != 1 {
		t.Errorf("solo urgentes: %v", urgent)
	}
}
