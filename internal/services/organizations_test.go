package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"ticketflow/internal/models"
)

// world es un escenario con dos organizaciones y un usuario de cada rol.
type world struct {
	*env
	global                              *models.User
	acme, globex                        *models.Organization
	acmeAdmin, acmeAgent, acmeCustomer  *models.User
	globexAdmin, globexAgent, selfAdded *models.User
}

const pw = "contraseña-de-prueba"

func newWorld(t *testing.T) *world {
	t.Helper()
	e := newEnv(t)
	ctx := context.Background()
	w := &world{env: e}

	var err error
	if w.acme, err = e.orgs.CreateOrganization(ctx, "Acme"); err != nil {
		t.Fatal(err)
	}
	if w.globex, err = e.orgs.CreateOrganization(ctx, "Globex"); err != nil {
		t.Fatal(err)
	}
	mk := func(email string, role models.Role, org *models.Organization) *models.User {
		in := CreateUserInput{Email: email, Name: "Usuario " + email, Password: pw, Role: role}
		if org != nil {
			in.OrganizationID = &org.ID
		}
		u, err := e.svc.CreateUser(ctx, in)
		if err != nil {
			t.Fatalf("crear %s: %v", email, err)
		}
		return u
	}
	w.global = mk("global@example.com", models.RoleGlobalAdmin, nil)
	w.acmeAdmin = mk("admin@acme.test", models.RoleOrgAdmin, w.acme)
	w.acmeAgent = mk("agent@acme.test", models.RoleAgent, w.acme)
	w.acmeCustomer = mk("customer@acme.test", models.RoleCustomer, w.acme)
	w.globexAdmin = mk("admin@globex.test", models.RoleOrgAdmin, w.globex)
	w.globexAgent = mk("agent@globex.test", models.RoleAgent, w.globex)
	w.selfAdded = e.register(t, "libre@example.com", pw)
	return w
}

// reload devuelve el usuario tal y como está ahora en la base de datos.
func (w *world) reload(t *testing.T, u *models.User) *models.User {
	t.Helper()
	got, err := w.users.FindByID(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (w *world) allActors() map[string]*models.User {
	return map[string]*models.User{
		"global": w.global, "acmeAdmin": w.acmeAdmin, "acmeAgent": w.acmeAgent,
		"acmeCustomer": w.acmeCustomer, "globexAdmin": w.globexAdmin, "selfAdded": w.selfAdded,
	}
}

func TestOrganizationCreateOnlyForGlobalAdmin(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()

	org, err := w.orgs.Create(ctx, w.global, "  Initech  ")
	if err != nil {
		t.Fatal(err)
	}
	if org.ID == 0 || org.Name != "Initech" || !org.Active || !org.CreatedAt.Equal(w.clock.Now()) {
		t.Errorf("organización inesperada: %+v", org)
	}

	for name, actor := range w.allActors() {
		if name == "global" {
			continue
		}
		if _, err := w.orgs.Create(ctx, actor, "Otra "+name); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: got %v, want ErrForbidden", name, err)
		}
	}
	if _, err := w.orgs.Create(ctx, nil, "Sin actor"); !errors.Is(err, ErrForbidden) {
		t.Errorf("sin actor: got %v, want ErrForbidden", err)
	}
}

func TestOrganizationCreateValidation(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for name, in := range map[string]string{
		"vacío":              "",
		"solo espacios":      "   ",
		"demasiado largo":    strings.Repeat("a", 101),
		"con salto de línea": "Acme\nCorp",
	} {
		_, err := w.orgs.Create(ctx, w.global, in)
		if fieldsOf(t, err)["name"] == "" {
			t.Errorf("%s: se esperaba un error en name, got %v", name, err)
		}
	}
	if _, err := w.orgs.Create(ctx, w.global, strings.Repeat("ñ", 100)); err != nil {
		t.Errorf("100 caracteres deben aceptarse: %v", err)
	}
	if _, err := w.orgs.Create(ctx, w.global, "ACME"); !errors.Is(err, ErrOrganizationNameTaken) {
		t.Errorf("nombre repetido sin distinguir mayúsculas: got %v", err)
	}
	if _, err := w.orgs.Create(ctx, w.global, "  acme "); !errors.Is(err, ErrOrganizationNameTaken) {
		t.Errorf("nombre repetido con espacios: got %v", err)
	}
}

func TestOrganizationGetAndList(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()

	org, err := w.orgs.Get(ctx, w.global, w.acme.ID)
	if err != nil || org.Name != "Acme" {
		t.Fatalf("Get = (%+v, %v)", org, err)
	}
	if _, err := w.orgs.Get(ctx, w.global, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("organización inexistente: got %v", err)
	}
	for name, actor := range w.allActors() {
		if name == "global" {
			continue
		}
		if _, err := w.orgs.Get(ctx, actor, w.acme.ID); !errors.Is(err, ErrForbidden) {
			t.Errorf("Get como %s: got %v, want ErrForbidden", name, err)
		}
		if _, err := w.orgs.List(ctx, actor, 0, 0); !errors.Is(err, ErrForbidden) {
			t.Errorf("List como %s: got %v, want ErrForbidden", name, err)
		}
	}

	for i := range 3 {
		_, _ = w.orgs.Create(ctx, w.global, fmt.Sprintf("Extra %d", i))
	}
	page, err := w.orgs.List(ctx, w.global, 2, 1)
	if err != nil || page.Total != 5 || len(page.Items) != 2 || page.Limit != 2 || page.Offset != 1 {
		t.Fatalf("List = (%+v, %v)", page, err)
	}
	if page.Items[0].Name != "Extra 0" {
		t.Errorf("orden por nombre inesperado: %s", page.Items[0].Name)
	}
}

func TestOrganizationListNormalizesPagination(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	page, _ := w.orgs.List(ctx, w.global, 0, -5)
	if page.Limit != 50 || page.Offset != 0 {
		t.Errorf("valores por defecto: limit=%d offset=%d", page.Limit, page.Offset)
	}
	page, _ = w.orgs.List(ctx, w.global, 100000, 0)
	if page.Limit != 200 {
		t.Errorf("el límite máximo es 200, got %d", page.Limit)
	}
}

func TestOrganizationDeactivateOnlyForGlobalAdmin(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for name, actor := range w.allActors() {
		if name == "global" {
			continue
		}
		if _, err := w.orgs.Deactivate(ctx, actor, w.acme.ID); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: got %v, want ErrForbidden", name, err)
		}
	}
	if o, _ := w.orgs.Get(ctx, w.global, w.acme.ID); !o.Active {
		t.Fatal("una desactivación rechazada cambió la organización")
	}

	org, err := w.orgs.Deactivate(ctx, w.global, w.acme.ID)
	if err != nil || org.Active {
		t.Fatalf("Deactivate = (%+v, %v)", org, err)
	}
	if again, err := w.orgs.Deactivate(ctx, w.global, w.acme.ID); err != nil || again.Active {
		t.Errorf("debe ser idempotente: (%+v, %v)", again, err)
	}
	if _, err := w.orgs.Deactivate(ctx, w.global, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("organización inexistente: got %v", err)
	}
	if other, _ := w.orgs.Get(ctx, w.global, w.globex.ID); !other.Active {
		t.Error("se desactivó otra organización")
	}
}

func TestOrganizationDeactivationBlocksItsMembersOnly(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	acmeToken, _ := w.svc.Login(ctx, "agent@acme.test", pw)
	globexToken, _ := w.svc.Login(ctx, "agent@globex.test", pw)
	globalToken, _ := w.svc.Login(ctx, "global@example.com", pw)

	if _, err := w.orgs.Deactivate(ctx, w.global, w.acme.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := w.svc.Authenticate(ctx, acmeToken.Token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("los tokens de la organización desactivada deben dejar de valer: %v", err)
	}
	for _, email := range []string{"agent@acme.test", "admin@acme.test", "customer@acme.test"} {
		if _, err := w.svc.Login(ctx, email, pw); !errors.Is(err, ErrAccountDisabled) {
			t.Errorf("%s: got %v, want ErrAccountDisabled", email, err)
		}
	}
	if _, err := w.svc.Authenticate(ctx, globexToken.Token); err != nil {
		t.Errorf("otra organización no debe verse afectada: %v", err)
	}
	if _, err := w.svc.Authenticate(ctx, globalToken.Token); err != nil {
		t.Errorf("el administrador global no debe verse afectado: %v", err)
	}
	if _, err := w.svc.Login(ctx, "libre@example.com", pw); err != nil {
		t.Errorf("un usuario sin organización no debe verse afectado: %v", err)
	}
}

func TestLoginOfDisabledAccount(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if err := w.users.SetActive(ctx, w.acmeAgent.ID, false); err != nil {
		t.Fatal(err)
	}

	if _, err := w.svc.Login(ctx, "agent@acme.test", pw); !errors.Is(err, ErrAccountDisabled) {
		t.Errorf("contraseña correcta: got %v, want ErrAccountDisabled", err)
	}
	// Sin la contraseña correcta no se revela que la cuenta existe ni su estado.
	if _, err := w.svc.Login(ctx, "agent@acme.test", "incorrecta-123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("contraseña incorrecta: got %v, want ErrInvalidCredentials", err)
	}
}

func TestDisabledAccountCannotRecoverPassword(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()

	// Código emitido antes de la desactivación.
	_ = w.svc.RequestPasswordReset(ctx, "agent@acme.test")
	code := w.lastCode(t, "agent@acme.test")
	w.mail.Clear()
	if err := w.users.SetActive(ctx, w.acmeAgent.ID, false); err != nil {
		t.Fatal(err)
	}

	if err := w.svc.RequestPasswordReset(ctx, "agent@acme.test"); err != nil {
		t.Errorf("la respuesta no debe distinguir cuentas desactivadas: %v", err)
	}
	if n := len(w.mail.Sent()); n != 0 {
		t.Errorf("se envió %d correo a una cuenta desactivada", n)
	}
	if err := w.svc.ResetPassword(ctx, "agent@acme.test", code, "contraseña-nueva-1"); !errors.Is(err, ErrInvalidResetCode) {
		t.Errorf("un código previo no debe valer en una cuenta desactivada: %v", err)
	}
}

func TestCreateUserOrganizationRules(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	id := w.acme.ID
	cases := []struct {
		name string
		role models.Role
		org  *int64
		ok   bool
	}{
		{"administrador global con organización", models.RoleGlobalAdmin, &id, false},
		{"administrador de organización sin organización", models.RoleOrgAdmin, nil, false},
		{"agente sin organización", models.RoleAgent, nil, false},
		{"cliente sin organización", models.RoleCustomer, nil, true},
		{"cliente con organización", models.RoleCustomer, &id, true},
	}
	for i, c := range cases {
		_, err := w.svc.CreateUser(ctx, CreateUserInput{
			Email: fmt.Sprintf("u%d@example.com", i), Name: "X", Password: pw, Role: c.role, OrganizationID: c.org,
		})
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
		}
		if !c.ok && fieldsOf(t, err)["organization"] == "" {
			t.Errorf("%s: se esperaba un error en organization: %v", c.name, err)
		}
	}
}

func TestRegisterCreatesActiveUserWithoutOrganization(t *testing.T) {
	w := newWorld(t)
	if w.selfAdded.OrganizationID != nil || !w.selfAdded.Active || w.selfAdded.Role != models.RoleCustomer {
		t.Errorf("usuario autorregistrado: %+v", w.selfAdded)
	}
}
