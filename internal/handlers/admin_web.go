package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
	"ticketflow/internal/templates"
)

// webAdmin agrupa las páginas del panel para gestionar organizaciones y usuarios.
type webAdmin struct {
	*webAuth
	orgs    OrganizationService
	members MembershipService
}

// Avisos y errores que se pasan por la query tras una acción. Solo se aceptan
// estas claves, de modo que la query no puede inyectar texto en la página.
var (
	usersNotices = map[string]string{
		"invited":     "Invitación enviada.",
		"role":        "Rol actualizado.",
		"deactivated": "Usuario desactivado.",
		"reactivated": "Usuario reactivado.",
	}
	usersErrors = map[string]string{
		"self": "No puedes modificar tu propia cuenta.",
		"role": "El rol seleccionado no es válido.",
	}
	orgNotices = map[string]string{
		"created":     "Organización creada.",
		"deactivated": "Organización desactivada.",
	}
)

// requireUser devuelve el usuario autenticado o redirige al inicio de sesión.
func (h *webAdmin) requireUser(w http.ResponseWriter, r *http.Request) (*models.User, bool) {
	user, _, err := h.currentUser(r)
	if err != nil {
		h.internalError(w, err)
		return nil, false
	}
	if user == nil {
		h.clearSessionCookie(w)
		http.Redirect(w, r, "/app/login", http.StatusSeeOther)
		return nil, false
	}
	return user, true
}

// fail muestra una página de error acorde con el error de servicio.
func (h *webAdmin) fail(w http.ResponseWriter, user *models.User, err error) {
	switch {
	case errors.Is(err, services.ErrForbidden):
		h.render(w, http.StatusForbidden, "error", templates.Page{
			Title: "Acceso denegado", User: user, Error: "No tienes permiso para ver esta página.",
		})
	case errors.Is(err, services.ErrNotFound):
		h.render(w, http.StatusNotFound, "error", templates.Page{
			Title: "No encontrado", User: user, Error: "La página que buscas no existe.",
		})
	default:
		h.internalError(w, err)
	}
}

// webID lee un identificador de la ruta. Si no es válido, muestra la página 404.
func (h *webAdmin) webID(w http.ResponseWriter, r *http.Request, user *models.User, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		h.fail(w, user, services.ErrNotFound)
		return 0, false
	}
	return id, true
}

// queryOffset lee el parámetro offset; los valores no válidos se tratan como 0.
func queryOffset(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("offset"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// paginate rellena los datos de paginación de la página.
func paginate(p *templates.Page, total, limit, offset int) {
	p.Total, p.Offset = total, offset
	p.HasPrev = offset > 0
	p.HasNext = offset+limit < total
	p.PrevOffset = max(offset-limit, 0)
	p.NextOffset = offset + limit
}

// ---------- Organizaciones ----------

// usersEntry lleva a cada administrador a su lista de usuarios.
func (h *webAdmin) usersEntry(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	switch {
	case user.IsGlobalAdmin():
		http.Redirect(w, r, "/app/organizations", http.StatusSeeOther)
	case user.Role == models.RoleOrgAdmin && user.OrganizationID != nil:
		http.Redirect(w, r, fmt.Sprintf("/app/organizations/%d/users", *user.OrganizationID), http.StatusSeeOther)
	default:
		h.fail(w, user, services.ErrForbidden)
	}
}

func (h *webAdmin) renderOrganizations(w http.ResponseWriter, r *http.Request, user *models.User, status int, p templates.Page) {
	offset := queryOffset(r)
	list, err := h.orgs.List(r.Context(), user, 0, offset)
	if err != nil {
		h.fail(w, user, err)
		return
	}
	p.Title, p.User = "Organizaciones", user
	p.Organizations = list.Items
	paginate(&p, list.Total, list.Limit, list.Offset)
	h.render(w, status, "organizations", p)
}

func (h *webAdmin) organizationsPage(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	h.renderOrganizations(w, r, user, http.StatusOK, templates.Page{Notice: orgNotices[r.URL.Query().Get("notice")]})
}

func (h *webAdmin) createOrganization(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if !parseForm(w, r) {
		return
	}
	name := r.PostFormValue("name")
	_, err := h.orgs.Create(r.Context(), user, name)

	var ve *services.ValidationError
	form := map[string]string{"name": name}
	switch {
	case errors.As(err, &ve):
		h.renderOrganizations(w, r, user, http.StatusUnprocessableEntity, templates.Page{Form: form, FieldErrors: ve.Fields})
	case errors.Is(err, services.ErrOrganizationNameTaken):
		h.renderOrganizations(w, r, user, http.StatusConflict, templates.Page{
			Form: form, FieldErrors: map[string]string{"name": "ya existe una organización con ese nombre"},
		})
	case err != nil:
		h.fail(w, user, err)
	default:
		http.Redirect(w, r, "/app/organizations?notice=created", http.StatusSeeOther)
	}
}

func (h *webAdmin) deactivateOrganization(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.webID(w, r, user, "orgID")
	if !ok {
		return
	}
	if _, err := h.orgs.Deactivate(r.Context(), user, id); err != nil {
		h.fail(w, user, err)
		return
	}
	http.Redirect(w, r, "/app/organizations?notice=deactivated", http.StatusSeeOther)
}

// ---------- Usuarios ----------

func (h *webAdmin) usersPage(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	orgID, ok := h.webID(w, r, user, "orgID")
	if !ok {
		return
	}
	org, err := h.members.Organization(r.Context(), user, orgID)
	if err != nil {
		h.fail(w, user, err)
		return
	}
	list, err := h.members.ListUsers(r.Context(), user, orgID, 0, queryOffset(r))
	if err != nil {
		h.fail(w, user, err)
		return
	}
	q := r.URL.Query()
	p := templates.Page{
		Title:        "Usuarios de " + org.Name,
		User:         user,
		Organization: org,
		Members:      list.Items,
		Roles:        models.OrganizationRoles,
		Notice:       usersNotices[q.Get("notice")],
		Error:        usersErrors[q.Get("error")],
	}
	paginate(&p, list.Total, list.Limit, list.Offset)
	h.render(w, http.StatusOK, "users", p)
}

// userAction aplica una acción sobre un usuario y vuelve a la lista con un aviso.
func (h *webAdmin) userAction(notice string, act func(r *http.Request, actor *models.User, orgID, userID int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := h.requireUser(w, r)
		if !ok {
			return
		}
		orgID, ok := h.webID(w, r, user, "orgID")
		if !ok {
			return
		}
		userID, ok := h.webID(w, r, user, "userID")
		if !ok {
			return
		}
		if !parseForm(w, r) {
			return
		}

		back := fmt.Sprintf("/app/organizations/%d/users", orgID)
		var ve *services.ValidationError
		err := act(r, user, orgID, userID)
		switch {
		case errors.Is(err, services.ErrSelfModification):
			http.Redirect(w, r, back+"?error=self", http.StatusSeeOther)
		case errors.As(err, &ve):
			http.Redirect(w, r, back+"?error=role", http.StatusSeeOther)
		case err != nil:
			h.fail(w, user, err)
		default:
			http.Redirect(w, r, back+"?notice="+notice, http.StatusSeeOther)
		}
	}
}

func (h *webAdmin) changeRole(w http.ResponseWriter, r *http.Request) {
	h.userAction("role", func(r *http.Request, actor *models.User, orgID, userID int64) error {
		_, err := h.members.ChangeRole(r.Context(), actor, orgID, userID, models.Role(r.PostFormValue("role")))
		return err
	})(w, r)
}

func (h *webAdmin) deactivateUser(w http.ResponseWriter, r *http.Request) {
	h.userAction("deactivated", func(r *http.Request, actor *models.User, orgID, userID int64) error {
		_, err := h.members.Deactivate(r.Context(), actor, orgID, userID)
		return err
	})(w, r)
}

func (h *webAdmin) reactivateUser(w http.ResponseWriter, r *http.Request) {
	h.userAction("reactivated", func(r *http.Request, actor *models.User, orgID, userID int64) error {
		_, err := h.members.Reactivate(r.Context(), actor, orgID, userID)
		return err
	})(w, r)
}

// ---------- Invitaciones ----------

func (h *webAdmin) invitePage(w http.ResponseWriter, r *http.Request) {
	h.renderInvite(w, r, http.StatusOK, nil, "", nil, "")
}

// renderInvite muestra el formulario de invitación. Si user es nil, lo
// obtiene de la sesión.
func (h *webAdmin) renderInvite(w http.ResponseWriter, r *http.Request, status int, user *models.User, errMsg string, fields map[string]string, email string) {
	if user == nil {
		var ok bool
		if user, ok = h.requireUser(w, r); !ok {
			return
		}
	}
	orgID, ok := h.webID(w, r, user, "orgID")
	if !ok {
		return
	}
	org, err := h.members.Organization(r.Context(), user, orgID)
	if err != nil {
		h.fail(w, user, err)
		return
	}
	form := map[string]string{"email": email, "role": string(models.RoleAgent)}
	if role := r.PostFormValue("role"); role != "" {
		form["role"] = role
	}
	h.render(w, status, "invite", templates.Page{
		Title:        "Invitar a un usuario",
		User:         user,
		Organization: org,
		Roles:        models.OrganizationRoles,
		Form:         form,
		FieldErrors:  fields,
		Error:        errMsg,
	})
}

func (h *webAdmin) invite(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	orgID, ok := h.webID(w, r, user, "orgID")
	if !ok {
		return
	}
	if !parseForm(w, r) {
		return
	}
	email := r.PostFormValue("email")
	_, err := h.members.Invite(r.Context(), user, orgID, email, models.Role(r.PostFormValue("role")))

	var ve *services.ValidationError
	switch {
	case errors.As(err, &ve):
		h.renderInvite(w, r, http.StatusUnprocessableEntity, user, "", ve.Fields, email)
	case errors.Is(err, services.ErrEmailTaken):
		h.renderInvite(w, r, http.StatusConflict, user, "", map[string]string{"email": "ya existe una cuenta con ese correo"}, email)
	case errors.Is(err, services.ErrOrganizationInactive):
		h.renderInvite(w, r, http.StatusConflict, user, "La organización está desactivada y no admite invitaciones.", nil, email)
	case errors.Is(err, services.ErrMailFailed):
		h.renderInvite(w, r, http.StatusBadGateway, user, "No se pudo enviar el correo. Inténtalo de nuevo.", nil, email)
	case err != nil:
		h.fail(w, user, err)
	default:
		http.Redirect(w, r, fmt.Sprintf("/app/organizations/%d/users?notice=invited", orgID), http.StatusSeeOther)
	}
}

// acceptPage muestra el formulario para aceptar una invitación. No exige
// sesión: la persona invitada todavía no tiene cuenta.
func (h *webAdmin) acceptPage(w http.ResponseWriter, r *http.Request) {
	h.renderAccept(w, r, http.StatusOK, r.URL.Query().Get("token"), "", nil, nil)
}

func (h *webAdmin) renderAccept(w http.ResponseWriter, r *http.Request, status int, token, errMsg string, fields, form map[string]string) {
	p := templates.Page{Title: "Aceptar invitación", Token: token, Error: errMsg, FieldErrors: fields, Form: form}
	info, err := h.members.InspectInvitation(r.Context(), token)
	switch {
	case errors.Is(err, services.ErrInvalidInvitation):
		p.Error = "La invitación no es válida o ha expirado. Pide a tu administrador que te envíe una nueva."
		h.render(w, http.StatusBadRequest, "accept_invitation", p)
		return
	case err != nil:
		h.internalError(w, err)
		return
	}
	p.Invitation = info
	h.render(w, status, "accept_invitation", p)
}

func (h *webAdmin) accept(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r) {
		return
	}
	token := r.PostFormValue("token")
	form := map[string]string{"name": r.PostFormValue("name")}

	password := r.PostFormValue("password")
	if password != r.PostFormValue("password_confirm") {
		h.renderAccept(w, r, http.StatusUnprocessableEntity, token, "", map[string]string{"password_confirm": "las contraseñas no coinciden"}, form)
		return
	}

	_, err := h.members.AcceptInvitation(r.Context(), token, form["name"], password)
	var ve *services.ValidationError
	switch {
	case errors.As(err, &ve):
		h.renderAccept(w, r, http.StatusUnprocessableEntity, token, "", ve.Fields, form)
	case errors.Is(err, services.ErrInvalidInvitation):
		h.renderAccept(w, r, http.StatusBadRequest, token, "", nil, form)
	case errors.Is(err, services.ErrEmailTaken):
		h.renderAccept(w, r, http.StatusConflict, token, "Ya existe una cuenta con el correo de esta invitación.", nil, form)
	case err != nil:
		h.internalError(w, err)
	default:
		http.Redirect(w, r, "/app/login?accepted=1", http.StatusSeeOther)
	}
}
