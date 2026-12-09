package services

import "ticketflow/internal/models"

const (
	defaultPageSize = 50
	maxPageSize     = 200
)

// requireGlobalAdmin exige que el actor sea administrador global.
func requireGlobalAdmin(actor *models.User) error {
	if actor == nil || actor.Role != models.RoleGlobalAdmin {
		return ErrForbidden
	}
	return nil
}

// authorizeOrgManager comprueba que el actor puede gestionar los usuarios de
// la organización. El administrador global gestiona todas; el de organización,
// solo la suya. Los demás roles reciben ErrForbidden. Un administrador de
// organización que apunta a otra organización recibe ErrNotFound.
func authorizeOrgManager(actor *models.User, orgID int64) error {
	if actor == nil {
		return ErrForbidden
	}
	switch actor.Role {
	case models.RoleGlobalAdmin:
		return nil
	case models.RoleOrgAdmin:
		if actor.BelongsTo(orgID) {
			return nil
		}
		return ErrNotFound
	default:
		return ErrForbidden
	}
}

// normalizePage aplica el tamaño de página por defecto y los límites.
func normalizePage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}
