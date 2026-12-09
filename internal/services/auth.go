package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"ticketflow/internal/mailer"
	"ticketflow/internal/models"
	"ticketflow/internal/repositories"
	"ticketflow/internal/reqctx"
	"ticketflow/internal/security"
)

// DefaultMaxResetAttempts es el número de intentos permitidos por código de recuperación.
const DefaultMaxResetAttempts = 5

// UserStore es el acceso a usuarios que necesita AuthService.
type UserStore interface {
	Create(ctx context.Context, u *models.User) error
	FindByEmail(ctx context.Context, email string) (*models.User, error)
}

// SessionStore es el acceso a sesiones que necesita AuthService.
type SessionStore interface {
	Create(ctx context.Context, s *models.Session) error
	FindUserByTokenHash(ctx context.Context, tokenHash string, now time.Time) (*models.User, error)
	DeleteByTokenHash(ctx context.Context, tokenHash string) error
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
}

// ResetStore es el acceso a códigos de recuperación que necesita AuthService.
type ResetStore interface {
	Replace(ctx context.Context, pr *models.PasswordReset) error
	FindActiveByUser(ctx context.Context, userID int64, now time.Time) (*models.PasswordReset, error)
	ConsumeAttempt(ctx context.Context, id int64, maxAttempts int) (bool, error)
	Complete(ctx context.Context, resetID, userID int64, newPasswordHash string, now time.Time) error
}

// PasswordHasher calcula y verifica hashes de contraseña.
type PasswordHasher interface {
	Hash(password string) (string, error)
	Verify(password, stored string) (bool, error)
}

// AuthOptions son los parámetros de AuthService.
type AuthOptions struct {
	TokenTTL         time.Duration
	ResetCodeTTL     time.Duration
	MaxResetAttempts int
	// Now devuelve la hora actual. Por defecto time.Now; se inyecta en las pruebas.
	Now    func() time.Time
	Logger *slog.Logger
}

// AuthService implementa registro, sesiones y recuperación de contraseña.
type AuthService struct {
	users    UserStore
	sessions SessionStore
	resets   ResetStore
	hasher   PasswordHasher
	mail     mailer.Mailer
	opts     AuthOptions
	audit    Auditor
	// dummyHash se verifica cuando el correo no existe, para que el inicio de
	// sesión tarde lo mismo exista o no la cuenta.
	dummyHash string
}

// NewAuthService crea el servicio de autenticación.
func NewAuthService(users UserStore, sessions SessionStore, resets ResetStore, hasher PasswordHasher, mail mailer.Mailer, opts AuthOptions) (*AuthService, error) {
	if opts.TokenTTL <= 0 || opts.ResetCodeTTL <= 0 {
		return nil, errors.New("las vigencias del token y del código deben ser positivas")
	}
	if opts.MaxResetAttempts <= 0 {
		opts.MaxResetAttempts = DefaultMaxResetAttempts
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	dummy, err := hasher.Hash("ticketflow-dummy-password")
	if err != nil {
		return nil, fmt.Errorf("preparar hash de referencia: %w", err)
	}
	return &AuthService{
		users: users, sessions: sessions, resets: resets,
		hasher: hasher, mail: mail, opts: opts, audit: nopAuditor{}, dummyHash: dummy,
	}, nil
}

// WithAudit hace que el servicio registre en la auditoría los registros, los
// inicios y cierres de sesión y los cambios de contraseña. Devuelve el propio servicio.
func (s *AuthService) WithAudit(a Auditor) *AuthService {
	s.audit = a
	return s
}

// warnLogin escribe en el log un inicio de sesión fallido. Nunca incluye el
// correo escrito: con frecuencia es una contraseña pegada en el campo equivocado.
func (s *AuthService) warnLogin(ctx context.Context, reason string, userID int64) {
	attrs := []any{"reason", reason}
	if userID != 0 {
		attrs = append(attrs, "user_id", userID)
	}
	s.opts.Logger.Warn("inicio de sesión fallido", append(attrs, reqctx.Attrs(ctx)...)...)
}

// RegisterInput son los datos del registro de un cliente.
type RegisterInput struct {
	Email    string
	Name     string
	Password string
}

// CreateUserInput son los datos para crear una cuenta con un rol concreto.
type CreateUserInput struct {
	Email    string
	Name     string
	Password string
	Role     models.Role
	// OrganizationID es la organización a la que pertenece. Debe ser nil para
	// el administrador global y es obligatoria para el administrador de
	// organización y el agente.
	OrganizationID *int64
}

// LoginResult es el resultado de un inicio de sesión correcto.
type LoginResult struct {
	Token     string
	ExpiresAt time.Time
	User      *models.User
}

// Register crea una cuenta de cliente. El rol no es configurable desde el registro.
func (s *AuthService) Register(ctx context.Context, in RegisterInput) (*models.User, error) {
	u, err := s.CreateUser(ctx, CreateUserInput{
		Email: in.Email, Name: in.Name, Password: in.Password, Role: models.RoleCustomer,
	})
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{Actor: u, OrganizationID: u.OrganizationID, Action: models.ActionRegister})
	return u, nil
}

// CreateUser valida los datos y crea una cuenta con el rol indicado. Los
// handlers públicos no deben pasar un rol recibido del cliente; lo usan el
// registro (siempre cliente) y la carga de datos de prueba.
func (s *AuthService) CreateUser(ctx context.Context, in CreateUserInput) (*models.User, error) {
	v := validation{}
	email := NormalizeEmail(in.Email)
	if !validEmail(email) {
		v.add("email", msgEmailInvalid)
	}
	name, ok := validName(in.Name)
	if !ok {
		v.add("name", msgNameInvalid)
	}
	if !validPassword(in.Password) {
		v.add("password", msgPasswordInvalid)
	}
	switch {
	case !in.Role.Valid():
		v.add("role", "rol no válido")
	case in.Role == models.RoleGlobalAdmin && in.OrganizationID != nil:
		v.add("organization", "el administrador global no pertenece a ninguna organización")
	case in.Role.RequiresOrganization() && in.OrganizationID == nil:
		v.add("organization", "este rol requiere una organización")
	}
	if err := v.err(); err != nil {
		return nil, err
	}

	hash, err := s.hasher.Hash(in.Password)
	if err != nil {
		return nil, fmt.Errorf("calcular hash de contraseña: %w", err)
	}
	u := &models.User{
		Email:              email,
		Name:               name,
		Role:               in.Role,
		OrganizationID:     in.OrganizationID,
		Active:             true,
		OrganizationActive: true,
		PasswordHash:       hash,
		CreatedAt:          s.opts.Now().UTC(),
	}
	if err := s.users.Create(ctx, u); err != nil {
		if errors.Is(err, repositories.ErrEmailTaken) {
			return nil, ErrEmailTaken
		}
		return nil, err
	}
	return u, nil
}

// Login valida las credenciales y emite un token de acceso con vigencia limitada.
func (s *AuthService) Login(ctx context.Context, email, password string) (*LoginResult, error) {
	email = NormalizeEmail(email)

	user, err := s.users.FindByEmail(ctx, email)
	if err != nil {
		if !errors.Is(err, repositories.ErrNotFound) {
			return nil, err
		}
		// Se gasta el mismo tiempo que con una cuenta real.
		_, _ = s.hasher.Verify(password, s.dummyHash)
		s.warnLogin(ctx, "unknown_account", 0)
		return nil, ErrInvalidCredentials
	}
	match, err := s.hasher.Verify(password, user.PasswordHash)
	if err != nil {
		return nil, fmt.Errorf("verificar contraseña: %w", err)
	}
	if !match {
		s.warnLogin(ctx, "wrong_password", user.ID)
		return nil, ErrInvalidCredentials
	}
	// Solo quien conoce la contraseña llega a saber que la cuenta está desactivada.
	if !user.CanSignIn() {
		s.warnLogin(ctx, "account_disabled", user.ID)
		return nil, ErrAccountDisabled
	}

	token, err := security.NewToken()
	if err != nil {
		return nil, err
	}
	now := s.opts.Now().UTC()
	session := &models.Session{
		UserID:    user.ID,
		TokenHash: security.HashToken(token),
		CreatedAt: now,
		ExpiresAt: now.Add(s.opts.TokenTTL),
	}
	if err := s.sessions.Create(ctx, session); err != nil {
		return nil, err
	}
	if _, err := s.sessions.DeleteExpired(ctx, now); err != nil {
		s.opts.Logger.Warn("no se pudieron limpiar las sesiones expiradas", "error", err)
	}
	s.audit.Record(ctx, AuditEntry{Actor: user, OrganizationID: user.OrganizationID, Action: models.ActionLogin})
	return &LoginResult{Token: token, ExpiresAt: session.ExpiresAt, User: user}, nil
}

// Authenticate devuelve el usuario dueño de un token vigente.
func (s *AuthService) Authenticate(ctx context.Context, token string) (*models.User, error) {
	if token == "" {
		return nil, ErrInvalidToken
	}
	user, err := s.sessions.FindUserByTokenHash(ctx, security.HashToken(token), s.opts.Now().UTC())
	if err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}
	return user, nil
}

// Logout invalida el token. Es idempotente: cerrar una sesión ya cerrada no es un error.
func (s *AuthService) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	hash := security.HashToken(token)
	// Se identifica al usuario antes de borrar la sesión, para poder auditarlo.
	// Un token desconocido o caducado no deja entrada: no hay nadie a quien atribuirla.
	user, err := s.sessions.FindUserByTokenHash(ctx, hash, s.opts.Now().UTC())
	if err != nil && !errors.Is(err, repositories.ErrNotFound) {
		return err
	}
	if err := s.sessions.DeleteByTokenHash(ctx, hash); err != nil {
		return err
	}
	if user != nil {
		s.audit.Record(ctx, AuditEntry{Actor: user, OrganizationID: user.OrganizationID, Action: models.ActionLogout})
	}
	return nil
}

// RequestPasswordReset genera un código de recuperación y lo envía por correo.
// Devuelve nil aunque el correo no exista, para no revelar qué cuentas hay.
// Un código nuevo invalida los anteriores del mismo usuario.
func (s *AuthService) RequestPasswordReset(ctx context.Context, email string) error {
	email = NormalizeEmail(email)
	if !validEmail(email) {
		return &ValidationError{Fields: map[string]string{"email": msgEmailInvalid}}
	}

	user, err := s.users.FindByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return nil
		}
		return err
	}
	if !user.CanSignIn() {
		// Misma respuesta que para una cuenta inexistente.
		return nil
	}

	code, err := security.NewResetCode()
	if err != nil {
		return err
	}
	now := s.opts.Now().UTC()
	reset := &models.PasswordReset{
		UserID:    user.ID,
		CodeHash:  security.HashToken(security.NormalizeResetCode(code)),
		CreatedAt: now,
		ExpiresAt: now.Add(s.opts.ResetCodeTTL),
	}
	if err := s.resets.Replace(ctx, reset); err != nil {
		return err
	}

	msg := mailer.Message{
		To:      user.Email,
		Subject: "Código para restablecer tu contraseña de TicketFlow",
		Body: fmt.Sprintf(
			"Hola %s,\n\nTu código para restablecer la contraseña es: %s\n\n"+
				"Caduca en %d minutos y solo puede usarse una vez. "+
				"Si no lo has solicitado, ignora este mensaje.\n",
			user.Name, code, int(s.opts.ResetCodeTTL.Minutes())),
	}
	if err := s.mail.Send(ctx, msg); err != nil {
		// No se propaga: la respuesta sería distinta para cuentas existentes.
		s.opts.Logger.Error("no se pudo enviar el correo de recuperación", "user_id", user.ID, "error", err)
	}
	return nil
}

// ResetPassword cambia la contraseña con un código de recuperación. El código
// se consume al usarse y todas las sesiones del usuario quedan revocadas.
func (s *AuthService) ResetPassword(ctx context.Context, email, code, newPassword string) error {
	v := validation{}
	email = NormalizeEmail(email)
	if !validEmail(email) {
		v.add("email", msgEmailInvalid)
	}
	code = security.NormalizeResetCode(code)
	if code == "" {
		v.add("code", "indica el código recibido por correo")
	}
	if !validPassword(newPassword) {
		v.add("new_password", msgPasswordInvalid)
	}
	if err := v.err(); err != nil {
		return err
	}

	user, err := s.users.FindByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return ErrInvalidResetCode
		}
		return err
	}
	if !user.CanSignIn() {
		return ErrInvalidResetCode
	}
	now := s.opts.Now().UTC()
	reset, err := s.resets.FindActiveByUser(ctx, user.ID, now)
	if err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return ErrInvalidResetCode
		}
		return err
	}

	// Cada comprobación cuenta como intento, sea correcta o no.
	allowed, err := s.resets.ConsumeAttempt(ctx, reset.ID, s.opts.MaxResetAttempts)
	if err != nil {
		return err
	}
	if !allowed || !security.EqualHashes(reset.CodeHash, security.HashToken(code)) {
		return ErrInvalidResetCode
	}

	hash, err := s.hasher.Hash(newPassword)
	if err != nil {
		return fmt.Errorf("calcular hash de contraseña: %w", err)
	}
	if err := s.resets.Complete(ctx, reset.ID, user.ID, hash, now); err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return ErrInvalidResetCode
		}
		return err
	}
	// Se revocaron todas las sesiones del usuario: es una acción de seguridad relevante.
	s.audit.Record(ctx, AuditEntry{
		Actor: user, OrganizationID: user.OrganizationID, Action: models.ActionPasswordReset,
		Details: map[string]any{"sessions_revoked": true},
	})
	return nil
}
