package repositories

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"ticketflow/internal/models"
)

func createOrg(t *testing.T, repo *OrganizationRepository, name string) *models.Organization {
	t.Helper()
	o := &models.Organization{Name: name, Active: true, CreatedAt: t0}
	if err := repo.Create(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	return o
}

// createMember crea un usuario de una organización con el rol indicado.
func createMember(t *testing.T, repo *UserRepository, email string, role models.Role, orgID int64) *models.User {
	t.Helper()
	u := &models.User{
		Email: email, Name: "Usuario " + email, PasswordHash: "hash", Role: role, CreatedAt: t0,
		OrganizationID: &orgID, Active: true, OrganizationActive: true,
	}
	if err := repo.Create(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestOrganizationCreateAndFind(t *testing.T) {
	ctx := context.Background()
	repo := NewOrganizationRepository(newDB(t))
	o := createOrg(t, repo, "Acme")
	if o.ID == 0 {
		t.Fatal("Create no rellenó el ID")
	}
	got, err := repo.FindByID(ctx, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	if *got != *o || !got.Active || !got.CreatedAt.Equal(t0) {
		t.Errorf("FindByID = %+v, want %+v", got, o)
	}
	if _, err := repo.FindByID(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("organización inexistente: got %v, want ErrNotFound", err)
	}
}

func TestOrganizationNameIsUniqueIgnoringCase(t *testing.T) {
	repo := NewOrganizationRepository(newDB(t))
	createOrg(t, repo, "Acme")
	err := repo.Create(context.Background(), &models.Organization{Name: "ACME", Active: true, CreatedAt: t0})
	if !errors.Is(err, ErrNameTaken) {
		t.Errorf("got %v, want ErrNameTaken", err)
	}
}

func TestOrganizationListIsOrderedAndPaginated(t *testing.T) {
	ctx := context.Background()
	repo := NewOrganizationRepository(newDB(t))
	for _, n := range []string{"zeta", "Beta", "alfa", "Delta", "gamma"} {
		createOrg(t, repo, n)
	}

	page, total, err := repo.List(ctx, 2, 0)
	if err != nil || total != 5 || len(page) != 2 || page[0].Name != "alfa" || page[1].Name != "Beta" {
		t.Fatalf("página 1: (%v, %d, %v)", names(page), total, err)
	}
	page, _, _ = repo.List(ctx, 2, 2)
	if len(page) != 2 || page[0].Name != "Delta" || page[1].Name != "gamma" {
		t.Errorf("página 2: %v", names(page))
	}
	page, total, _ = repo.List(ctx, 2, 4)
	if len(page) != 1 || page[0].Name != "zeta" || total != 5 {
		t.Errorf("página 3: %v", names(page))
	}
	page, _, err = repo.List(ctx, 2, 10)
	if err != nil || page == nil || len(page) != 0 {
		t.Errorf("fuera de rango debe dar una lista vacía no nula: (%v, %v)", page, err)
	}
}

func names(orgs []*models.Organization) []string {
	out := make([]string, len(orgs))
	for i, o := range orgs {
		out[i] = o.Name
	}
	return out
}

func TestOrganizationDeactivateRevokesMemberSessionsOnly(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	orgs, users, sessions := NewOrganizationRepository(db), NewUserRepository(db), NewSessionRepository(db)
	acme, globex := createOrg(t, orgs, "Acme"), createOrg(t, orgs, "Globex")
	a := createMember(t, users, "a@x.test", models.RoleAgent, acme.ID)
	g := createMember(t, users, "g@x.test", models.RoleAgent, globex.ID)
	for i, uid := range []int64{a.ID, g.ID} {
		err := sessions.Create(ctx, &models.Session{UserID: uid, TokenHash: fmt.Sprint("t", i), CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
	}

	if err := orgs.Deactivate(ctx, acme.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := orgs.FindByID(ctx, acme.ID)
	if got.Active {
		t.Error("la organización sigue activa")
	}
	if n, _ := sessions.CountByUser(ctx, a.ID); n != 0 {
		t.Errorf("las sesiones de los miembros deben borrarse, quedan %d", n)
	}
	if n, _ := sessions.CountByUser(ctx, g.ID); n != 1 {
		t.Errorf("las sesiones de otra organización no deben tocarse, hay %d", n)
	}
	if other, _ := orgs.FindByID(ctx, globex.ID); !other.Active {
		t.Error("se desactivó otra organización")
	}

	if err := orgs.Deactivate(ctx, acme.ID); err != nil {
		t.Errorf("desactivar dos veces debe ser idempotente: %v", err)
	}
	if err := orgs.Deactivate(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("organización inexistente: got %v, want ErrNotFound", err)
	}
}

func TestUserReadsOrganizationState(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	orgs, users := NewOrganizationRepository(db), NewUserRepository(db)
	acme := createOrg(t, orgs, "Acme")
	m := createMember(t, users, "a@x.test", models.RoleOrgAdmin, acme.ID)
	free := createUser(t, users, "libre@x.test", models.RoleCustomer)

	got, _ := users.FindByID(ctx, m.ID)
	if got.OrganizationID == nil || *got.OrganizationID != acme.ID || !got.Active || !got.OrganizationActive || !got.CanSignIn() {
		t.Errorf("miembro: %+v", got)
	}
	if got, _ := users.FindByEmail(ctx, free.Email); got.OrganizationID != nil || !got.OrganizationActive {
		t.Errorf("sin organización debe tener OrganizationActive: %+v", got)
	}

	if err := orgs.Deactivate(ctx, acme.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = users.FindByEmail(ctx, "a@x.test")
	if got.OrganizationActive || got.CanSignIn() {
		t.Errorf("tras desactivar la organización el miembro no puede iniciar sesión: %+v", got)
	}
}

func TestUserDatabaseConstraintsOnRoleAndOrganization(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	orgs, users := NewOrganizationRepository(db), NewUserRepository(db)
	acme := createOrg(t, orgs, "Acme")
	id, missing := acme.ID, int64(999)

	mk := func(email string, role models.Role, org *int64) error {
		return users.Create(ctx, &models.User{
			Email: email, Name: "X", PasswordHash: "h", Role: role, OrganizationID: org, Active: true, CreatedAt: t0,
		})
	}
	cases := []struct {
		name string
		role models.Role
		org  *int64
		ok   bool
	}{
		{"agente sin organización", models.RoleAgent, nil, false},
		{"administrador de organización sin organización", models.RoleOrgAdmin, nil, false},
		{"administrador global con organización", models.RoleGlobalAdmin, &id, false},
		{"organización inexistente", models.RoleAgent, &missing, false},
		{"agente con organización", models.RoleAgent, &id, true},
		{"cliente sin organización", models.RoleCustomer, nil, true},
		{"administrador global sin organización", models.RoleGlobalAdmin, nil, true},
	}
	for i, c := range cases {
		err := mk(fmt.Sprintf("u%d@x.test", i), c.role, c.org)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, ok esperado = %v", c.name, err, c.ok)
		}
	}
}

func TestUserListByOrganization(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	orgs, users := NewOrganizationRepository(db), NewUserRepository(db)
	acme, globex := createOrg(t, orgs, "Acme"), createOrg(t, orgs, "Globex")
	for _, n := range []string{"carla", "Beto", "ana", "dani"} {
		u := createMember(t, users, n+"@x.test", models.RoleAgent, acme.ID)
		_, _ = db.ExecContext(ctx, `UPDATE users SET name = ? WHERE id = ?`, n, u.ID)
	}
	createMember(t, users, "otro@x.test", models.RoleAgent, globex.ID)
	createUser(t, users, "libre@x.test", models.RoleCustomer)

	list, total, err := users.ListByOrganization(ctx, acme.ID, 3, 0)
	if err != nil || total != 4 || len(list) != 3 {
		t.Fatalf("(%d usuarios, total %d, %v)", len(list), total, err)
	}
	if list[0].Name != "ana" || list[1].Name != "Beto" || list[2].Name != "carla" {
		t.Errorf("orden inesperado: %s, %s, %s", list[0].Name, list[1].Name, list[2].Name)
	}
	list, _, _ = users.ListByOrganization(ctx, acme.ID, 3, 3)
	if len(list) != 1 || list[0].Name != "dani" {
		t.Errorf("segunda página: %+v", list)
	}
	for _, u := range list {
		if u.OrganizationID == nil || *u.OrganizationID != acme.ID {
			t.Errorf("usuario de otra organización en el listado: %+v", u)
		}
	}
	empty, total, err := users.ListByOrganization(ctx, 999, 10, 0)
	if err != nil || total != 0 || empty == nil || len(empty) != 0 {
		t.Errorf("organización sin usuarios: (%v, %d, %v)", empty, total, err)
	}
}

func TestUserUpdateRole(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	orgs, users := NewOrganizationRepository(db), NewUserRepository(db)
	acme := createOrg(t, orgs, "Acme")
	u := createMember(t, users, "a@x.test", models.RoleAgent, acme.ID)

	if err := users.UpdateRole(ctx, u.ID, models.RoleOrgAdmin); err != nil {
		t.Fatal(err)
	}
	got, _ := users.FindByID(ctx, u.ID)
	if got.Role != models.RoleOrgAdmin {
		t.Errorf("rol = %s", got.Role)
	}
	if err := users.UpdateRole(ctx, 999, models.RoleAgent); !errors.Is(err, ErrNotFound) {
		t.Errorf("usuario inexistente: got %v", err)
	}
	if err := users.UpdateRole(ctx, u.ID, "root"); err == nil {
		t.Error("el rol no válido debe rechazarse")
	}
}

func TestUserSetActiveRevokesSessionsOnDeactivation(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	orgs, users, sessions := NewOrganizationRepository(db), NewUserRepository(db), NewSessionRepository(db)
	acme := createOrg(t, orgs, "Acme")
	u := createMember(t, users, "a@x.test", models.RoleAgent, acme.ID)
	other := createMember(t, users, "b@x.test", models.RoleAgent, acme.ID)
	for i, uid := range []int64{u.ID, other.ID} {
		_ = sessions.Create(ctx, &models.Session{UserID: uid, TokenHash: fmt.Sprint("t", i), CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)})
	}

	if err := users.SetActive(ctx, u.ID, false); err != nil {
		t.Fatal(err)
	}
	got, _ := users.FindByID(ctx, u.ID)
	if got.Active || got.CanSignIn() {
		t.Errorf("el usuario sigue activo: %+v", got)
	}
	if n, _ := sessions.CountByUser(ctx, u.ID); n != 0 {
		t.Errorf("las sesiones deben revocarse, quedan %d", n)
	}
	if n, _ := sessions.CountByUser(ctx, other.ID); n != 1 {
		t.Errorf("no deben tocarse las sesiones de otros: %d", n)
	}

	if err := users.SetActive(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := users.FindByID(ctx, u.ID); !got.Active {
		t.Error("el usuario no se reactivó")
	}
	if err := users.SetActive(ctx, 999, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("usuario inexistente: got %v", err)
	}
}

func TestSessionLookupIgnoresDisabledAccountsAndOrganizations(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	orgs, users, sessions := NewOrganizationRepository(db), NewUserRepository(db), NewSessionRepository(db)
	acme := createOrg(t, orgs, "Acme")
	u := createMember(t, users, "a@x.test", models.RoleAgent, acme.ID)
	if err := sessions.Create(ctx, &models.Session{UserID: u.ID, TokenHash: "h", CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.FindUserByTokenHash(ctx, "h", t0); err != nil {
		t.Fatalf("sesión de cuenta activa: %v", err)
	}

	// Aunque la sesión siga existiendo, una cuenta desactivada no la puede usar.
	if _, err := db.ExecContext(ctx, `UPDATE users SET active = 0 WHERE id = ?`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.FindUserByTokenHash(ctx, "h", t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("cuenta desactivada: got %v, want ErrNotFound", err)
	}
	_, _ = db.ExecContext(ctx, `UPDATE users SET active = 1 WHERE id = ?`, u.ID)
	if _, err := sessions.FindUserByTokenHash(ctx, "h", t0); err != nil {
		t.Fatalf("cuenta reactivada: %v", err)
	}

	if _, err := db.ExecContext(ctx, `UPDATE organizations SET active = 0 WHERE id = ?`, acme.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.FindUserByTokenHash(ctx, "h", t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("organización desactivada: got %v, want ErrNotFound", err)
	}
}
