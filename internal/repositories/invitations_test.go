package repositories

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"ticketflow/internal/models"
)

type invEnv struct {
	db    *sql.DB
	orgs  *OrganizationRepository
	users *UserRepository
	invs  *InvitationRepository
	org   *models.Organization
	admin *models.User
}

func newInvEnv(t *testing.T) *invEnv {
	t.Helper()
	db := newDB(t)
	e := &invEnv{db: db, orgs: NewOrganizationRepository(db), users: NewUserRepository(db), invs: NewInvitationRepository(db)}
	e.org = createOrg(t, e.orgs, "Acme")
	e.admin = createMember(t, e.users, "admin@x.test", models.RoleOrgAdmin, e.org.ID)
	return e
}

func (e *invEnv) invitation(hash, email string, role models.Role) *models.Invitation {
	return &models.Invitation{
		OrganizationID: e.org.ID, Email: email, Role: role, TokenHash: hash, InvitedBy: e.admin.ID,
		CreatedAt: t0, ExpiresAt: t0.Add(72 * time.Hour),
	}
}

func (e *invEnv) newUser(email string, role models.Role) *models.User {
	id := e.org.ID
	return &models.User{
		Email: email, Name: "Invitado", PasswordHash: "hash", Role: role, OrganizationID: &id,
		Active: true, OrganizationActive: true, CreatedAt: t0.Add(time.Hour),
	}
}

func TestInvitationReplaceAndFind(t *testing.T) {
	ctx := context.Background()
	e := newInvEnv(t)
	inv := e.invitation("h1", "nuevo@x.test", models.RoleAgent)
	if err := e.invs.Replace(ctx, inv); err != nil {
		t.Fatal(err)
	}
	if inv.ID == 0 {
		t.Fatal("Replace no rellenó el ID")
	}

	got, err := e.invs.FindPendingByTokenHash(ctx, "h1", t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != inv.ID || got.Email != "nuevo@x.test" || got.Role != models.RoleAgent ||
		got.OrganizationID != e.org.ID || got.InvitedBy != e.admin.ID ||
		!got.ExpiresAt.Equal(t0.Add(72*time.Hour)) || got.AcceptedAt != nil {
		t.Errorf("invitación inesperada: %+v", got)
	}

	if _, err := e.invs.FindPendingByTokenHash(ctx, "otro", t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("token desconocido: got %v", err)
	}
	if _, err := e.invs.FindPendingByTokenHash(ctx, "h1", t0.Add(72*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Errorf("en el instante de expiración: got %v", err)
	}
}

func TestInvitationReplaceInvalidatesPreviousPendingOnes(t *testing.T) {
	ctx := context.Background()
	e := newInvEnv(t)
	for _, h := range []string{"h1", "h2"} {
		if err := e.invs.Replace(ctx, e.invitation(h, "nuevo@x.test", models.RoleAgent)); err != nil {
			t.Fatal(err)
		}
	}
	other := e.invitation("h3", "otro@x.test", models.RoleAgent)
	if err := e.invs.Replace(ctx, other); err != nil {
		t.Fatal(err)
	}

	if _, err := e.invs.FindPendingByTokenHash(ctx, "h1", t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("el enlace anterior debe quedar anulado: %v", err)
	}
	if _, err := e.invs.FindPendingByTokenHash(ctx, "h2", t0); err != nil {
		t.Errorf("el último enlace debe valer: %v", err)
	}
	if _, err := e.invs.FindPendingByTokenHash(ctx, "h3", t0); err != nil {
		t.Errorf("la invitación a otro correo no se toca: %v", err)
	}
}

func TestInvitationDuplicateTokenHashFails(t *testing.T) {
	ctx := context.Background()
	e := newInvEnv(t)
	_ = e.invs.Replace(ctx, e.invitation("h", "a@x.test", models.RoleAgent))
	if err := e.invs.Replace(ctx, e.invitation("h", "b@x.test", models.RoleAgent)); err == nil {
		t.Error("se aceptó un hash de token repetido")
	}
}

func TestInvitationRoleConstraint(t *testing.T) {
	e := newInvEnv(t)
	if err := e.invs.Replace(context.Background(), e.invitation("h", "a@x.test", models.RoleGlobalAdmin)); err == nil {
		t.Error("no se debe poder invitar con el rol de administrador global")
	}
}

func TestInvitationAcceptCreatesUserAndIsSingleUse(t *testing.T) {
	ctx := context.Background()
	e := newInvEnv(t)
	inv := e.invitation("h", "nuevo@x.test", models.RoleAgent)
	_ = e.invs.Replace(ctx, inv)

	u := e.newUser("nuevo@x.test", models.RoleAgent)
	if err := e.invs.Accept(ctx, inv.ID, u, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 {
		t.Error("Accept no rellenó el ID del usuario")
	}
	got, err := e.users.FindByEmail(ctx, "nuevo@x.test")
	if err != nil || got.Role != models.RoleAgent || got.OrganizationID == nil || *got.OrganizationID != e.org.ID || !got.Active {
		t.Errorf("usuario creado: (%+v, %v)", got, err)
	}
	if _, err := e.invs.FindPendingByTokenHash(ctx, "h", t0.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Errorf("la invitación aceptada ya no debe estar pendiente: %v", err)
	}

	// Segundo uso: falla y no crea otro usuario.
	again := e.newUser("otro@x.test", models.RoleAgent)
	if err := e.invs.Accept(ctx, inv.ID, again, t0.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Errorf("segundo uso: got %v, want ErrNotFound", err)
	}
	if _, err := e.users.FindByEmail(ctx, "otro@x.test"); !errors.Is(err, ErrNotFound) {
		t.Error("el segundo uso creó un usuario")
	}
}

func TestInvitationAcceptRejectsExpired(t *testing.T) {
	ctx := context.Background()
	e := newInvEnv(t)
	inv := e.invitation("h", "nuevo@x.test", models.RoleAgent)
	_ = e.invs.Replace(ctx, inv)

	err := e.invs.Accept(ctx, inv.ID, e.newUser("nuevo@x.test", models.RoleAgent), t0.Add(72*time.Hour))
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
	if _, err := e.users.FindByEmail(ctx, "nuevo@x.test"); !errors.Is(err, ErrNotFound) {
		t.Error("una invitación expirada creó un usuario")
	}
}

func TestInvitationAcceptWithTakenEmailLeavesInvitationUsable(t *testing.T) {
	ctx := context.Background()
	e := newInvEnv(t)
	inv := e.invitation("h", "admin@x.test", models.RoleAgent) // el correo ya tiene cuenta
	_ = e.invs.Replace(ctx, inv)

	err := e.invs.Accept(ctx, inv.ID, e.newUser("admin@x.test", models.RoleAgent), t0.Add(time.Hour))
	if !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("got %v, want ErrEmailTaken", err)
	}
	if _, err := e.invs.FindPendingByTokenHash(ctx, "h", t0.Add(time.Hour)); err != nil {
		t.Errorf("la transacción debe revertirse y dejar la invitación pendiente: %v", err)
	}
}
