package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"ticketflow/internal/mailer"
	"ticketflow/internal/models"
	"ticketflow/internal/repositories"
	"ticketflow/internal/reqctx"
	"ticketflow/internal/security"
)

// MemberStore es el acceso a usuarios que necesita MembershipService.
type MemberStore interface {
	FindByID(ctx context.Context, id int64) (*models.User, error)
	FindByEmail(ctx context.Context, email string) (*models.User, error)
	ListByOrganization(ctx context.Context, orgID int64, limit, offset int) ([]*models.User, int, error)
	UpdateRole(ctx context.Context, id int64, role models.Role) error
	SetActive(ctx context.Context, id int64, active bool) error
}

// InvitationStore es el acceso a invitaciones que necesita MembershipService.
type InvitationStore interface {
	Replace(ctx context.Context, inv *models.Invitation) error
	FindPendingByTokenHash(ctx context.Context, tokenHash string, now time.Time) (*models.Invitation, error)
	Accept(ctx context.Context, invitationID int64, u *models.User, now time.Time) error
}

// MembershipOptions son los parámetros de MembershipService.
type MembershipOptions struct {
	// BaseURL es la URL pública de la aplicación (por ejemplo https://tickets.example.com),
	// usada para construir el enlace de invitación.
	BaseURL       string
	InvitationTTL time.Duration
	// Now devuelve la hora actual. Por defecto time.Now.
	Now    func() time.Time
	Logger *slog.Logger
}

// MembershipService gestiona los usuarios de una organización: listado,
// invitaciones, cambio de rol y desactivación. El administrador global actúa
// sobre cualquier organización y el de organización solo sobre la suya.
type MembershipService struct {
	users       MemberStore
	orgs        OrganizationStore
	invitations InvitationStore
	hasher      PasswordHasher
	mail        mailer.Mailer
	opts        MembershipOptions
	audit       Auditor
	notifier    InvitationNotifier
}

// WithAudit hace que el servicio registre en la auditoría las invitaciones, los
// cambios de rol y las desactivaciones y reactivaciones. Devuelve el propio servicio.
func (s *MembershipService) WithAudit(a Auditor) *MembershipService {
	s.audit = a
	return s
}

// WithNotifier hace que el servicio deje constancia de cada invitación enviada
// en las notificaciones de la persona invitada. Devuelve el propio servicio.
func (s *MembershipService) WithNotifier(n InvitationNotifier) *MembershipService {
	s.notifier = n
	return s
}

// NewMembershipService crea el servicio de miembros.
func NewMembershipService(users MemberStore, orgs OrganizationStore, invitations InvitationStore, hasher PasswordHasher, mail mailer.Mailer, opts MembershipOptions) (*MembershipService, error) {
	if opts.InvitationTTL <= 0 {
		return nil, errors.New("la vigencia de las invitaciones debe ser positiva")
	}
	opts.BaseURL = strings.TrimRight(opts.BaseURL, "/")
	if opts.BaseURL == "" {
		return nil, errors.New("falta la URL base de la aplicación")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &MembershipService{users: users, orgs: orgs, invitations: invitations, hasher: hasher, mail: mail, opts: opts, audit: nopAuditor{}}, nil
}

// organization carga la organización o devuelve ErrNotFound.
func (s *MembershipService) organization(ctx context.Context, orgID int64) (*models.Organization, error) {
	org, err := s.orgs.FindByID(ctx, orgID)
	if errors.Is(err, repositories.ErrNotFound) {
		return nil, ErrNotFound
	}
	return org, err
}

// member carga un usuario que pertenece a la organización. Un usuario de otra
// organización se trata como inexistente.
func (s *MembershipService) member(ctx context.Context, orgID, userID int64) (*models.User, error) {
	u, err := s.users.FindByID(ctx, userID)
	if errors.Is(err, repositories.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !u.BelongsTo(orgID) {
		return nil, ErrNotFound
	}
	return u, nil
}

// Organization devuelve la organización que el actor gestiona: cualquiera para
// el administrador global, solo la suya para el de organización.
func (s *MembershipService) Organization(ctx context.Context, actor *models.User, orgID int64) (*models.Organization, error) {
	if err := authorizeOrgManager(actor, orgID); err != nil {
		return nil, err
	}
	return s.organization(ctx, orgID)
}

// ListUsers devuelve una página de usuarios de la organización.
func (s *MembershipService) ListUsers(ctx context.Context, actor *models.User, orgID int64, limit, offset int) (*models.Page[*models.User], error) {
	if err := authorizeOrgManager(actor, orgID); err != nil {
		return nil, err
	}
	if _, err := s.organization(ctx, orgID); err != nil {
		return nil, err
	}
	limit, offset = normalizePage(limit, offset)
	items, total, err := s.users.ListByOrganization(ctx, orgID, limit, offset)
	if err != nil {
		return nil, err
	}
	return &models.Page[*models.User]{Items: items, Total: total, Limit: limit, Offset: offset}, nil
}

// Invite crea una invitación de un solo uso y envía el enlace por correo. Una
// invitación nueva al mismo correo anula las pendientes anteriores. No se puede
// invitar a un correo que ya tiene cuenta.
func (s *MembershipService) Invite(ctx context.Context, actor *models.User, orgID int64, email string, role models.Role) (*models.Invitation, error) {
	if err := authorizeOrgManager(actor, orgID); err != nil {
		return nil, err
	}
	org, err := s.organization(ctx, orgID)
	if err != nil {
		return nil, err
	}

	v := validation{}
	email = NormalizeEmail(email)
	if !validEmail(email) {
		v.add("email", msgEmailInvalid)
	}
	if !role.IsOrganizationRole() {
		v.add("role", msgRoleInvalid)
	}
	if err := v.err(); err != nil {
		return nil, err
	}
	if !org.Active {
		return nil, ErrOrganizationInactive
	}

	switch _, err := s.users.FindByEmail(ctx, email); {
	case err == nil:
		return nil, ErrEmailTaken
	case !errors.Is(err, repositories.ErrNotFound):
		return nil, err
	}

	token, err := security.NewToken()
	if err != nil {
		return nil, err
	}
	now := s.opts.Now().UTC()
	inv := &models.Invitation{
		OrganizationID: org.ID,
		Email:          email,
		Role:           role,
		InvitedBy:      actor.ID,
		TokenHash:      security.HashToken(token),
		CreatedAt:      now,
		ExpiresAt:      now.Add(s.opts.InvitationTTL),
	}
	if err := s.invitations.Replace(ctx, inv); err != nil {
		return nil, err
	}

	link := s.opts.BaseURL + "/app/invitations/accept?token=" + url.QueryEscape(token)
	msg := mailer.Message{
		To:      email,
		Subject: fmt.Sprintf("Invitación para unirte a %s en TicketFlow", org.Name),
		Body: fmt.Sprintf(
			"Hola,\n\n%s te ha invitado a unirte a la organización %q en TicketFlow con el rol de %s.\n\n"+
				"Para aceptar la invitación y crear tu cuenta, abre este enlace:\n%s\n\n"+
				"El enlace caduca el %s y solo puede usarse una vez.\n",
			actor.Name, org.Name, strings.ToLower(role.Label()), link,
			inv.ExpiresAt.Format("02/01/2006 15:04 MST")),
	}
	sendErr := s.mail.Send(ctx, msg)
	if sendErr != nil {
		s.opts.Logger.Error("no se pudo enviar la invitación",
			append([]any{"organization_id", org.ID, "error", sendErr}, reqctx.Attrs(ctx)...)...)
	}
	if s.notifier != nil {
		s.notifier.InvitationSent(ctx, actor, org, email, role, sendErr == nil)
	}
	// La invitación existe aunque el correo no haya salido, así que se audita siempre.
	s.audit.Record(ctx, AuditEntry{
		Actor: actor, OrganizationID: idPtr(org.ID), Action: models.ActionUserInvite,
		EntityType: models.EntityInvitation, EntityID: idPtr(inv.ID),
		Details: map[string]any{"email": email, "role": string(role), "mail_sent": sendErr == nil},
	})
	if sendErr != nil {
		return nil, ErrMailFailed
	}
	return inv, nil
}

// ChangeRole cambia el rol de un miembro de la organización. Nadie puede
// cambiar su propio rol.
func (s *MembershipService) ChangeRole(ctx context.Context, actor *models.User, orgID, userID int64, role models.Role) (*models.User, error) {
	if err := authorizeOrgManager(actor, orgID); err != nil {
		return nil, err
	}
	if actor.ID == userID {
		return nil, ErrSelfModification
	}
	target, err := s.member(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	if !role.IsOrganizationRole() {
		return nil, &ValidationError{Fields: map[string]string{"role": msgRoleInvalid}}
	}
	if err := s.users.UpdateRole(ctx, userID, role); err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if target.Role != role {
		s.audit.Record(ctx, AuditEntry{
			Actor: actor, OrganizationID: idPtr(orgID), Action: models.ActionUserRoleChange,
			EntityType: models.EntityUser, EntityID: idPtr(userID),
			Details: map[string]any{"email": target.Email, "from": string(target.Role), "to": string(role)},
		})
	}
	return s.users.FindByID(ctx, userID)
}

// Deactivate desactiva la cuenta de un miembro y revoca sus sesiones. Es
// idempotente. Nadie puede desactivar su propia cuenta.
func (s *MembershipService) Deactivate(ctx context.Context, actor *models.User, orgID, userID int64) (*models.User, error) {
	return s.setActive(ctx, actor, orgID, userID, false)
}

// Reactivate vuelve a activar la cuenta de un miembro.
func (s *MembershipService) Reactivate(ctx context.Context, actor *models.User, orgID, userID int64) (*models.User, error) {
	return s.setActive(ctx, actor, orgID, userID, true)
}

func (s *MembershipService) setActive(ctx context.Context, actor *models.User, orgID, userID int64, active bool) (*models.User, error) {
	if err := authorizeOrgManager(actor, orgID); err != nil {
		return nil, err
	}
	if actor.ID == userID {
		return nil, ErrSelfModification
	}
	target, err := s.member(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	if err := s.users.SetActive(ctx, userID, active); err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if target.Active != active { // repetir la operación no deja otra entrada
		action := models.ActionUserDeactivate
		if active {
			action = models.ActionUserReactivate
		}
		s.audit.Record(ctx, AuditEntry{
			Actor: actor, OrganizationID: idPtr(orgID), Action: action,
			EntityType: models.EntityUser, EntityID: idPtr(userID),
			Details: map[string]any{"email": target.Email, "role": string(target.Role)},
		})
	}
	return s.users.FindByID(ctx, userID)
}

// pendingInvitation devuelve la invitación y su organización si el token es
// válido y la organización sigue activa.
func (s *MembershipService) pendingInvitation(ctx context.Context, token string) (*models.Invitation, *models.Organization, error) {
	if token == "" {
		return nil, nil, ErrInvalidInvitation
	}
	inv, err := s.invitations.FindPendingByTokenHash(ctx, security.HashToken(token), s.opts.Now().UTC())
	if errors.Is(err, repositories.ErrNotFound) {
		return nil, nil, ErrInvalidInvitation
	}
	if err != nil {
		return nil, nil, err
	}
	org, err := s.orgs.FindByID(ctx, inv.OrganizationID)
	if err != nil {
		return nil, nil, err
	}
	if !org.Active {
		return nil, nil, ErrInvalidInvitation
	}
	return inv, org, nil
}

// InspectInvitation devuelve los datos de una invitación vigente para
// mostrarlos antes de aceptarla.
func (s *MembershipService) InspectInvitation(ctx context.Context, token string) (*models.InvitationInfo, error) {
	inv, org, err := s.pendingInvitation(ctx, token)
	if err != nil {
		return nil, err
	}
	return &models.InvitationInfo{Email: inv.Email, Role: inv.Role, OrganizationName: org.Name, ExpiresAt: inv.ExpiresAt}, nil
}

// AcceptInvitation crea la cuenta del invitado con el rol y la organización de
// la invitación, y consume el enlace. El enlace solo sirve una vez.
func (s *MembershipService) AcceptInvitation(ctx context.Context, token, name, password string) (*models.User, error) {
	inv, org, err := s.pendingInvitation(ctx, token)
	if err != nil {
		return nil, err
	}

	v := validation{}
	name, ok := validName(name)
	if !ok {
		v.add("name", msgNameInvalid)
	}
	if !validPassword(password) {
		v.add("password", msgPasswordInvalid)
	}
	if err := v.err(); err != nil {
		return nil, err
	}

	hash, err := s.hasher.Hash(password)
	if err != nil {
		return nil, fmt.Errorf("calcular hash de contraseña: %w", err)
	}
	now := s.opts.Now().UTC()
	orgID := org.ID
	user := &models.User{
		Email:              inv.Email,
		Name:               name,
		Role:               inv.Role,
		OrganizationID:     &orgID,
		Active:             true,
		OrganizationActive: true,
		PasswordHash:       hash,
		CreatedAt:          now,
	}
	if err := s.invitations.Accept(ctx, inv.ID, user, now); err != nil {
		switch {
		case errors.Is(err, repositories.ErrNotFound):
			return nil, ErrInvalidInvitation
		case errors.Is(err, repositories.ErrEmailTaken):
			return nil, ErrEmailTaken
		}
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{
		Actor: user, OrganizationID: idPtr(org.ID), Action: models.ActionInvitationAccept,
		EntityType: models.EntityUser, EntityID: idPtr(user.ID),
		Details: map[string]any{"role": string(inv.Role), "invited_by": inv.InvitedBy, "invitation_id": inv.ID},
	})
	return user, nil
}
