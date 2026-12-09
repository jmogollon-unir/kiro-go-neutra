package services

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"ticketflow/internal/models"
	"ticketflow/internal/security"
)

var linkRE = regexp.MustCompile(`https://tickets\.example\.com/app/invitations/accept\?token=([A-Za-z0-9_%-]+)`)

// inviteToken devuelve el token del último enlace de invitación enviado a la dirección.
func (w *world) inviteToken(t *testing.T, to string) string {
	t.Helper()
	msgs := w.mail.SentTo(to)
	if len(msgs) == 0 {
		t.Fatalf("no hay correos para %s", to)
	}
	m := linkRE.FindStringSubmatch(msgs[len(msgs)-1].Body)
	if m == nil {
		t.Fatalf("el correo no contiene el enlace: %q", msgs[len(msgs)-1].Body)
	}
	token, err := url.QueryUnescape(m[1])
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (w *world) invite(t *testing.T, email string, role models.Role) string {
	t.Helper()
	if _, err := w.members.Invite(context.Background(), w.acmeAdmin, w.acme.ID, email, role); err != nil {
		t.Fatalf("invitar a %s: %v", email, err)
	}
	return w.inviteToken(t, email)
}

func TestNewMembershipServiceValidatesOptions(t *testing.T) {
	w := newWorld(t)
	for name, opts := range map[string]MembershipOptions{
		"sin vigencia": {BaseURL: "https://x.test"},
		"sin URL base": {InvitationTTL: time.Hour},
	} {
		_, err := NewMembershipService(w.users, w.orgRepo, nil, nil, w.mail, opts)
		if err == nil {
			t.Errorf("%s: se esperaba un error", name)
		}
	}
}

// ---------- Listado y alcance ----------

func TestListUsersAuthorizationMatrix(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	cases := []struct {
		name  string
		actor *models.User
		org   int64
		want  error
		count int
	}{
		{"global en Acme", w.global, w.acme.ID, nil, 3},
		{"global en Globex", w.global, w.globex.ID, nil, 2},
		{"admin de Acme en Acme", w.acmeAdmin, w.acme.ID, nil, 3},
		{"admin de Acme en Globex", w.acmeAdmin, w.globex.ID, ErrNotFound, 0},
		{"admin de Globex en Acme", w.globexAdmin, w.acme.ID, ErrNotFound, 0},
		{"agente en su organización", w.acmeAgent, w.acme.ID, ErrForbidden, 0},
		{"agente en otra", w.acmeAgent, w.globex.ID, ErrForbidden, 0},
		{"cliente en su organización", w.acmeCustomer, w.acme.ID, ErrForbidden, 0},
		{"usuario sin organización", w.selfAdded, w.acme.ID, ErrForbidden, 0},
		{"sin actor", nil, w.acme.ID, ErrForbidden, 0},
		{"global en organización inexistente", w.global, 9999, ErrNotFound, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			page, err := w.members.ListUsers(ctx, c.actor, c.org, 0, 0)
			if !errors.Is(err, c.want) && (c.want != nil || err != nil) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if c.want == nil {
				if page.Total != c.count || len(page.Items) != c.count {
					t.Errorf("total=%d items=%d, se esperaban %d", page.Total, len(page.Items), c.count)
				}
				for _, u := range page.Items {
					if !u.BelongsTo(c.org) {
						t.Errorf("el listado incluye a %s, de otra organización", u.Email)
					}
				}
			}
		})
	}
}

func TestListUsersPagination(t *testing.T) {
	w := newWorld(t)
	page, err := w.members.ListUsers(context.Background(), w.global, w.acme.ID, 2, 2)
	if err != nil || page.Total != 3 || len(page.Items) != 1 || page.Limit != 2 || page.Offset != 2 {
		t.Errorf("ListUsers = (%+v, %v)", page, err)
	}
}

func TestOrganizationLookupForManagers(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if o, err := w.members.Organization(ctx, w.acmeAdmin, w.acme.ID); err != nil || o.Name != "Acme" {
		t.Errorf("admin de Acme: (%+v, %v)", o, err)
	}
	if _, err := w.members.Organization(ctx, w.acmeAdmin, w.globex.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("otra organización: got %v", err)
	}
	if _, err := w.members.Organization(ctx, w.acmeAgent, w.acme.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("agente: got %v", err)
	}
}

// ---------- Invitaciones ----------

func TestInviteSendsOneTimeLinkByEmail(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()

	inv, err := w.members.Invite(ctx, w.acmeAdmin, w.acme.ID, "  Nuevo@Example.com ", models.RoleAgent)
	if err != nil {
		t.Fatal(err)
	}
	if inv.ID == 0 || inv.Email != "nuevo@example.com" || inv.Role != models.RoleAgent ||
		inv.OrganizationID != w.acme.ID || inv.InvitedBy != w.acmeAdmin.ID ||
		!inv.ExpiresAt.Equal(w.clock.Now().Add(testInviteTTL)) {
		t.Errorf("invitación inesperada: %+v", inv)
	}

	msgs := w.mail.SentTo("nuevo@example.com")
	if len(msgs) != 1 {
		t.Fatalf("se esperaba 1 correo, hay %d", len(msgs))
	}
	body := msgs[0].Body
	for _, want := range []string{"Acme", "agente de soporte", w.acmeAdmin.Name, "una vez"} {
		if !strings.Contains(body, want) {
			t.Errorf("el correo no contiene %q:\n%s", want, body)
		}
	}
	if !strings.Contains(msgs[0].Subject, "Acme") {
		t.Errorf("asunto: %q", msgs[0].Subject)
	}
	token := w.inviteToken(t, "nuevo@example.com")
	if len(token) < 40 {
		t.Errorf("el token es demasiado corto: %q", token)
	}
	if inv.TokenHash == token || inv.TokenHash != security.HashToken(token) {
		t.Error("solo debe guardarse el hash del token")
	}
}

func TestInviteAuthorizationMatrix(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	cases := []struct {
		name  string
		actor *models.User
		org   int64
		want  error
	}{
		{"global en Acme", w.global, w.acme.ID, nil},
		{"global en Globex", w.global, w.globex.ID, nil},
		{"admin de Acme en Acme", w.acmeAdmin, w.acme.ID, nil},
		{"admin de Acme en Globex", w.acmeAdmin, w.globex.ID, ErrNotFound},
		{"agente", w.acmeAgent, w.acme.ID, ErrForbidden},
		{"cliente", w.acmeCustomer, w.acme.ID, ErrForbidden},
		{"sin organización", w.selfAdded, w.acme.ID, ErrForbidden},
		{"global en organización inexistente", w.global, 9999, ErrNotFound},
	}
	for i, c := range cases {
		email := fmt.Sprintf("invitado%d@example.com", i)
		_, err := w.members.Invite(ctx, c.actor, c.org, email, models.RoleCustomer)
		if !errors.Is(err, c.want) && (c.want != nil || err != nil) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
		if sent := len(w.mail.SentTo(email)); (c.want == nil) != (sent == 1) {
			t.Errorf("%s: correos enviados = %d", c.name, sent)
		}
	}
}

func TestInviteValidation(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for _, c := range []struct {
		email string
		role  models.Role
		field string
	}{
		{"no-es-correo", models.RoleAgent, "email"},
		{"", models.RoleAgent, "email"},
		{"ok@example.com", "", "role"},
		{"ok@example.com", models.RoleGlobalAdmin, "role"},
		{"ok@example.com", "root", "role"},
	} {
		_, err := w.members.Invite(ctx, w.acmeAdmin, w.acme.ID, c.email, c.role)
		if fieldsOf(t, err)[c.field] == "" {
			t.Errorf("(%q, %q): se esperaba un error en %s: %v", c.email, c.role, c.field, err)
		}
	}
	if n := len(w.mail.Sent()); n != 0 {
		t.Errorf("las invitaciones inválidas enviaron %d correos", n)
	}
	for _, role := range models.OrganizationRoles {
		if _, err := w.members.Invite(ctx, w.acmeAdmin, w.acme.ID, string(role)+"@example.com", role); err != nil {
			t.Errorf("rol %s: %v", role, err)
		}
	}
}

func TestInviteRejectsEmailsWithAnAccount(t *testing.T) {
	w := newWorld(t)
	for _, email := range []string{"agent@acme.test", "AGENT@globex.test", "libre@example.com", "global@example.com"} {
		_, err := w.members.Invite(context.Background(), w.acmeAdmin, w.acme.ID, email, models.RoleAgent)
		if !errors.Is(err, ErrEmailTaken) {
			t.Errorf("%s: got %v, want ErrEmailTaken", email, err)
		}
	}
	if n := len(w.mail.Sent()); n != 0 {
		t.Errorf("se enviaron %d correos", n)
	}
}

func TestInviteToInactiveOrganizationFails(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	_, _ = w.orgs.Deactivate(ctx, w.global, w.acme.ID)
	_, err := w.members.Invite(ctx, w.global, w.acme.ID, "nuevo@example.com", models.RoleAgent)
	if !errors.Is(err, ErrOrganizationInactive) {
		t.Errorf("got %v, want ErrOrganizationInactive", err)
	}
}

func TestInviteReportsMailFailure(t *testing.T) {
	w := newWorld(t)
	w.members.mail = failingMailer{}
	_, err := w.members.Invite(context.Background(), w.acmeAdmin, w.acme.ID, "nuevo@example.com", models.RoleAgent)
	if !errors.Is(err, ErrMailFailed) {
		t.Errorf("got %v, want ErrMailFailed", err)
	}
}

func TestNewInviteInvalidatesPreviousLink(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	first := w.invite(t, "nuevo@example.com", models.RoleAgent)
	second := w.invite(t, "nuevo@example.com", models.RoleCustomer)
	if first == second {
		t.Fatal("dos invitaciones generaron el mismo token")
	}
	if _, err := w.members.InspectInvitation(ctx, first); !errors.Is(err, ErrInvalidInvitation) {
		t.Errorf("el enlace anterior debe quedar anulado: %v", err)
	}
	u, err := w.members.AcceptInvitation(ctx, second, "Nuevo Usuario", pw)
	if err != nil || u.Role != models.RoleCustomer {
		t.Errorf("el último enlace debe valer con su rol: (%+v, %v)", u, err)
	}
}

func TestInspectInvitation(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	token := w.invite(t, "nuevo@example.com", models.RoleOrgAdmin)

	info, err := w.members.InspectInvitation(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if info.Email != "nuevo@example.com" || info.Role != models.RoleOrgAdmin || info.OrganizationName != "Acme" ||
		!info.ExpiresAt.Equal(w.clock.Now().Add(testInviteTTL)) {
		t.Errorf("info inesperada: %+v", info)
	}
	for _, bad := range []string{"", "inventado", token + "x"} {
		if _, err := w.members.InspectInvitation(ctx, bad); !errors.Is(err, ErrInvalidInvitation) {
			t.Errorf("token %q: got %v", bad, err)
		}
	}
}

func TestAcceptInvitationCreatesActiveMemberWhoCanLogIn(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	token := w.invite(t, "Nuevo@Example.com", models.RoleAgent)

	u, err := w.members.AcceptInvitation(ctx, token, "  Nora Nueva ", "clave-de-nora-1")
	if err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 || u.Email != "nuevo@example.com" || u.Name != "Nora Nueva" || u.Role != models.RoleAgent ||
		!u.BelongsTo(w.acme.ID) || !u.Active || strings.Contains(u.PasswordHash, "clave-de-nora") {
		t.Errorf("usuario inesperado: %+v", u)
	}
	res, err := w.svc.Login(ctx, "nuevo@example.com", "clave-de-nora-1")
	if err != nil || res.User.ID != u.ID {
		t.Errorf("el invitado debe poder iniciar sesión: (%v, %v)", res, err)
	}
	page, _ := w.members.ListUsers(ctx, w.acmeAdmin, w.acme.ID, 0, 0)
	if page.Total != 4 {
		t.Errorf("el listado debe incluir al nuevo usuario: total %d", page.Total)
	}
}

func TestInvitationLinkIsSingleUse(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	token := w.invite(t, "nuevo@example.com", models.RoleAgent)
	if _, err := w.members.AcceptInvitation(ctx, token, "Nora", "clave-de-nora-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.members.AcceptInvitation(ctx, token, "Intruso", "clave-intruso-1"); !errors.Is(err, ErrInvalidInvitation) {
		t.Errorf("segundo uso: got %v, want ErrInvalidInvitation", err)
	}
	if _, err := w.members.InspectInvitation(ctx, token); !errors.Is(err, ErrInvalidInvitation) {
		t.Errorf("tras aceptar, el enlace no debe seguir vigente: %v", err)
	}
	if _, err := w.svc.Login(ctx, "nuevo@example.com", "clave-intruso-1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Error("el segundo uso cambió la contraseña")
	}
}

func TestInvitationExpires(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	token := w.invite(t, "nuevo@example.com", models.RoleAgent)

	w.clock.Advance(testInviteTTL - time.Second)
	if _, err := w.members.InspectInvitation(ctx, token); err != nil {
		t.Fatalf("debe valer hasta el último segundo: %v", err)
	}
	w.clock.Advance(time.Second)
	if _, err := w.members.AcceptInvitation(ctx, token, "Nora", "clave-de-nora-1"); !errors.Is(err, ErrInvalidInvitation) {
		t.Errorf("invitación expirada: got %v", err)
	}
}

func TestAcceptInvitationValidationDoesNotConsumeLink(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	token := w.invite(t, "nuevo@example.com", models.RoleAgent)

	_, err := w.members.AcceptInvitation(ctx, token, "  ", "corta")
	f := fieldsOf(t, err)
	if f["name"] == "" || f["password"] == "" {
		t.Errorf("campos con error: %v", f)
	}
	if _, err := w.members.AcceptInvitation(ctx, token, "Nora", "clave-de-nora-1"); err != nil {
		t.Errorf("el enlace debe seguir siendo válido tras un error de validación: %v", err)
	}
}

func TestAcceptInvitationFailsIfOrganizationWasDeactivated(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	token := w.invite(t, "nuevo@example.com", models.RoleAgent)
	_, _ = w.orgs.Deactivate(ctx, w.global, w.acme.ID)

	if _, err := w.members.InspectInvitation(ctx, token); !errors.Is(err, ErrInvalidInvitation) {
		t.Errorf("Inspect: got %v", err)
	}
	if _, err := w.members.AcceptInvitation(ctx, token, "Nora", "clave-de-nora-1"); !errors.Is(err, ErrInvalidInvitation) {
		t.Errorf("Accept: got %v", err)
	}
}

func TestAcceptInvitationFailsIfEmailGotAnAccountMeanwhile(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	token := w.invite(t, "nuevo@example.com", models.RoleAgent)
	w.register(t, "nuevo@example.com", pw) // se registra por su cuenta antes de aceptar

	if _, err := w.members.AcceptInvitation(ctx, token, "Nora", "clave-de-nora-1"); !errors.Is(err, ErrEmailTaken) {
		t.Errorf("got %v, want ErrEmailTaken", err)
	}
}

func TestAcceptInvitationConcurrentUseCreatesOneAccount(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	token := w.invite(t, "nuevo@example.com", models.RoleAgent)

	const n = 5
	results := make(chan error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := w.members.AcceptInvitation(ctx, token, fmt.Sprintf("Nora %d", i), "clave-de-nora-1")
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	ok := 0
	for err := range results {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrInvalidInvitation):
			t.Errorf("error inesperado: %v", err)
		}
	}
	if ok != 1 {
		t.Errorf("la invitación se aceptó %d veces, se esperaba 1", ok)
	}
}

// ---------- Cambio de rol ----------

func TestChangeRoleAuthorizationMatrix(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		actor  func(*world) *models.User
		org    func(*world) int64
		target func(*world) *models.User
		want   error
	}{
		{"admin cambia a un agente de su organización", func(w *world) *models.User { return w.acmeAdmin }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.acmeAgent }, nil},
		{"global cambia a un agente de cualquier organización", func(w *world) *models.User { return w.global }, func(w *world) int64 { return w.globex.ID }, func(w *world) *models.User { return w.globexAgent }, nil},
		{"admin apunta a otra organización", func(w *world) *models.User { return w.acmeAdmin }, func(w *world) int64 { return w.globex.ID }, func(w *world) *models.User { return w.globexAgent }, ErrNotFound},
		{"admin usa su organización con un usuario ajeno", func(w *world) *models.User { return w.acmeAdmin }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.globexAgent }, ErrNotFound},
		{"agente", func(w *world) *models.User { return w.acmeAgent }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.acmeCustomer }, ErrForbidden},
		{"cliente", func(w *world) *models.User { return w.acmeCustomer }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.acmeAgent }, ErrForbidden},
		{"nadie cambia su propio rol", func(w *world) *models.User { return w.acmeAdmin }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.acmeAdmin }, ErrSelfModification},
		{"el global tampoco", func(w *world) *models.User { return w.global }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.global }, ErrSelfModification},
		{"el administrador global no es miembro de ninguna organización", func(w *world) *models.User { return w.global }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return &models.User{ID: 123456} }, ErrNotFound},
		{"usuario sin organización", func(w *world) *models.User { return w.global }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.selfAdded }, ErrNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			target := c.target(w)
			_, err := w.members.ChangeRole(ctx, c.actor(w), c.org(w), target.ID, models.RoleOrgAdmin)
			if !errors.Is(err, c.want) && (c.want != nil || err != nil) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if c.want == nil {
				if got := w.reload(t, target); got.Role != models.RoleOrgAdmin {
					t.Errorf("el rol no cambió: %s", got.Role)
				}
				return
			}
			if target.ID != 123456 {
				if got := w.reload(t, target); got.Role != target.Role {
					t.Errorf("un cambio rechazado alteró el rol: %s", got.Role)
				}
			}
		})
	}
}

func TestChangeRoleValidationAndAllRoles(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for _, bad := range []models.Role{"", "root", models.RoleGlobalAdmin} {
		_, err := w.members.ChangeRole(ctx, w.acmeAdmin, w.acme.ID, w.acmeAgent.ID, bad)
		if fieldsOf(t, err)["role"] == "" {
			t.Errorf("rol %q: se esperaba un error de validación, got %v", bad, err)
		}
	}
	if got := w.reload(t, w.acmeAgent); got.Role != models.RoleAgent {
		t.Errorf("el rol cambió con una petición inválida: %s", got.Role)
	}
	for _, role := range models.OrganizationRoles {
		u, err := w.members.ChangeRole(ctx, w.acmeAdmin, w.acme.ID, w.acmeAgent.ID, role)
		if err != nil || u.Role != role {
			t.Errorf("rol %s: (%+v, %v)", role, u, err)
		}
	}
	if _, err := w.members.ChangeRole(ctx, w.acmeAdmin, w.acme.ID, 99999, models.RoleAgent); !errors.Is(err, ErrNotFound) {
		t.Errorf("usuario inexistente: got %v", err)
	}
}

func TestRoleChangeTakesEffectOnNextRequest(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	login, _ := w.svc.Login(ctx, "agent@acme.test", pw)
	if u, _ := w.svc.Authenticate(ctx, login.Token); u.Role != models.RoleAgent {
		t.Fatalf("rol inicial: %s", u.Role)
	}

	if _, err := w.members.ChangeRole(ctx, w.acmeAdmin, w.acme.ID, w.acmeAgent.ID, models.RoleOrgAdmin); err != nil {
		t.Fatal(err)
	}
	promoted, err := w.svc.Authenticate(ctx, login.Token)
	if err != nil || promoted.Role != models.RoleOrgAdmin {
		t.Fatalf("el ascenso debe verse con el mismo token: (%+v, %v)", promoted, err)
	}
	// Con el nuevo rol ya puede gestionar su organización, y solo la suya.
	if _, err := w.members.ListUsers(ctx, promoted, w.acme.ID, 0, 0); err != nil {
		t.Errorf("el nuevo administrador debe listar su organización: %v", err)
	}
	if _, err := w.members.ListUsers(ctx, promoted, w.globex.ID, 0, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("y no puede ver otra: %v", err)
	}

	if _, err := w.members.ChangeRole(ctx, w.acmeAdmin, w.acme.ID, w.acmeAgent.ID, models.RoleCustomer); err != nil {
		t.Fatal(err)
	}
	demoted, _ := w.svc.Authenticate(ctx, login.Token)
	if _, err := w.members.ListUsers(ctx, demoted, w.acme.ID, 0, 0); !errors.Is(err, ErrForbidden) {
		t.Errorf("tras el descenso pierde los permisos: %v", err)
	}
}

// ---------- Desactivar y reactivar ----------

func TestDeactivateAndReactivateAuthorizationMatrix(t *testing.T) {
	ctx := context.Background()
	type op struct {
		name string
		call func(w *world, actor *models.User, org, user int64) (*models.User, error)
	}
	ops := []op{
		{"desactivar", func(w *world, a *models.User, o, u int64) (*models.User, error) {
			return w.members.Deactivate(ctx, a, o, u)
		}},
		{"reactivar", func(w *world, a *models.User, o, u int64) (*models.User, error) {
			return w.members.Reactivate(ctx, a, o, u)
		}},
	}
	for _, o := range ops {
		cases := []struct {
			name   string
			actor  func(*world) *models.User
			org    func(*world) int64
			target func(*world) *models.User
			want   error
		}{
			{"admin sobre su organización", func(w *world) *models.User { return w.acmeAdmin }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.acmeAgent }, nil},
			{"global sobre otra organización", func(w *world) *models.User { return w.global }, func(w *world) int64 { return w.globex.ID }, func(w *world) *models.User { return w.globexAgent }, nil},
			{"admin sobre otra organización", func(w *world) *models.User { return w.acmeAdmin }, func(w *world) int64 { return w.globex.ID }, func(w *world) *models.User { return w.globexAgent }, ErrNotFound},
			{"admin con usuario ajeno", func(w *world) *models.User { return w.acmeAdmin }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.globexAgent }, ErrNotFound},
			{"agente", func(w *world) *models.User { return w.acmeAgent }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.acmeCustomer }, ErrForbidden},
			{"cliente", func(w *world) *models.User { return w.acmeCustomer }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.acmeAgent }, ErrForbidden},
			{"sobre uno mismo", func(w *world) *models.User { return w.acmeAdmin }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.acmeAdmin }, ErrSelfModification},
			{"usuario sin organización", func(w *world) *models.User { return w.global }, func(w *world) int64 { return w.acme.ID }, func(w *world) *models.User { return w.selfAdded }, ErrNotFound},
		}
		for _, c := range cases {
			t.Run(o.name+"/"+c.name, func(t *testing.T) {
				w := newWorld(t)
				_, err := o.call(w, c.actor(w), c.org(w), c.target(w).ID)
				if !errors.Is(err, c.want) && (c.want != nil || err != nil) {
					t.Errorf("err = %v, want %v", err, c.want)
				}
			})
		}
	}
}

func TestDeactivateBlocksLoginAndRevokesTokensThenReactivateRestores(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	login, _ := w.svc.Login(ctx, "agent@acme.test", pw)
	bystander, _ := w.svc.Login(ctx, "customer@acme.test", pw)

	u, err := w.members.Deactivate(ctx, w.acmeAdmin, w.acme.ID, w.acmeAgent.ID)
	if err != nil || u.Active {
		t.Fatalf("Deactivate = (%+v, %v)", u, err)
	}
	if _, err := w.svc.Authenticate(ctx, login.Token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("el token de un usuario desactivado debe dejar de valer: %v", err)
	}
	if _, err := w.svc.Login(ctx, "agent@acme.test", pw); !errors.Is(err, ErrAccountDisabled) {
		t.Errorf("un usuario desactivado no puede iniciar sesión: %v", err)
	}
	if _, err := w.svc.Authenticate(ctx, bystander.Token); err != nil {
		t.Errorf("otros usuarios no se ven afectados: %v", err)
	}
	if again, err := w.members.Deactivate(ctx, w.acmeAdmin, w.acme.ID, w.acmeAgent.ID); err != nil || again.Active {
		t.Errorf("desactivar dos veces debe ser idempotente: (%+v, %v)", again, err)
	}
	// El usuario sigue apareciendo en el listado, marcado como inactivo.
	page, _ := w.members.ListUsers(ctx, w.acmeAdmin, w.acme.ID, 0, 0)
	inactive := 0
	for _, m := range page.Items {
		if !m.Active {
			inactive++
		}
	}
	if page.Total != 3 || inactive != 1 {
		t.Errorf("listado: total=%d inactivos=%d", page.Total, inactive)
	}

	u, err = w.members.Reactivate(ctx, w.acmeAdmin, w.acme.ID, w.acmeAgent.ID)
	if err != nil || !u.Active {
		t.Fatalf("Reactivate = (%+v, %v)", u, err)
	}
	if _, err := w.svc.Login(ctx, "agent@acme.test", pw); err != nil {
		t.Errorf("tras reactivar puede iniciar sesión: %v", err)
	}
	if _, err := w.svc.Authenticate(ctx, login.Token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("el token antiguo no debe resucitar al reactivar: %v", err)
	}
}

func TestDeactivatedAdminKeepsNoPrivileges(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	login, _ := w.svc.Login(ctx, "admin@acme.test", pw)
	if _, err := w.members.Deactivate(ctx, w.global, w.acme.ID, w.acmeAdmin.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Authenticate(ctx, login.Token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("un administrador desactivado no puede seguir actuando: %v", err)
	}
}
