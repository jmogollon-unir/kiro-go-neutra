package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"ticketflow/internal/models"
	"ticketflow/internal/reqctx"
	"ticketflow/internal/services"
	"ticketflow/internal/templates"
)

const sessionCookie = "ticketflow_session"

// webAuth agrupa las páginas del panel /app relacionadas con la cuenta.
type webAuth struct {
	auth         AuthService
	tpl          *templates.Renderer
	log          *slog.Logger
	cookieSecure bool
}

// currentUser devuelve el usuario de la cookie de sesión, si es válida.
// El error solo se informa ante fallos internos, no ante una sesión caducada.
func (h *webAuth) currentUser(r *http.Request) (*models.User, string, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, "", nil
	}
	user, err := h.auth.Authenticate(r.Context(), c.Value)
	if errors.Is(err, services.ErrInvalidToken) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	reqctx.SetUser(r.Context(), user.ID)
	return user, c.Value, nil
}

func (h *webAuth) setSessionCookie(w http.ResponseWriter, res *services.LoginResult) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    res.Token,
		Path:     "/app",
		Expires:  res.ExpiresAt,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *webAuth) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/app",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *webAuth) render(w http.ResponseWriter, status int, name string, p templates.Page) {
	if err := h.tpl.Render(w, status, name, p); err != nil {
		h.log.Error("error al renderizar", "template", name, "error", err)
		http.Error(w, "error interno del servidor", http.StatusInternalServerError)
	}
}

func (h *webAuth) internalError(w http.ResponseWriter, err error) {
	h.log.Error("error interno", "error", err)
	http.Error(w, "error interno del servidor", http.StatusInternalServerError)
}

// parseForm limita el tamaño del cuerpo y procesa el formulario.
func parseForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulario no válido", http.StatusBadRequest)
		return false
	}
	return true
}

func (h *webAuth) home(w http.ResponseWriter, r *http.Request) {
	user, _, err := h.currentUser(r)
	if err != nil {
		h.internalError(w, err)
		return
	}
	if user == nil {
		h.clearSessionCookie(w)
		http.Redirect(w, r, "/app/login", http.StatusSeeOther)
		return
	}
	h.render(w, http.StatusOK, "home", templates.Page{Title: "Mi cuenta", User: user})
}

func (h *webAuth) loginPage(w http.ResponseWriter, r *http.Request) {
	user, _, err := h.currentUser(r)
	if err != nil {
		h.internalError(w, err)
		return
	}
	if user != nil {
		http.Redirect(w, r, "/app", http.StatusSeeOther)
		return
	}
	p := templates.Page{Title: "Iniciar sesión"}
	q := r.URL.Query()
	switch {
	case q.Get("registered") == "1":
		p.Notice = "Cuenta creada. Ya puedes iniciar sesión."
	case q.Get("reset") == "1":
		p.Notice = "Contraseña actualizada. Inicia sesión con la nueva contraseña."
	case q.Get("accepted") == "1":
		p.Notice = "Invitación aceptada. Inicia sesión con tu nueva cuenta."
	}
	h.render(w, http.StatusOK, "login", p)
}

func (h *webAuth) login(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r) {
		return
	}
	email := r.PostFormValue("email")
	res, err := h.auth.Login(r.Context(), email, r.PostFormValue("password"))
	if errors.Is(err, services.ErrInvalidCredentials) {
		h.render(w, http.StatusUnauthorized, "login", templates.Page{
			Title: "Iniciar sesión",
			Error: "Correo o contraseña incorrectos.",
			Form:  map[string]string{"email": email},
		})
		return
	}
	if errors.Is(err, services.ErrAccountDisabled) {
		h.render(w, http.StatusForbidden, "login", templates.Page{
			Title: "Iniciar sesión",
			Error: "Tu cuenta está desactivada. Contacta con el administrador de tu organización.",
			Form:  map[string]string{"email": email},
		})
		return
	}
	if err != nil {
		h.internalError(w, err)
		return
	}
	h.setSessionCookie(w, res)
	http.Redirect(w, r, "/app", http.StatusSeeOther)
}

func (h *webAuth) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := h.auth.Logout(r.Context(), c.Value); err != nil {
			h.internalError(w, err)
			return
		}
	}
	h.clearSessionCookie(w)
	http.Redirect(w, r, "/app/login", http.StatusSeeOther)
}

func (h *webAuth) registerPage(w http.ResponseWriter, r *http.Request) {
	h.render(w, http.StatusOK, "register", templates.Page{Title: "Crear cuenta"})
}

func (h *webAuth) register(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r) {
		return
	}
	form := map[string]string{"name": r.PostFormValue("name"), "email": r.PostFormValue("email")}
	page := templates.Page{Title: "Crear cuenta", Form: form}

	password := r.PostFormValue("password")
	if password != r.PostFormValue("password_confirm") {
		page.FieldErrors = map[string]string{"password_confirm": "las contraseñas no coinciden"}
		h.render(w, http.StatusUnprocessableEntity, "register", page)
		return
	}

	_, err := h.auth.Register(r.Context(), services.RegisterInput{
		Email: form["email"], Name: form["name"], Password: password,
	})
	var ve *services.ValidationError
	switch {
	case errors.As(err, &ve):
		page.FieldErrors = ve.Fields
		h.render(w, http.StatusUnprocessableEntity, "register", page)
	case errors.Is(err, services.ErrEmailTaken):
		page.FieldErrors = map[string]string{"email": "ya existe una cuenta con este correo"}
		h.render(w, http.StatusConflict, "register", page)
	case err != nil:
		h.internalError(w, err)
	default:
		http.Redirect(w, r, "/app/login?registered=1", http.StatusSeeOther)
	}
}

func (h *webAuth) forgotPage(w http.ResponseWriter, r *http.Request) {
	h.render(w, http.StatusOK, "forgot_password", templates.Page{Title: "Recuperar contraseña"})
}

func (h *webAuth) forgot(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r) {
		return
	}
	email := r.PostFormValue("email")
	err := h.auth.RequestPasswordReset(r.Context(), email)
	var ve *services.ValidationError
	switch {
	case errors.As(err, &ve):
		h.render(w, http.StatusUnprocessableEntity, "forgot_password", templates.Page{
			Title:       "Recuperar contraseña",
			FieldErrors: ve.Fields,
			Form:        map[string]string{"email": email},
		})
	case err != nil:
		h.internalError(w, err)
	default:
		h.render(w, http.StatusOK, "reset_password", templates.Page{
			Title:  "Restablecer contraseña",
			Notice: "Si el correo corresponde a una cuenta, hemos enviado un código. Introdúcelo aquí junto con tu nueva contraseña.",
			Form:   map[string]string{"email": email},
		})
	}
}

func (h *webAuth) resetPage(w http.ResponseWriter, r *http.Request) {
	h.render(w, http.StatusOK, "reset_password", templates.Page{
		Title: "Restablecer contraseña",
		Form:  map[string]string{"email": r.URL.Query().Get("email")},
	})
}

func (h *webAuth) reset(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r) {
		return
	}
	email := r.PostFormValue("email")
	page := templates.Page{Title: "Restablecer contraseña", Form: map[string]string{"email": email}}

	newPassword := r.PostFormValue("new_password")
	if newPassword != r.PostFormValue("password_confirm") {
		page.FieldErrors = map[string]string{"password_confirm": "las contraseñas no coinciden"}
		h.render(w, http.StatusUnprocessableEntity, "reset_password", page)
		return
	}

	err := h.auth.ResetPassword(r.Context(), email, r.PostFormValue("code"), newPassword)
	var ve *services.ValidationError
	switch {
	case errors.As(err, &ve):
		page.FieldErrors = ve.Fields
		h.render(w, http.StatusUnprocessableEntity, "reset_password", page)
	case errors.Is(err, services.ErrInvalidResetCode):
		page.Error = "El código no es válido o ha caducado. Solicita uno nuevo."
		h.render(w, http.StatusBadRequest, "reset_password", page)
	case err != nil:
		h.internalError(w, err)
	default:
		http.Redirect(w, r, "/app/login?reset=1", http.StatusSeeOther)
	}
}

// requireUser devuelve el usuario autenticado o redirige al inicio de sesión.
func (h *webAuth) requireUser(w http.ResponseWriter, r *http.Request) (*models.User, bool) {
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
func (h *webAuth) fail(w http.ResponseWriter, user *models.User, err error) {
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
func (h *webAuth) webID(w http.ResponseWriter, r *http.Request, user *models.User, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		h.fail(w, user, services.ErrNotFound)
		return 0, false
	}
	return id, true
}
