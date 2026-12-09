package services

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ticketflow/internal/models"
	"ticketflow/internal/repositories"
)

const maxOrgNameLen = 100

// OrganizationStore es el acceso a organizaciones que necesitan los servicios.
type OrganizationStore interface {
	Create(ctx context.Context, o *models.Organization) error
	FindByID(ctx context.Context, id int64) (*models.Organization, error)
	List(ctx context.Context, limit, offset int) ([]*models.Organization, int, error)
	Deactivate(ctx context.Context, id int64) error
}

// OrganizationService gestiona las organizaciones. Todas las operaciones con
// actor están reservadas al administrador global.
type OrganizationService struct {
	orgs  OrganizationStore
	now   func() time.Time
	audit Auditor
}

// NewOrganizationService crea el servicio. Si now es nil usa time.Now.
func NewOrganizationService(orgs OrganizationStore, now func() time.Time) *OrganizationService {
	if now == nil {
		now = time.Now
	}
	return &OrganizationService{orgs: orgs, now: now, audit: nopAuditor{}}
}

// WithAudit hace que el servicio registre en la auditoría la creación y la
// desactivación de organizaciones. Devuelve el propio servicio.
func (s *OrganizationService) WithAudit(a Auditor) *OrganizationService {
	s.audit = a
	return s
}

// Create crea una organización activa. Solo el administrador global.
func (s *OrganizationService) Create(ctx context.Context, actor *models.User, name string) (*models.Organization, error) {
	if err := requireGlobalAdmin(actor); err != nil {
		return nil, err
	}
	org, err := s.CreateOrganization(ctx, name)
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{
		Actor: actor, OrganizationID: idPtr(org.ID), Action: models.ActionOrgCreate,
		EntityType: models.EntityOrganization, EntityID: idPtr(org.ID),
		Details: map[string]any{"name": org.Name},
	})
	return org, nil
}

// CreateOrganization valida el nombre y crea la organización sin comprobar
// permisos. Lo usa la carga de fixtures; el resto del código debe usar Create.
func (s *OrganizationService) CreateOrganization(ctx context.Context, name string) (*models.Organization, error) {
	name = strings.TrimSpace(name)
	valid := name != "" && utf8.RuneCountInString(name) <= maxOrgNameLen
	for _, r := range name {
		if unicode.IsControl(r) {
			valid = false
		}
	}
	if !valid {
		return nil, &ValidationError{Fields: map[string]string{
			"name": "el nombre es obligatorio y admite hasta 100 caracteres sin saltos de línea",
		}}
	}
	org := &models.Organization{Name: name, Active: true, CreatedAt: s.now().UTC()}
	if err := s.orgs.Create(ctx, org); err != nil {
		if errors.Is(err, repositories.ErrNameTaken) {
			return nil, ErrOrganizationNameTaken
		}
		return nil, err
	}
	return org, nil
}

// Get devuelve una organización. Solo el administrador global.
func (s *OrganizationService) Get(ctx context.Context, actor *models.User, id int64) (*models.Organization, error) {
	if err := requireGlobalAdmin(actor); err != nil {
		return nil, err
	}
	org, err := s.orgs.FindByID(ctx, id)
	if errors.Is(err, repositories.ErrNotFound) {
		return nil, ErrNotFound
	}
	return org, err
}

// List devuelve una página de organizaciones. Solo el administrador global.
func (s *OrganizationService) List(ctx context.Context, actor *models.User, limit, offset int) (*models.Page[*models.Organization], error) {
	if err := requireGlobalAdmin(actor); err != nil {
		return nil, err
	}
	limit, offset = normalizePage(limit, offset)
	items, total, err := s.orgs.List(ctx, limit, offset)
	if err != nil {
		return nil, err
	}
	return &models.Page[*models.Organization]{Items: items, Total: total, Limit: limit, Offset: offset}, nil
}

// Deactivate desactiva la organización. Sus usuarios dejan de poder iniciar
// sesión y sus sesiones abiertas se revocan. Es idempotente. Solo el
// administrador global.
func (s *OrganizationService) Deactivate(ctx context.Context, actor *models.User, id int64) (*models.Organization, error) {
	if err := requireGlobalAdmin(actor); err != nil {
		return nil, err
	}
	before, err := s.orgs.FindByID(ctx, id)
	if errors.Is(err, repositories.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !before.Active {
		return before, nil // ya estaba desactivada: no hay nada que hacer ni que registrar
	}
	if err := s.orgs.Deactivate(ctx, id); err != nil {
		if errors.Is(err, repositories.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{
		Actor: actor, OrganizationID: idPtr(id), Action: models.ActionOrgDeactivate,
		EntityType: models.EntityOrganization, EntityID: idPtr(id),
		Details: map[string]any{"name": before.Name},
	})
	return s.orgs.FindByID(ctx, id)
}
