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

// tkWorld amplía el escenario de organizaciones con un segundo cliente de
// Acme y un cliente de Globex.
type tkWorld struct {
	*world
	acmeCustomer2, globexCustomer *models.User
}

func newTkWorld(t *testing.T) *tkWorld {
	t.Helper()
	w := &tkWorld{world: newWorld(t)}
	ctx := context.Background()
	mk := func(email string, org *models.Organization) *models.User {
		u, err := w.svc.CreateUser(ctx, CreateUserInput{
			Email: email, Name: "Cliente " + email, Password: pw, Role: models.RoleCustomer, OrganizationID: &org.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	w.acmeCustomer2 = mk("customer2@acme.test", w.acme)
	w.globexCustomer = mk("customer@globex.test", w.globex)
	return w
}

func (w *tkWorld) create(t *testing.T, actor *models.User, title string) *models.Ticket {
	t.Helper()
	in := CreateTicketInput{Title: title, Description: "Descripción de " + title}
	if actor.IsGlobalAdmin() {
		in.OrganizationID = &w.acme.ID
	}
	tk, err := w.tickets.Create(context.Background(), actor, in)
	if err != nil {
		t.Fatalf("crear %q como %s: %v", title, actor.Email, err)
	}
	return tk
}

func (w *tkWorld) mustAssign(t *testing.T, actor *models.User, id int64, assignee *models.User) {
	t.Helper()
	if _, err := w.tickets.Assign(context.Background(), actor, id, assignee.ID); err != nil {
		t.Fatal(err)
	}
}

func isErr(err, want error) bool {
	if want == nil {
		return err == nil
	}
	return errors.Is(err, want)
}

// ---------- Crear ----------

func TestCreateTicketSetsCreatorOrganizationAndDefaults(t *testing.T) {
	w := newTkWorld(t)
	for name, actor := range map[string]*models.User{
		"cliente": w.acmeCustomer, "agente": w.acmeAgent, "administrador de organización": w.acmeAdmin,
	} {
		tk, err := w.tickets.Create(context.Background(), actor, CreateTicketInput{Title: "  Sin VPN  ", Description: "\n  No conecta  \n"})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if tk.ID == 0 || tk.Title != "Sin VPN" || tk.Description != "No conecta" || tk.Priority != models.PriorityMedium ||
			tk.Status != models.StatusOpen || tk.Category != DefaultCategory || tk.AssigneeID != nil ||
			tk.CreatorID != actor.ID || tk.OrganizationID != w.acme.ID || tk.OrganizationName != "Acme" ||
			len(tk.Tags) != 0 || tk.Tags == nil ||
			!tk.CreatedAt.Equal(w.clock.Now()) || !tk.UpdatedAt.Equal(w.clock.Now()) {
			t.Errorf("%s: ticket inesperado: %+v", name, tk)
		}
	}
}

func TestCreateTicketNormalizesFields(t *testing.T) {
	w := newTkWorld(t)
	tk, err := w.tickets.Create(context.Background(), w.acmeCustomer, CreateTicketInput{
		Title: "T", Description: "D", Priority: models.PriorityUrgent, Category: "  Facturación ",
		Tags: []string{" VPN ", "vpn", "Remoto", "producción", "a.b_c-d"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if tk.Priority != models.PriorityUrgent || tk.Category != "Facturación" ||
		!slices.Equal(tk.Tags, []string{"a.b_c-d", "producción", "remoto", "vpn"}) {
		t.Errorf("ticket: %+v", tk)
	}
}

func TestCreateTicketOrganizationRules(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	in := func(org *int64) CreateTicketInput {
		return CreateTicketInput{Title: "T", Description: "D", OrganizationID: org}
	}
	missing := int64(9999)

	cases := []struct {
		name  string
		actor *models.User
		org   *int64
		want  error
	}{
		{"global con organización", w.global, &w.globex.ID, nil},
		{"global sin organización", w.global, nil, &ValidationError{}},
		{"global con organización inexistente", w.global, &missing, ErrNotFound},
		{"miembro en su organización indicada", w.acmeAgent, &w.acme.ID, nil},
		{"miembro en otra organización", w.acmeAgent, &w.globex.ID, ErrNotFound},
		{"cliente en otra organización", w.acmeCustomer, &w.globex.ID, ErrNotFound},
		{"usuario sin organización", w.selfAdded, nil, ErrOrganizationRequired},
		{"sin actor", nil, nil, ErrForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tk, err := w.tickets.Create(ctx, c.actor, in(c.org))
			var ve *ValidationError
			switch {
			case c.want == nil:
				if err != nil {
					t.Fatal(err)
				}
				if c.org != nil && tk.OrganizationID != *c.org {
					t.Errorf("organización %d, se esperaba %d", tk.OrganizationID, *c.org)
				}
			case errors.As(c.want, &ve):
				if fieldsOf(t, err)["organization_id"] == "" {
					t.Errorf("se esperaba un error en organization_id: %v", err)
				}
			case !errors.Is(err, c.want):
				t.Errorf("got %v, want %v", err, c.want)
			}
		})
	}

	if _, err := w.orgs.Deactivate(ctx, w.global, w.acme.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.tickets.Create(ctx, w.global, in(&w.acme.ID)); !errors.Is(err, ErrOrganizationInactive) {
		t.Errorf("organización desactivada: got %v", err)
	}
}

func TestCreateTicketValidation(t *testing.T) {
	w := newTkWorld(t)
	base := CreateTicketInput{Title: "Título", Description: "Descripción"}
	with := func(f func(*CreateTicketInput)) CreateTicketInput {
		in := base
		f(&in)
		return in
	}
	cases := []struct {
		name  string
		in    CreateTicketInput
		field string
	}{
		{"título vacío", with(func(i *CreateTicketInput) { i.Title = "   " }), "title"},
		{"título largo", with(func(i *CreateTicketInput) { i.Title = strings.Repeat("a", 201) }), "title"},
		{"título con salto de línea", with(func(i *CreateTicketInput) { i.Title = "a\nb" }), "title"},
		{"descripción vacía", with(func(i *CreateTicketInput) { i.Description = "" }), "description"},
		{"descripción larga", with(func(i *CreateTicketInput) { i.Description = strings.Repeat("a", 5001) }), "description"},
		{"descripción con carácter de control", with(func(i *CreateTicketInput) { i.Description = "a\x00b" }), "description"},
		{"prioridad inválida", with(func(i *CreateTicketInput) { i.Priority = "critical" }), "priority"},
		{"categoría larga", with(func(i *CreateTicketInput) { i.Category = strings.Repeat("a", 51) }), "category"},
		{"categoría con salto de línea", with(func(i *CreateTicketInput) { i.Category = "a\nb" }), "category"},
		{"etiqueta con espacio", with(func(i *CreateTicketInput) { i.Tags = []string{"dos palabras"} }), "tags"},
		{"etiqueta con símbolo", with(func(i *CreateTicketInput) { i.Tags = []string{"a;b"} }), "tags"},
		{"etiqueta vacía", with(func(i *CreateTicketInput) { i.Tags = []string{" "} }), "tags"},
		{"etiqueta larga", with(func(i *CreateTicketInput) { i.Tags = []string{strings.Repeat("a", 31)} }), "tags"},
		{"demasiadas etiquetas", with(func(i *CreateTicketInput) {
			for n := range 11 {
				i.Tags = append(i.Tags, fmt.Sprint("t", n))
			}
		}), "tags"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := w.tickets.Create(context.Background(), w.acmeCustomer, c.in)
			if fieldsOf(t, err)[c.field] == "" {
				t.Errorf("se esperaba un error en %s: %v", c.field, err)
			}
		})
	}

	// Los límites exactos son válidos, y duplicados no cuentan para el máximo.
	ok := CreateTicketInput{
		Title: strings.Repeat("ñ", 200), Description: strings.Repeat("d", 5000), Category: strings.Repeat("c", 50),
		Tags: []string{strings.Repeat("e", 30), "a", "A", "b", "c", "d", "e", "f", "g", "h", "i"},
	}
	if tk, err := w.tickets.Create(context.Background(), w.acmeCustomer, ok); err != nil || len(tk.Tags) != 10 {
		t.Errorf("límites exactos: (%v, %v)", tk, err)
	}
	if _, total, _ := w.tickets.tickets.List(context.Background(), models.TicketFilter{Limit: 1, Sort: "id"}); total != 1 {
		t.Errorf("las peticiones inválidas no deben crear tickets: total %d", total)
	}
}

// ---------- Visibilidad ----------

func TestGetTicketVisibilityMatrix(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	tk := w.create(t, w.acmeCustomer, "Ticket del cliente 1")

	cases := []struct {
		name  string
		actor *models.User
		want  error
	}{
		{"administrador global", w.global, nil},
		{"administrador de su organización", w.acmeAdmin, nil},
		{"agente de su organización", w.acmeAgent, nil},
		{"el cliente que lo creó", w.acmeCustomer, nil},
		{"otro cliente de la misma organización", w.acmeCustomer2, ErrNotFound},
		{"administrador de otra organización", w.globexAdmin, ErrNotFound},
		{"agente de otra organización", w.globexAgent, ErrNotFound},
		{"cliente de otra organización", w.globexCustomer, ErrNotFound},
		{"usuario sin organización", w.selfAdded, ErrNotFound},
		{"sin actor", nil, ErrForbidden},
	}
	for _, c := range cases {
		got, err := w.tickets.Get(ctx, c.actor, tk.ID)
		if !isErr(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
		if c.want == nil && got.ID != tk.ID {
			t.Errorf("%s: ticket %+v", c.name, got)
		}
	}
	if _, err := w.tickets.Get(ctx, w.global, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("ticket inexistente: got %v", err)
	}
}

func TestListTicketsScopeByRole(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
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
		{"global ve todo", w.global, TicketQuery{}, []string{"Acme cliente 1", "Acme cliente 2", "Acme agente", "Globex cliente"}, nil},
		{"global filtra por organización", w.global, TicketQuery{OrganizationID: &w.globex.ID}, []string{"Globex cliente"}, nil},
		{"administrador ve su organización", w.acmeAdmin, TicketQuery{}, []string{"Acme cliente 1", "Acme cliente 2", "Acme agente"}, nil},
		{"agente ve su organización", w.acmeAgent, TicketQuery{}, []string{"Acme cliente 1", "Acme cliente 2", "Acme agente"}, nil},
		{"agente de Globex", w.globexAgent, TicketQuery{}, []string{"Globex cliente"}, nil},
		{"cliente ve solo los suyos", w.acmeCustomer, TicketQuery{}, []string{"Acme cliente 1"}, nil},
		{"otro cliente ve solo los suyos", w.acmeCustomer2, TicketQuery{}, []string{"Acme cliente 2"}, nil},
		{"administrador de otra organización con un texto sin coincidencias", w.globexAdmin, TicketQuery{Q: "agente"}, nil, nil},
		{"usuario sin organización no ve nada", w.selfAdded, TicketQuery{}, nil, nil},
		{"miembro con su propia organización", w.acmeAgent, TicketQuery{OrganizationID: &w.acme.ID}, []string{"Acme cliente 1", "Acme cliente 2", "Acme agente"}, nil},
		{"miembro con otra organización", w.acmeAgent, TicketQuery{OrganizationID: &w.globex.ID}, nil, ErrNotFound},
		{"cliente con otra organización", w.acmeCustomer, TicketQuery{OrganizationID: &w.globex.ID}, nil, ErrNotFound},
		{"sin actor", nil, TicketQuery{}, nil, ErrForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			page, err := w.tickets.List(ctx, c.actor, c.q)
			if !isErr(err, c.err) {
				t.Fatalf("err = %v, want %v", err, c.err)
			}
			if c.err != nil {
				return
			}
			var got []string
			for _, tk := range page.Items {
				got = append(got, tk.Title)
			}
			if !sameStrings(got, c.want) || page.Total != len(c.want) {
				t.Errorf("got %v (total %d), want %v", got, page.Total, c.want)
			}
		})
	}

	// Los filtros nunca amplían el ámbito: un cliente no ve tickets ajenos
	// aunque los busque por su texto, su agente o su etiqueta.
	page, _ := w.tickets.List(ctx, w.acmeCustomer, TicketQuery{Q: "cliente 2"})
	if page.Total != 0 {
		t.Errorf("el cliente encontró un ticket ajeno por texto: %v", page.Items)
	}
}

func sameStrings(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func TestListTicketsFiltersAndSorting(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	mk := func(title, desc string, prio models.TicketPriority, cat string, tags ...string) *models.Ticket {
		w.clock.Advance(time.Hour)
		tk, err := w.tickets.Create(ctx, w.acmeCustomer, CreateTicketInput{Title: title, Description: desc, Priority: prio, Category: cat, Tags: tags})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	mk("Alfa", "El ÁRBOL de decisiones", models.PriorityLow, "Red", "vpn")
	b := mk("Beta", "Servidor de correo", models.PriorityHigh, "Software", "correo", "vpn")
	c := mk("Gamma", "Impresora", models.PriorityUrgent, "red")
	w.mustAssign(t, w.acmeAgent, b.ID, w.acmeAgent)
	if _, err := w.tickets.ChangeStatus(ctx, w.acmeAgent, c.ID, models.StatusResolved); err != nil {
		t.Fatal(err)
	}

	titles := func(q TicketQuery) []string {
		page, err := w.tickets.List(ctx, w.acmeAdmin, q)
		if err != nil {
			t.Fatalf("List(%+v): %v", q, err)
		}
		out := make([]string, len(page.Items))
		for i, tk := range page.Items {
			out[i] = tk.Title
		}
		return out
	}

	// Búsqueda de texto: sin distinguir mayúsculas, incluidas las no ASCII, y todas las palabras.
	for _, q := range []string{"árbol", "ÁRBOL", "Árbol decisiones", "ALFA"} {
		if got := titles(TicketQuery{Q: q}); !slices.Equal(got, []string{"Alfa"}) {
			t.Errorf("q=%q: %v", q, got)
		}
	}
	if got := titles(TicketQuery{Q: "  servidor   correo "}); !slices.Equal(got, []string{"Beta"}) {
		t.Errorf("varias palabras con espacios: %v", got)
	}
	if got := titles(TicketQuery{Q: "servidor impresora"}); len(got) != 0 {
		t.Errorf("todas las palabras deben aparecer en el mismo ticket: %v", got)
	}

	// Filtros.
	if got := titles(TicketQuery{Category: "RED"}); !sameStrings(got, []string{"Alfa", "Gamma"}) {
		t.Errorf("categoría sin distinguir mayúsculas: %v", got)
	}
	if got := titles(TicketQuery{Tags: []string{"VPN", "correo"}}); !slices.Equal(got, []string{"Beta"}) {
		t.Errorf("etiquetas (se normalizan y deben estar todas): %v", got)
	}
	if got := titles(TicketQuery{Statuses: []models.TicketStatus{models.StatusResolved, models.StatusOpen}, Priorities: []models.TicketPriority{models.PriorityUrgent}}); !slices.Equal(got, []string{"Gamma"}) {
		t.Errorf("estado y prioridad: %v", got)
	}
	if got := titles(TicketQuery{AssigneeID: &w.acmeAgent.ID}); !slices.Equal(got, []string{"Beta"}) {
		t.Errorf("agente: %v", got)
	}
	if got := titles(TicketQuery{Unassigned: true}); !sameStrings(got, []string{"Alfa", "Gamma"}) {
		t.Errorf("sin asignar: %v", got)
	}
	from, to := b.CreatedAt, b.CreatedAt
	if got := titles(TicketQuery{CreatedFrom: &from, CreatedTo: &to}); !slices.Equal(got, []string{"Beta"}) {
		t.Errorf("rango de fechas: %v", got)
	}

	// Orden.
	order := map[string]struct {
		q    TicketQuery
		want []string
	}{
		"por defecto: creación descendente": {TicketQuery{}, []string{"Gamma", "Beta", "Alfa"}},
		"sort sin dir es ascendente":        {TicketQuery{Sort: "title"}, []string{"Alfa", "Beta", "Gamma"}},
		"sort y dir=desc":                   {TicketQuery{Sort: "title", Dir: "DESC"}, []string{"Gamma", "Beta", "Alfa"}},
		"solo dir=asc":                      {TicketQuery{Dir: "asc"}, []string{"Alfa", "Beta", "Gamma"}},
		"prioridad por gravedad":            {TicketQuery{Sort: "priority", Dir: "desc"}, []string{"Gamma", "Beta", "Alfa"}},
		"estado por flujo":                  {TicketQuery{Sort: "status", Dir: "desc"}, []string{"Gamma", "Beta", "Alfa"}},
		"categoría":                         {TicketQuery{Sort: "category"}, []string{"Alfa", "Gamma", "Beta"}},
	}
	for name, c := range order {
		if got := titles(c.q); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
}

func TestListTicketsRejectsInvalidQueries(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	now := w.clock.Now()
	before := now.Add(-time.Hour)
	id := int64(1)

	cases := []struct {
		name  string
		q     TicketQuery
		field string
	}{
		{"estado inválido", TicketQuery{Statuses: []models.TicketStatus{"done"}}, "status"},
		{"prioridad inválida", TicketQuery{Priorities: []models.TicketPriority{"critical"}}, "priority"},
		{"campo de orden inválido", TicketQuery{Sort: "password_hash"}, "sort"},
		{"inyección en sort", TicketQuery{Sort: "id; DROP TABLE tickets"}, "sort"},
		{"dir inválido", TicketQuery{Dir: "sideways"}, "dir"},
		{"fechas invertidas", TicketQuery{CreatedFrom: &now, CreatedTo: &before}, "created_from"},
		{"fechas de actualización invertidas", TicketQuery{UpdatedFrom: &now, UpdatedTo: &before}, "updated_from"},
		{"etiqueta inválida", TicketQuery{Tags: []string{"a b"}}, "tag"},
		{"categoría demasiado larga", TicketQuery{Category: strings.Repeat("a", 51)}, "category"},
		{"búsqueda demasiado larga", TicketQuery{Q: strings.Repeat("a ", 101)}, "q"},
		{"demasiadas palabras", TicketQuery{Q: "a b c d e f g h i j k"}, "q"},
		{"palabra demasiado larga", TicketQuery{Q: strings.Repeat("a", 101)}, "q"},
		{"agente y sin asignar a la vez", TicketQuery{AssigneeID: &id, Unassigned: true}, "assignee_id"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := w.tickets.List(ctx, w.acmeAdmin, c.q); fieldsOf(t, err)[c.field] == "" {
				t.Errorf("List: se esperaba un error en %s: %v", c.field, err)
			}
		})
	}
	for _, c := range cases {
		if c.field == "status" || c.field == "sort" || c.field == "dir" {
			continue
		}
		if _, err := w.tickets.Stats(ctx, w.acmeAdmin, c.q); fieldsOf(t, err)[c.field] == "" {
			t.Errorf("Stats %s: se esperaba un error en %s: %v", c.name, c.field, err)
		}
	}
}

func TestListTicketsPagination(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	for i := range 7 {
		w.clock.Advance(time.Minute)
		w.create(t, w.acmeAgent, fmt.Sprintf("T%d", i))
	}
	page, err := w.tickets.List(ctx, w.acmeAdmin, TicketQuery{Limit: 3, Offset: 3, Sort: "id"})
	if err != nil || page.Total != 7 || len(page.Items) != 3 || page.Limit != 3 || page.Offset != 3 || page.Items[0].Title != "T3" {
		t.Fatalf("página: (%+v, %v)", page, err)
	}
	if page, _ = w.tickets.List(ctx, w.acmeAdmin, TicketQuery{}); page.Limit != 50 || page.Offset != 0 {
		t.Errorf("valores por defecto: limit=%d offset=%d", page.Limit, page.Offset)
	}
	if page, _ = w.tickets.List(ctx, w.acmeAdmin, TicketQuery{Limit: 100000, Offset: -4}); page.Limit != 200 || page.Offset != 0 {
		t.Errorf("límites: limit=%d offset=%d", page.Limit, page.Offset)
	}
}

// ---------- Estadísticas ----------

func TestTicketStats(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	a := w.create(t, w.acmeCustomer, "A")
	b := w.create(t, w.acmeCustomer, "B")
	w.create(t, w.acmeCustomer2, "C")
	w.create(t, w.globexCustomer, "D")
	_, _ = w.tickets.ChangeStatus(ctx, w.acmeAgent, a.ID, models.StatusInProgress)
	_, _ = w.tickets.ChangeStatus(ctx, w.acmeAgent, b.ID, models.StatusClosed)

	stats, err := w.tickets.Stats(ctx, w.acmeAgent, TicketQuery{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[models.TicketStatus]int{models.StatusOpen: 1, models.StatusInProgress: 1, models.StatusClosed: 1}
	if stats.Total != 3 || len(stats.ByStatus) != 5 {
		t.Fatalf("stats: %+v", stats)
	}
	for _, s := range models.TicketStatuses {
		if stats.ByStatus[s] != want[s] {
			t.Errorf("%s = %d, se esperaban %d", s, stats.ByStatus[s], want[s])
		}
	}

	if all, _ := w.tickets.Stats(ctx, w.global, TicketQuery{}); all.Total != 4 {
		t.Errorf("el administrador global cuenta todo: %+v", all)
	}
	if mine, _ := w.tickets.Stats(ctx, w.acmeCustomer, TicketQuery{}); mine.Total != 2 {
		t.Errorf("el cliente cuenta solo los suyos: %+v", mine)
	}
	if none, _ := w.tickets.Stats(ctx, w.selfAdded, TicketQuery{}); none.Total != 0 || len(none.ByStatus) != 5 {
		t.Errorf("sin tickets: %+v", none)
	}
	// El estado se ignora y los demás filtros se aplican.
	filtered, _ := w.tickets.Stats(ctx, w.acmeAgent, TicketQuery{Statuses: []models.TicketStatus{models.StatusClosed}, Q: "a"})
	if filtered.Total != 1 || filtered.ByStatus[models.StatusInProgress] != 1 {
		t.Errorf("con filtro: %+v", filtered)
	}
	if _, err := w.tickets.Stats(ctx, w.acmeAgent, TicketQuery{OrganizationID: &w.globex.ID}); !errors.Is(err, ErrNotFound) {
		t.Errorf("otra organización: got %v", err)
	}
	if _, err := w.tickets.Stats(ctx, nil, TicketQuery{}); !errors.Is(err, ErrForbidden) {
		t.Errorf("sin actor: got %v", err)
	}
}

// ---------- Actualizar ----------

func TestUpdateTicketPermissions(t *testing.T) {
	cases := []struct {
		name  string
		actor func(*tkWorld) *models.User
		want  error
	}{
		{"cliente que lo creó", func(w *tkWorld) *models.User { return w.acmeCustomer }, nil},
		{"agente", func(w *tkWorld) *models.User { return w.acmeAgent }, nil},
		{"administrador de organización", func(w *tkWorld) *models.User { return w.acmeAdmin }, nil},
		{"administrador global", func(w *tkWorld) *models.User { return w.global }, nil},
		{"otro cliente", func(w *tkWorld) *models.User { return w.acmeCustomer2 }, ErrNotFound},
		{"agente de otra organización", func(w *tkWorld) *models.User { return w.globexAgent }, ErrNotFound},
		{"administrador de otra organización", func(w *tkWorld) *models.User { return w.globexAdmin }, ErrNotFound},
		{"sin actor", func(w *tkWorld) *models.User { return nil }, ErrForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newTkWorld(t)
			tk := w.create(t, w.acmeCustomer, "Original")
			title := "Modificado"
			got, err := w.tickets.Update(context.Background(), c.actor(w), tk.ID, UpdateTicketInput{Title: &title})
			if !isErr(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			after, _ := w.tickets.Get(context.Background(), w.global, tk.ID)
			if c.want == nil && (got.Title != title || after.Title != title) {
				t.Errorf("no se aplicó el cambio: %+v", got)
			}
			if c.want != nil && after.Title != "Original" {
				t.Errorf("un cambio rechazado modificó el ticket: %q", after.Title)
			}
		})
	}
}

func TestUpdateTicketIsPartialAndTouchesUpdatedAt(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	tk, _ := w.tickets.Create(ctx, w.acmeCustomer, CreateTicketInput{
		Title: "T", Description: "D", Category: "Red", Tags: []string{"a", "b"}, Priority: models.PriorityLow,
	})
	w.clock.Advance(2 * time.Hour)

	prio := models.PriorityHigh
	got, err := w.tickets.Update(ctx, w.acmeAgent, tk.ID, UpdateTicketInput{Priority: &prio})
	if err != nil {
		t.Fatal(err)
	}
	if got.Priority != prio || got.Title != "T" || got.Description != "D" || got.Category != "Red" || !slices.Equal(got.Tags, []string{"a", "b"}) {
		t.Errorf("solo debía cambiar la prioridad: %+v", got)
	}
	if !got.UpdatedAt.Equal(w.clock.Now()) || !got.CreatedAt.Equal(tk.CreatedAt) {
		t.Errorf("UpdatedAt=%v CreatedAt=%v", got.UpdatedAt, got.CreatedAt)
	}

	tags := []string{"  Nuevo ", "nuevo", "OTRO"}
	title, desc, cat := " Título 2 ", " Descripción 2 ", " Software "
	got, err = w.tickets.Update(ctx, w.acmeAgent, tk.ID, UpdateTicketInput{Title: &title, Description: &desc, Category: &cat, Tags: &tags})
	if err != nil || got.Title != "Título 2" || got.Description != "Descripción 2" || got.Category != "Software" ||
		!slices.Equal(got.Tags, []string{"nuevo", "otro"}) {
		t.Errorf("(%+v, %v)", got, err)
	}
	none := []string{}
	if got, _ = w.tickets.Update(ctx, w.acmeAgent, tk.ID, UpdateTicketInput{Tags: &none}); len(got.Tags) != 0 {
		t.Errorf("una lista vacía borra las etiquetas: %v", got.Tags)
	}
}

func TestUpdateTicketValidation(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	tk := w.create(t, w.acmeCustomer, "Original")
	empty, long := "  ", strings.Repeat("a", 201)
	badPrio := models.TicketPriority("critical")
	badTags := []string{"a b"}

	cases := map[string]struct {
		in    UpdateTicketInput
		field string
	}{
		"sin cambios":         {UpdateTicketInput{}, "body"},
		"título vacío":        {UpdateTicketInput{Title: &empty}, "title"},
		"título largo":        {UpdateTicketInput{Title: &long}, "title"},
		"descripción vacía":   {UpdateTicketInput{Description: &empty}, "description"},
		"prioridad inválida":  {UpdateTicketInput{Priority: &badPrio}, "priority"},
		"categoría vacía":     {UpdateTicketInput{Category: &empty}, "category"},
		"etiquetas inválidas": {UpdateTicketInput{Tags: &badTags}, "tags"},
	}
	for name, c := range cases {
		if _, err := w.tickets.Update(ctx, w.acmeCustomer, tk.ID, c.in); fieldsOf(t, err)[c.field] == "" {
			t.Errorf("%s: se esperaba un error en %s: %v", name, c.field, err)
		}
	}
	// Un cambio con un campo válido y otro inválido no se aplica a medias.
	title := "Válido"
	if _, err := w.tickets.Update(ctx, w.acmeCustomer, tk.ID, UpdateTicketInput{Title: &title, Priority: &badPrio}); err == nil {
		t.Fatal("se esperaba un error")
	}
	if got, _ := w.tickets.Get(ctx, w.global, tk.ID); got.Title != "Original" {
		t.Errorf("se aplicó un cambio parcial: %q", got.Title)
	}
	if _, err := w.tickets.Update(ctx, w.global, 9999, UpdateTicketInput{Title: &title}); !errors.Is(err, ErrNotFound) {
		t.Errorf("ticket inexistente: got %v", err)
	}
}

// ---------- Estado ----------

func TestChangeTicketStatusByRole(t *testing.T) {
	ctx := context.Background()
	staff := func(w *tkWorld) map[string]*models.User {
		return map[string]*models.User{"agente": w.acmeAgent, "administrador": w.acmeAdmin, "global": w.global}
	}
	t.Run("el personal puede pasar a cualquier estado", func(t *testing.T) {
		w := newTkWorld(t)
		for name, actor := range staff(w) {
			tk := w.create(t, w.acmeCustomer, "T "+name)
			for _, s := range models.TicketStatuses {
				got, err := w.tickets.ChangeStatus(ctx, actor, tk.ID, s)
				if err != nil || got.Status != s {
					t.Errorf("%s → %s: (%v, %v)", name, s, got, err)
				}
			}
		}
	})
	t.Run("el cliente solo abre o cierra sus tickets", func(t *testing.T) {
		w := newTkWorld(t)
		tk := w.create(t, w.acmeCustomer, "T")
		for _, s := range []models.TicketStatus{models.StatusInProgress, models.StatusOnHold, models.StatusResolved} {
			if _, err := w.tickets.ChangeStatus(ctx, w.acmeCustomer, tk.ID, s); !errors.Is(err, ErrForbidden) {
				t.Errorf("→ %s: got %v, want ErrForbidden", s, err)
			}
		}
		if got, _ := w.tickets.Get(ctx, w.acmeCustomer, tk.ID); got.Status != models.StatusOpen {
			t.Errorf("un cambio prohibido modificó el estado: %s", got.Status)
		}
		if got, err := w.tickets.ChangeStatus(ctx, w.acmeCustomer, tk.ID, models.StatusClosed); err != nil || got.Status != models.StatusClosed {
			t.Errorf("cerrar: (%v, %v)", got, err)
		}
		if got, err := w.tickets.ChangeStatus(ctx, w.acmeCustomer, tk.ID, models.StatusOpen); err != nil || got.Status != models.StatusOpen {
			t.Errorf("reabrir: (%v, %v)", got, err)
		}
	})
	t.Run("ámbito y validación", func(t *testing.T) {
		w := newTkWorld(t)
		tk := w.create(t, w.acmeCustomer, "T")
		for name, actor := range map[string]*models.User{"otro cliente": w.acmeCustomer2, "agente ajeno": w.globexAgent} {
			if _, err := w.tickets.ChangeStatus(ctx, actor, tk.ID, models.StatusClosed); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s: got %v, want ErrNotFound", name, err)
			}
		}
		for _, bad := range []models.TicketStatus{"", "done", "OPEN"} {
			if _, err := w.tickets.ChangeStatus(ctx, w.acmeAgent, tk.ID, bad); fieldsOf(t, err)["status"] == "" {
				t.Errorf("estado %q: se esperaba un error de validación: %v", bad, err)
			}
		}
		if _, err := w.tickets.ChangeStatus(ctx, w.acmeAgent, 9999, models.StatusOpen); !errors.Is(err, ErrNotFound) {
			t.Errorf("ticket inexistente: got %v", err)
		}
	})
	t.Run("repetir el estado no toca la fecha de actualización", func(t *testing.T) {
		w := newTkWorld(t)
		tk := w.create(t, w.acmeCustomer, "T")
		w.clock.Advance(time.Hour)
		got, err := w.tickets.ChangeStatus(ctx, w.acmeAgent, tk.ID, models.StatusOpen)
		if err != nil || !got.UpdatedAt.Equal(tk.UpdatedAt) {
			t.Errorf("(%v, %v)", got, err)
		}
		got, _ = w.tickets.ChangeStatus(ctx, w.acmeAgent, tk.ID, models.StatusResolved)
		if !got.UpdatedAt.Equal(w.clock.Now()) {
			t.Errorf("un cambio real debe actualizar UpdatedAt: %v", got.UpdatedAt)
		}
	})
}

// ---------- Asignación ----------

func TestAssignTicketPermissions(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		actor func(*tkWorld) *models.User
		want  error
	}{
		{"agente", func(w *tkWorld) *models.User { return w.acmeAgent }, nil},
		{"administrador de organización", func(w *tkWorld) *models.User { return w.acmeAdmin }, nil},
		{"administrador global", func(w *tkWorld) *models.User { return w.global }, nil},
		{"el cliente dueño del ticket", func(w *tkWorld) *models.User { return w.acmeCustomer }, ErrForbidden},
		{"otro cliente", func(w *tkWorld) *models.User { return w.acmeCustomer2 }, ErrNotFound},
		{"agente de otra organización", func(w *tkWorld) *models.User { return w.globexAgent }, ErrNotFound},
		{"sin actor", func(w *tkWorld) *models.User { return nil }, ErrForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newTkWorld(t)
			tk := w.create(t, w.acmeCustomer, "T")
			got, err := w.tickets.Assign(ctx, c.actor(w), tk.ID, w.acmeAgent.ID)
			if !isErr(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			after, _ := w.tickets.Get(ctx, w.global, tk.ID)
			if c.want == nil && (got.AssigneeID == nil || *got.AssigneeID != w.acmeAgent.ID || got.AssigneeName == "") {
				t.Errorf("no se asignó: %+v", got)
			}
			if c.want != nil && after.AssigneeID != nil {
				t.Error("una asignación rechazada modificó el ticket")
			}
		})
	}
}

func TestAssignTicketOnlyToActiveStaffOfTheTicketOrganization(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	tk := w.create(t, w.acmeCustomer, "T")
	inactive, _ := w.svc.CreateUser(ctx, CreateUserInput{Email: "baja@acme.test", Name: "Baja", Password: pw, Role: models.RoleAgent, OrganizationID: &w.acme.ID})
	_ = w.users.SetActive(ctx, inactive.ID, false)

	for name, id := range map[string]int64{
		"un cliente":                            w.acmeCustomer2.ID,
		"un agente de otra organización":        w.globexAgent.ID,
		"un administrador de otra organización": w.globexAdmin.ID,
		"el administrador global":               w.global.ID,
		"un agente desactivado":                 inactive.ID,
		"un usuario inexistente":                99999,
	} {
		_, err := w.tickets.Assign(ctx, w.acmeAdmin, tk.ID, id)
		if fieldsOf(t, err)["assignee_id"] == "" {
			t.Errorf("%s: se esperaba un error en assignee_id: %v", name, err)
		}
	}
	if got, _ := w.tickets.Get(ctx, w.global, tk.ID); got.AssigneeID != nil {
		t.Error("las asignaciones inválidas no deben aplicarse")
	}
	// El mensaje no distingue "no existe" de "es de otra organización".
	_, e1 := w.tickets.Assign(ctx, w.acmeAdmin, tk.ID, 99999)
	_, e2 := w.tickets.Assign(ctx, w.acmeAdmin, tk.ID, w.globexAgent.ID)
	if fieldsOf(t, e1)["assignee_id"] != fieldsOf(t, e2)["assignee_id"] {
		t.Error("el error revela si un usuario existe en otra organización")
	}

	if got, err := w.tickets.Assign(ctx, w.acmeAgent, tk.ID, w.acmeAdmin.ID); err != nil || *got.AssigneeID != w.acmeAdmin.ID {
		t.Errorf("un administrador de la organización también puede tener tickets: (%v, %v)", got, err)
	}
	// El administrador global asigna en la organización del ticket, no en otra.
	gtk := w.create(t, w.globexCustomer, "G")
	if _, err := w.tickets.Assign(ctx, w.global, gtk.ID, w.acmeAgent.ID); fieldsOf(t, err)["assignee_id"] == "" {
		t.Errorf("el agente de Acme no puede llevar tickets de Globex: %v", err)
	}
	if _, err := w.tickets.Assign(ctx, w.global, gtk.ID, w.globexAgent.ID); err != nil {
		t.Errorf("agente de Globex: %v", err)
	}
}

func TestUnassignTicket(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	tk := w.create(t, w.acmeCustomer, "T")
	w.mustAssign(t, w.acmeAgent, tk.ID, w.acmeAgent)

	if _, err := w.tickets.Unassign(ctx, w.acmeCustomer, tk.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("cliente: got %v", err)
	}
	if _, err := w.tickets.Unassign(ctx, w.globexAgent, tk.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("agente ajeno: got %v", err)
	}
	got, err := w.tickets.Unassign(ctx, w.acmeAgent, tk.ID)
	if err != nil || got.AssigneeID != nil || got.AssigneeName != "" {
		t.Errorf("(%+v, %v)", got, err)
	}
	if _, err := w.tickets.Unassign(ctx, w.acmeAgent, tk.ID); err != nil {
		t.Errorf("quitar el agente de un ticket sin agente es idempotente: %v", err)
	}
	if _, err := w.tickets.Unassign(ctx, w.acmeAgent, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("ticket inexistente: got %v", err)
	}
}

// ---------- Eliminar ----------

func TestDeleteTicketPermissions(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		actor func(*tkWorld) *models.User
		want  error
	}{
		{"administrador de organización", func(w *tkWorld) *models.User { return w.acmeAdmin }, nil},
		{"administrador global", func(w *tkWorld) *models.User { return w.global }, nil},
		{"agente", func(w *tkWorld) *models.User { return w.acmeAgent }, ErrForbidden},
		{"el cliente dueño del ticket", func(w *tkWorld) *models.User { return w.acmeCustomer }, ErrForbidden},
		{"otro cliente", func(w *tkWorld) *models.User { return w.acmeCustomer2 }, ErrNotFound},
		{"administrador de otra organización", func(w *tkWorld) *models.User { return w.globexAdmin }, ErrNotFound},
		{"sin actor", func(w *tkWorld) *models.User { return nil }, ErrForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newTkWorld(t)
			tk, _ := w.tickets.Create(ctx, w.acmeCustomer, CreateTicketInput{Title: "T", Description: "D", Tags: []string{"x"}})
			err := w.tickets.Delete(ctx, c.actor(w), tk.ID)
			if !isErr(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			_, getErr := w.tickets.Get(ctx, w.global, tk.ID)
			if c.want == nil && !errors.Is(getErr, ErrNotFound) {
				t.Errorf("el ticket sigue existiendo: %v", getErr)
			}
			if c.want != nil && getErr != nil {
				t.Errorf("un borrado rechazado eliminó el ticket: %v", getErr)
			}
		})
	}
	w := newTkWorld(t)
	if err := w.tickets.Delete(ctx, w.global, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("ticket inexistente: got %v", err)
	}
	tk := w.create(t, w.acmeCustomer, "T")
	_ = w.tickets.Delete(ctx, w.acmeAdmin, tk.ID)
	if err := w.tickets.Delete(ctx, w.acmeAdmin, tk.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("borrar dos veces: got %v", err)
	}
}

// ---------- Apoyo para el panel y fixtures ----------

func TestAssignableAgents(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	emails := func(us []*models.User) []string {
		out := make([]string, len(us))
		for i, u := range us {
			out[i] = u.Email
		}
		return out
	}
	for name, actor := range map[string]*models.User{"agente": w.acmeAgent, "administrador": w.acmeAdmin, "global": w.global} {
		list, err := w.tickets.AssignableAgents(ctx, actor, w.acme.ID)
		if err != nil || !sameStrings(emails(list), []string{"admin@acme.test", "agent@acme.test"}) {
			t.Errorf("%s: (%v, %v)", name, emails(list), err)
		}
	}
	if _, err := w.tickets.AssignableAgents(ctx, w.acmeCustomer, w.acme.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("cliente: got %v", err)
	}
	if _, err := w.tickets.AssignableAgents(ctx, w.acmeAgent, w.globex.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("otra organización: got %v", err)
	}
	if _, err := w.tickets.AssignableAgents(ctx, nil, w.acme.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("sin actor: got %v", err)
	}
}

func TestImportTicket(t *testing.T) {
	w := newTkWorld(t)
	ctx := context.Background()
	created := time.Date(2025, 2, 3, 10, 20, 0, 0, time.UTC)

	tk, err := w.tickets.ImportTicket(ctx, ImportTicketInput{
		OrganizationID: w.acme.ID, Title: "Importado", Description: "D", Priority: models.PriorityHigh,
		Status: models.StatusResolved, Category: "Red", Tags: []string{"VPN"},
		CreatorEmail: "CUSTOMER@acme.test", AssigneeEmail: "agent@acme.test", CreatedAt: created,
	})
	if err != nil {
		t.Fatal(err)
	}
	if tk.Status != models.StatusResolved || tk.Priority != models.PriorityHigh || tk.CreatorID != w.acmeCustomer.ID ||
		tk.AssigneeID == nil || *tk.AssigneeID != w.acmeAgent.ID || !tk.CreatedAt.Equal(created) || !tk.UpdatedAt.Equal(created) ||
		!slices.Equal(tk.Tags, []string{"vpn"}) {
		t.Errorf("ticket importado: %+v", tk)
	}

	def, err := w.tickets.ImportTicket(ctx, ImportTicketInput{OrganizationID: w.acme.ID, Title: "Mínimo", Description: "D", CreatorEmail: "agent@acme.test"})
	if err != nil || def.Status != models.StatusOpen || def.Priority != models.PriorityMedium || !def.CreatedAt.Equal(w.clock.Now()) {
		t.Errorf("valores por defecto: (%+v, %v)", def, err)
	}

	bad := map[string]ImportTicketInput{
		"creador de otra organización": {OrganizationID: w.acme.ID, Title: "T", Description: "D", CreatorEmail: "customer@globex.test"},
		"creador inexistente":          {OrganizationID: w.acme.ID, Title: "T", Description: "D", CreatorEmail: "nadie@acme.test"},
		"agente que es cliente":        {OrganizationID: w.acme.ID, Title: "T", Description: "D", CreatorEmail: "agent@acme.test", AssigneeEmail: "customer@acme.test"},
		"agente de otra organización":  {OrganizationID: w.acme.ID, Title: "T", Description: "D", CreatorEmail: "agent@acme.test", AssigneeEmail: "agent@globex.test"},
		"estado inválido":              {OrganizationID: w.acme.ID, Title: "T", Description: "D", CreatorEmail: "agent@acme.test", Status: "done"},
		"título vacío":                 {OrganizationID: w.acme.ID, Title: "", Description: "D", CreatorEmail: "agent@acme.test"},
	}
	for name, in := range bad {
		if _, err := w.tickets.ImportTicket(ctx, in); err == nil {
			t.Errorf("%s: se esperaba un error", name)
		}
	}
}
