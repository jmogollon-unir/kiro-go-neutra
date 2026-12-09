package services

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"ticketflow/internal/database"
	"ticketflow/internal/mailer"
	"ticketflow/internal/models"
	"ticketflow/internal/repositories"
	"ticketflow/internal/security"
)

const (
	testTokenTTL = time.Hour
	testResetTTL = 15 * time.Minute

	testInviteTTL = 72 * time.Hour
)

var codeRE = regexp.MustCompile(`[A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5}`)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	db       *sql.DB
	svc      *AuthService
	orgs     *OrganizationService
	members  *MembershipService
	tickets  *TicketService
	orgRepo  *repositories.OrganizationRepository
	mail     *mailer.MemoryMailer
	clock    *fakeClock
	sessions *repositories.SessionRepository
	users    *repositories.UserRepository
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := database.OpenMemory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	hasher, err := security.NewHasher(1000)
	if err != nil {
		t.Fatal(err)
	}
	orgRepo := repositories.NewOrganizationRepository(db)
	e := &env{
		db:       db,
		orgRepo:  orgRepo,
		mail:     mailer.NewMemoryMailer(),
		clock:    &fakeClock{t: time.Date(2025, 3, 10, 12, 0, 0, 0, time.UTC)},
		sessions: repositories.NewSessionRepository(db),
		users:    repositories.NewUserRepository(db),
	}
	e.svc, err = NewAuthService(e.users, e.sessions, repositories.NewPasswordResetRepository(db), hasher, e.mail,
		AuthOptions{
			TokenTTL:     testTokenTTL,
			ResetCodeTTL: testResetTTL,
			Now:          e.clock.Now,
			Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
	if err != nil {
		t.Fatal(err)
	}
	e.orgs = NewOrganizationService(orgRepo, e.clock.Now)
	e.tickets = NewTicketService(repositories.NewTicketRepository(db), e.users, orgRepo, e.clock.Now)
	e.members, err = NewMembershipService(e.users, orgRepo, repositories.NewInvitationRepository(db), hasher, e.mail,
		MembershipOptions{
			BaseURL:       "https://tickets.example.com",
			InvitationTTL: testInviteTTL,
			Now:           e.clock.Now,
			Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) register(t *testing.T, email, password string) *models.User {
	t.Helper()
	u, err := e.svc.Register(context.Background(), RegisterInput{Email: email, Name: "Ana Pérez", Password: password})
	if err != nil {
		t.Fatalf("registrar %s: %v", email, err)
	}
	return u
}

// lastCode devuelve el código del último correo enviado a la dirección.
func (e *env) lastCode(t *testing.T, to string) string {
	t.Helper()
	msgs := e.mail.SentTo(to)
	if len(msgs) == 0 {
		t.Fatalf("no hay correos para %s", to)
	}
	code := codeRE.FindString(msgs[len(msgs)-1].Body)
	if code == "" {
		t.Fatalf("el correo no contiene un código: %q", msgs[len(msgs)-1].Body)
	}
	return code
}

func fieldsOf(t *testing.T, err error) map[string]string {
	t.Helper()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("se esperaba *ValidationError, got %T: %v", err, err)
	}
	return ve.Fields
}

func TestNewAuthServiceValidatesOptions(t *testing.T) {
	hasher, _ := security.NewHasher(1000)
	_, err := NewAuthService(nil, nil, nil, hasher, mailer.NewMemoryMailer(), AuthOptions{TokenTTL: 0, ResetCodeTTL: time.Minute})
	if err == nil {
		t.Error("se esperaba un error con TokenTTL = 0")
	}
	_, err = NewAuthService(nil, nil, nil, hasher, mailer.NewMemoryMailer(), AuthOptions{TokenTTL: time.Hour, ResetCodeTTL: -1})
	if err == nil {
		t.Error("se esperaba un error con ResetCodeTTL negativo")
	}
}

func TestRegisterCreatesCustomerWithNormalizedData(t *testing.T) {
	e := newEnv(t)
	u, err := e.svc.Register(context.Background(), RegisterInput{
		Email: "  Ana.Perez@Example.COM ", Name: "  Ana Pérez  ", Password: "contraseña-segura",
	})
	if err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 || u.Email != "ana.perez@example.com" || u.Name != "Ana Pérez" || u.Role != models.RoleCustomer {
		t.Errorf("usuario inesperado: %+v", u)
	}
	if u.PasswordHash == "" || strings.Contains(u.PasswordHash, "contraseña-segura") {
		t.Errorf("hash de contraseña incorrecto: %q", u.PasswordHash)
	}
	if !u.CreatedAt.Equal(e.clock.Now()) {
		t.Errorf("CreatedAt = %v", u.CreatedAt)
	}
}

func TestRegisterValidation(t *testing.T) {
	e := newEnv(t)
	long := strings.Repeat("a", 101)
	cases := []struct {
		name  string
		in    RegisterInput
		field string
	}{
		{"correo vacío", RegisterInput{"", "Ana", "contraseña1"}, "email"},
		{"correo sin arroba", RegisterInput{"ana.example.com", "Ana", "contraseña1"}, "email"},
		{"correo sin dominio con punto", RegisterInput{"ana@localhost", "Ana", "contraseña1"}, "email"},
		{"correo con nombre visible", RegisterInput{"Ana <ana@example.com>", "Ana", "contraseña1"}, "email"},
		{"correo con varias direcciones", RegisterInput{"a@example.com, b@example.com", "Ana", "contraseña1"}, "email"},
		{"correo demasiado largo", RegisterInput{strings.Repeat("a", 250) + "@example.com", "Ana", "contraseña1"}, "email"},
		{"nombre vacío", RegisterInput{"ana@example.com", "   ", "contraseña1"}, "name"},
		{"nombre demasiado largo", RegisterInput{"ana@example.com", long, "contraseña1"}, "name"},
		{"nombre con salto de línea", RegisterInput{"ana@example.com", "Ana\nPérez", "contraseña1"}, "name"},
		{"contraseña corta", RegisterInput{"ana@example.com", "Ana", "corta"}, "password"},
		{"contraseña demasiado larga", RegisterInput{"ana@example.com", "Ana", strings.Repeat("x", 129)}, "password"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := e.svc.Register(context.Background(), c.in)
			if _, ok := fieldsOf(t, err)[c.field]; !ok {
				t.Errorf("se esperaba error en el campo %q, got %v", c.field, err)
			}
		})
	}
}

func TestRegisterReportsAllInvalidFields(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.Register(context.Background(), RegisterInput{})
	f := fieldsOf(t, err)
	for _, k := range []string{"email", "name", "password"} {
		if f[k] == "" {
			t.Errorf("falta el error del campo %s: %v", k, f)
		}
	}
	if !strings.Contains(err.Error(), "email:") {
		t.Errorf("Error() debe listar los campos: %q", err.Error())
	}
}

func TestRegisterAcceptsBoundaryPasswords(t *testing.T) {
	e := newEnv(t)
	e.register(t, "min@example.com", strings.Repeat("x", 8))
	e.register(t, "max@example.com", strings.Repeat("ñ", 128))
}

func TestRegisterDuplicateEmailIsCaseInsensitive(t *testing.T) {
	e := newEnv(t)
	e.register(t, "ana@example.com", "contraseña1")
	_, err := e.svc.Register(context.Background(), RegisterInput{Email: "ANA@example.com", Name: "Otra", Password: "contraseña2"})
	if !errors.Is(err, ErrEmailTaken) {
		t.Errorf("got %v, want ErrEmailTaken", err)
	}
}

func TestCreateUserRejectsInvalidRoleAndAcceptsAllRoles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, err := e.svc.CreateUser(ctx, CreateUserInput{Email: "a@example.com", Name: "A", Password: "contraseña1", Role: "root"})
	if fieldsOf(t, err)["role"] == "" {
		t.Error("se esperaba un error de rol")
	}
	org, err := e.orgs.CreateOrganization(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	for i, role := range []models.Role{models.RoleGlobalAdmin, models.RoleOrgAdmin, models.RoleAgent, models.RoleCustomer} {
		email := string(rune('a'+i)) + "@example.com"
		in := CreateUserInput{Email: email, Name: "X", Password: "contraseña1", Role: role}
		if role != models.RoleGlobalAdmin {
			in.OrganizationID = &org.ID
		}
		u, err := e.svc.CreateUser(ctx, in)
		if err != nil || u.Role != role || !u.Active {
			t.Errorf("rol %s: (%+v, %v)", role, u, err)
		}
	}
}

func TestLoginSuccessIssuesTokenWithExpiry(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	reg := e.register(t, "ana@example.com", "contraseña1")

	res, err := e.svc.Login(ctx, " ANA@example.com ", "contraseña1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Token == "" || res.User.ID != reg.ID {
		t.Errorf("resultado inesperado: %+v", res)
	}
	if want := e.clock.Now().Add(testTokenTTL); !res.ExpiresAt.Equal(want) {
		t.Errorf("ExpiresAt = %v, want %v", res.ExpiresAt, want)
	}

	// El token no se guarda en claro.
	if _, err := e.sessions.FindUserByTokenHash(ctx, res.Token, e.clock.Now()); !errors.Is(err, repositories.ErrNotFound) {
		t.Error("el token en claro no debe coincidir con lo almacenado")
	}
	if _, err := e.sessions.FindUserByTokenHash(ctx, security.HashToken(res.Token), e.clock.Now()); err != nil {
		t.Errorf("el hash del token debe estar almacenado: %v", err)
	}
}

func TestLoginFailuresAreIndistinguishable(t *testing.T) {
	e := newEnv(t)
	e.register(t, "ana@example.com", "contraseña1")

	for _, c := range []struct{ email, password string }{
		{"ana@example.com", "incorrecta"},
		{"nadie@example.com", "contraseña1"},
		{"", ""},
		{"ana@example.com", ""},
	} {
		_, err := e.svc.Login(context.Background(), c.email, c.password)
		if !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("Login(%q, %q) = %v, want ErrInvalidCredentials", c.email, c.password, err)
		}
	}
}

func TestLoginIssuesDistinctTokensPerSession(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña1")
	a, _ := e.svc.Login(ctx, "ana@example.com", "contraseña1")
	b, _ := e.svc.Login(ctx, "ana@example.com", "contraseña1")
	if a.Token == b.Token {
		t.Fatal("dos inicios de sesión devolvieron el mismo token")
	}
	for _, tok := range []string{a.Token, b.Token} {
		if _, err := e.svc.Authenticate(ctx, tok); err != nil {
			t.Errorf("ambos tokens deben ser válidos a la vez: %v", err)
		}
	}
}

func TestAuthenticate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	reg := e.register(t, "ana@example.com", "contraseña1")
	res, _ := e.svc.Login(ctx, "ana@example.com", "contraseña1")

	u, err := e.svc.Authenticate(ctx, res.Token)
	if err != nil || u.ID != reg.ID || u.Email != "ana@example.com" {
		t.Fatalf("Authenticate = (%+v, %v)", u, err)
	}
	for _, bad := range []string{"", "token-inventado", res.Token + "x"} {
		if _, err := e.svc.Authenticate(ctx, bad); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("Authenticate(%q) = %v, want ErrInvalidToken", bad, err)
		}
	}
}

func TestTokenExpires(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña1")
	res, _ := e.svc.Login(ctx, "ana@example.com", "contraseña1")

	e.clock.Advance(testTokenTTL - time.Second)
	if _, err := e.svc.Authenticate(ctx, res.Token); err != nil {
		t.Fatalf("el token debe seguir vigente un segundo antes de expirar: %v", err)
	}
	e.clock.Advance(time.Second)
	if _, err := e.svc.Authenticate(ctx, res.Token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("en el instante de expiración: got %v, want ErrInvalidToken", err)
	}
}

func TestLoginPurgesExpiredSessions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	reg := e.register(t, "ana@example.com", "contraseña1")
	_, _ = e.svc.Login(ctx, "ana@example.com", "contraseña1")
	_, _ = e.svc.Login(ctx, "ana@example.com", "contraseña1")

	e.clock.Advance(2 * testTokenTTL)
	_, _ = e.svc.Login(ctx, "ana@example.com", "contraseña1")

	if n, _ := e.sessions.CountByUser(ctx, reg.ID); n != 1 {
		t.Errorf("tras el último inicio de sesión debe quedar 1 sesión, hay %d", n)
	}
}

func TestLogoutInvalidatesOnlyThatToken(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña1")
	a, _ := e.svc.Login(ctx, "ana@example.com", "contraseña1")
	b, _ := e.svc.Login(ctx, "ana@example.com", "contraseña1")

	if err := e.svc.Logout(ctx, a.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, a.Token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("el token cerrado sigue activo: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, b.Token); err != nil {
		t.Errorf("el otro token debe seguir activo: %v", err)
	}
	if err := e.svc.Logout(ctx, a.Token); err != nil {
		t.Errorf("Logout repetido debe ser idempotente: %v", err)
	}
	if err := e.svc.Logout(ctx, ""); err != nil {
		t.Errorf("Logout con token vacío: %v", err)
	}
}

func TestRequestPasswordResetSendsCodeByEmail(t *testing.T) {
	e := newEnv(t)
	e.register(t, "ana@example.com", "contraseña1")

	if err := e.svc.RequestPasswordReset(context.Background(), " ANA@example.com "); err != nil {
		t.Fatal(err)
	}
	msgs := e.mail.Sent()
	if len(msgs) != 1 {
		t.Fatalf("se esperaba 1 correo, hay %d", len(msgs))
	}
	m := msgs[0]
	if m.To != "ana@example.com" || m.Subject == "" || !strings.Contains(m.Body, "15 minutos") {
		t.Errorf("correo inesperado: %+v", m)
	}
	if codeRE.FindString(m.Body) == "" {
		t.Errorf("el correo no contiene un código: %q", m.Body)
	}
}

func TestRequestPasswordResetUnknownEmailSendsNothingAndSucceeds(t *testing.T) {
	e := newEnv(t)
	if err := e.svc.RequestPasswordReset(context.Background(), "nadie@example.com"); err != nil {
		t.Errorf("no debe revelar si el correo existe: %v", err)
	}
	if n := len(e.mail.Sent()); n != 0 {
		t.Errorf("se enviaron %d correos a una cuenta inexistente", n)
	}
}

func TestRequestPasswordResetRejectsMalformedEmail(t *testing.T) {
	e := newEnv(t)
	err := e.svc.RequestPasswordReset(context.Background(), "esto-no-es-un-correo")
	if fieldsOf(t, err)["email"] == "" {
		t.Error("se esperaba un error en el campo email")
	}
}

type failingMailer struct{}

func (failingMailer) Send(context.Context, mailer.Message) error { return errors.New("smtp caído") }

func TestRequestPasswordResetMailFailureIsNotExposed(t *testing.T) {
	e := newEnv(t)
	e.register(t, "ana@example.com", "contraseña1")
	e.svc.mail = failingMailer{}
	if err := e.svc.RequestPasswordReset(context.Background(), "ana@example.com"); err != nil {
		t.Errorf("un fallo de envío no debe distinguir cuentas existentes: %v", err)
	}
}

func TestResetPasswordFullFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña-vieja")
	old, _ := e.svc.Login(ctx, "ana@example.com", "contraseña-vieja")

	if err := e.svc.RequestPasswordReset(ctx, "ana@example.com"); err != nil {
		t.Fatal(err)
	}
	code := e.lastCode(t, "ana@example.com")

	if err := e.svc.ResetPassword(ctx, "ana@example.com", code, "contraseña-nueva"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Login(ctx, "ana@example.com", "contraseña-nueva"); err != nil {
		t.Errorf("la contraseña nueva debe funcionar: %v", err)
	}
	if _, err := e.svc.Login(ctx, "ana@example.com", "contraseña-vieja"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("la contraseña vieja no debe funcionar: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, old.Token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("las sesiones anteriores deben revocarse: %v", err)
	}
}

func TestResetCodeIsSingleUse(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña-vieja")
	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	code := e.lastCode(t, "ana@example.com")

	if err := e.svc.ResetPassword(ctx, "ana@example.com", code, "primera-nueva"); err != nil {
		t.Fatal(err)
	}
	err := e.svc.ResetPassword(ctx, "ana@example.com", code, "segunda-nueva")
	if !errors.Is(err, ErrInvalidResetCode) {
		t.Errorf("segundo uso: got %v, want ErrInvalidResetCode", err)
	}
	if _, err := e.svc.Login(ctx, "ana@example.com", "primera-nueva"); err != nil {
		t.Errorf("la contraseña debe seguir siendo la primera: %v", err)
	}
	if _, err := e.svc.Login(ctx, "ana@example.com", "segunda-nueva"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("el segundo uso cambió la contraseña: %v", err)
	}
}

func TestResetCodeAcceptsLowercaseAndNoDash(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña-vieja")
	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	code := e.lastCode(t, "ana@example.com")

	typed := strings.ToLower(strings.ReplaceAll(code, "-", " "))
	if err := e.svc.ResetPassword(ctx, "ANA@example.com", typed, "contraseña-nueva"); err != nil {
		t.Errorf("el código escrito a mano debe aceptarse: %v", err)
	}
}

func TestResetCodeExpires(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña-vieja")
	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	code := e.lastCode(t, "ana@example.com")

	e.clock.Advance(testResetTTL)
	err := e.svc.ResetPassword(ctx, "ana@example.com", code, "contraseña-nueva")
	if !errors.Is(err, ErrInvalidResetCode) {
		t.Errorf("got %v, want ErrInvalidResetCode", err)
	}
	if _, err := e.svc.Login(ctx, "ana@example.com", "contraseña-vieja"); err != nil {
		t.Errorf("un código expirado no debe cambiar la contraseña: %v", err)
	}
}

func TestResetCodeStillValidJustBeforeExpiry(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña-vieja")
	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	code := e.lastCode(t, "ana@example.com")

	e.clock.Advance(testResetTTL - time.Second)
	if err := e.svc.ResetPassword(ctx, "ana@example.com", code, "contraseña-nueva"); err != nil {
		t.Errorf("el código debe valer hasta el último segundo: %v", err)
	}
}

func TestNewResetRequestInvalidatesPreviousCode(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña-vieja")

	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	first := e.lastCode(t, "ana@example.com")
	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	second := e.lastCode(t, "ana@example.com")
	if first == second {
		t.Fatal("dos solicitudes generaron el mismo código")
	}

	if err := e.svc.ResetPassword(ctx, "ana@example.com", first, "contraseña-nueva"); !errors.Is(err, ErrInvalidResetCode) {
		t.Errorf("el código anterior debe quedar invalidado: %v", err)
	}
	if err := e.svc.ResetPassword(ctx, "ana@example.com", second, "contraseña-nueva"); err != nil {
		t.Errorf("el código nuevo debe funcionar: %v", err)
	}
}

func TestResetCodeLockedAfterTooManyWrongAttempts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña-vieja")
	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	code := e.lastCode(t, "ana@example.com")

	for i := range DefaultMaxResetAttempts {
		err := e.svc.ResetPassword(ctx, "ana@example.com", "AAAAA-AAAAA", "contraseña-nueva")
		if !errors.Is(err, ErrInvalidResetCode) {
			t.Fatalf("intento %d: got %v", i+1, err)
		}
	}
	// Con los intentos agotados, ni siquiera el código correcto sirve.
	if err := e.svc.ResetPassword(ctx, "ana@example.com", code, "contraseña-nueva"); !errors.Is(err, ErrInvalidResetCode) {
		t.Errorf("código bloqueado: got %v, want ErrInvalidResetCode", err)
	}
	if _, err := e.svc.Login(ctx, "ana@example.com", "contraseña-vieja"); err != nil {
		t.Errorf("la contraseña no debe haber cambiado: %v", err)
	}

	// Pedir un código nuevo restablece el contador.
	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	fresh := e.lastCode(t, "ana@example.com")
	if err := e.svc.ResetPassword(ctx, "ana@example.com", fresh, "contraseña-nueva"); err != nil {
		t.Errorf("un código nuevo debe funcionar: %v", err)
	}
}

func TestResetPasswordWrongCodeKeepsCorrectCodeUsableWithinLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña-vieja")
	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	code := e.lastCode(t, "ana@example.com")

	if err := e.svc.ResetPassword(ctx, "ana@example.com", "AAAAA-AAAAA", "contraseña-nueva"); !errors.Is(err, ErrInvalidResetCode) {
		t.Fatal(err)
	}
	if err := e.svc.ResetPassword(ctx, "ana@example.com", code, "contraseña-nueva"); err != nil {
		t.Errorf("un fallo aislado no debe bloquear el código: %v", err)
	}
}

func TestResetPasswordCodeIsBoundToEmail(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña-ana")
	e.register(t, "luis@example.com", "contraseña-luis")
	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	code := e.lastCode(t, "ana@example.com")

	// El código de Ana no sirve para la cuenta de Luis, ni para una inexistente.
	for _, email := range []string{"luis@example.com", "nadie@example.com"} {
		if err := e.svc.ResetPassword(ctx, email, code, "contraseña-nueva"); !errors.Is(err, ErrInvalidResetCode) {
			t.Errorf("%s: got %v, want ErrInvalidResetCode", email, err)
		}
	}
	if _, err := e.svc.Login(ctx, "luis@example.com", "contraseña-luis"); err != nil {
		t.Errorf("la cuenta de Luis no debe cambiar: %v", err)
	}
}

func TestResetPasswordValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña-vieja")
	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	code := e.lastCode(t, "ana@example.com")

	err := e.svc.ResetPassword(ctx, "", "", "corta")
	f := fieldsOf(t, err)
	for _, k := range []string{"email", "code", "new_password"} {
		if f[k] == "" {
			t.Errorf("falta el error del campo %s: %v", k, f)
		}
	}

	// Una contraseña nueva inválida no gasta el código.
	if err := e.svc.ResetPassword(ctx, "ana@example.com", code, "corta"); fieldsOf(t, err)["new_password"] == "" {
		t.Error("se esperaba un error de new_password")
	}
	if err := e.svc.ResetPassword(ctx, "ana@example.com", code, "contraseña-nueva"); err != nil {
		t.Errorf("el código debe seguir siendo válido: %v", err)
	}
}

func TestResetPasswordConcurrentUseConsumesCodeOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "ana@example.com", "contraseña-vieja")
	_ = e.svc.RequestPasswordReset(ctx, "ana@example.com")
	code := e.lastCode(t, "ana@example.com")

	const n = 5
	results := make(chan error, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- e.svc.ResetPassword(ctx, "ana@example.com", code, "contraseña-nueva")
		}()
	}
	wg.Wait()
	close(results)

	success := 0
	for err := range results {
		switch {
		case err == nil:
			success++
		case !errors.Is(err, ErrInvalidResetCode):
			t.Errorf("error inesperado: %v", err)
		}
	}
	if success != 1 {
		t.Errorf("el código se consumió %d veces, se esperaba 1", success)
	}
}
