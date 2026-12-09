package handlers

import (
	"context"
	"log/slog"
	"net/http"

	"ticketflow/internal/models"
)

// OrganizationService es lo que los handlers necesitan del servicio de organizaciones.
type OrganizationService interface {
	Create(ctx context.Context, actor *models.User, name string) (*models.Organization, error)
	Get(ctx context.Context, actor *models.User, id int64) (*models.Organization, error)
	List(ctx context.Context, actor *models.User, limit, offset int) (*models.Page[*models.Organization], error)
	Deactivate(ctx context.Context, actor *models.User, id int64) (*models.Organization, error)
}

// MembershipService es lo que los handlers necesitan del servicio de miembros.
type MembershipService interface {
	Organization(ctx context.Context, actor *models.User, orgID int64) (*models.Organization, error)
	ListUsers(ctx context.Context, actor *models.User, orgID int64, limit, offset int) (*models.Page[*models.User], error)
	Invite(ctx context.Context, actor *models.User, orgID int64, email string, role models.Role) (*models.Invitation, error)
	ChangeRole(ctx context.Context, actor *models.User, orgID, userID int64, role models.Role) (*models.User, error)
	Deactivate(ctx context.Context, actor *models.User, orgID, userID int64) (*models.User, error)
	Reactivate(ctx context.Context, actor *models.User, orgID, userID int64) (*models.User, error)
	InspectInvitation(ctx context.Context, token string) (*models.InvitationInfo, error)
	AcceptInvitation(ctx context.Context, token, name, password string) (*models.User, error)
}

// adminAPI agrupa los endpoints de organizaciones y usuarios. Todos, salvo la
// aceptación de invitaciones, requieren un token Bearer.
type adminAPI struct {
	orgs    OrganizationService
	members MembershipService
	log     *slog.Logger
}

type createOrgRequest struct {
	Name string `json:"name"`
}

type inviteRequest struct {
	Email string      `json:"email"`
	Role  models.Role `json:"role"`
}

type roleRequest struct {
	Role models.Role `json:"role"`
}

type acceptInvitationRequest struct {
	Token    string `json:"token"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

func (a *adminAPI) actor(r *http.Request) *models.User {
	u, _ := UserFromContext(r.Context())
	return u
}

// ---------- Organizaciones ----------

func (a *adminAPI) createOrganization(w http.ResponseWriter, r *http.Request) {
	var req createOrgRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	org, err := a.orgs.Create(r.Context(), a.actor(r), req.Name)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusCreated, org)
}

func (a *adminAPI) listOrganizations(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := pagination(w, r)
	if !ok {
		return
	}
	page, err := a.orgs.List(r.Context(), a.actor(r), limit, offset)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *adminAPI) getOrganization(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "orgID")
	if !ok {
		return
	}
	org, err := a.orgs.Get(r.Context(), a.actor(r), id)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
}

func (a *adminAPI) deactivateOrganization(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "orgID")
	if !ok {
		return
	}
	org, err := a.orgs.Deactivate(r.Context(), a.actor(r), id)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
}

// ---------- Usuarios de una organización ----------

func (a *adminAPI) listUsers(w http.ResponseWriter, r *http.Request) {
	orgID, ok := pathID(w, r, "orgID")
	if !ok {
		return
	}
	limit, offset, ok := pagination(w, r)
	if !ok {
		return
	}
	page, err := a.members.ListUsers(r.Context(), a.actor(r), orgID, limit, offset)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *adminAPI) invite(w http.ResponseWriter, r *http.Request) {
	orgID, ok := pathID(w, r, "orgID")
	if !ok {
		return
	}
	var req inviteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	inv, err := a.members.Invite(r.Context(), a.actor(r), orgID, req.Email, req.Role)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusCreated, inv)
}

func (a *adminAPI) changeRole(w http.ResponseWriter, r *http.Request) {
	orgID, ok := pathID(w, r, "orgID")
	if !ok {
		return
	}
	userID, ok := pathID(w, r, "userID")
	if !ok {
		return
	}
	var req roleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	user, err := a.members.ChangeRole(r.Context(), a.actor(r), orgID, userID, req.Role)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func (a *adminAPI) setActive(active bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		orgID, ok := pathID(w, r, "orgID")
		if !ok {
			return
		}
		userID, ok := pathID(w, r, "userID")
		if !ok {
			return
		}
		var (
			user *models.User
			err  error
		)
		if active {
			user, err = a.members.Reactivate(r.Context(), a.actor(r), orgID, userID)
		} else {
			user, err = a.members.Deactivate(r.Context(), a.actor(r), orgID, userID)
		}
		if err != nil {
			writeServiceError(w, a.log, err)
			return
		}
		writeJSON(w, http.StatusOK, user)
	}
}

// ---------- Invitaciones (público) ----------

func (a *adminAPI) acceptInvitation(w http.ResponseWriter, r *http.Request) {
	var req acceptInvitationRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	user, err := a.members.AcceptInvitation(r.Context(), req.Token, req.Name, req.Password)
	if err != nil {
		writeServiceError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusCreated, user)
}
