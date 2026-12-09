package handlers

import (
	"errors"
	"log/slog"
	"net/http"

	"ticketflow/internal/templates"
)

// Deps son las dependencias del router.
type Deps struct {
	Auth         AuthService
	Renderer     *templates.Renderer
	Static       http.Handler
	Logger       *slog.Logger
	CookieSecure bool
}

// NewRouter registra las rutas de la API (/api/v1) y del panel web (/app).
func NewRouter(d Deps) (http.Handler, error) {
	if d.Auth == nil || d.Renderer == nil || d.Static == nil || d.Logger == nil {
		return nil, errors.New("faltan dependencias del router")
	}

	mux := http.NewServeMux()

	// API REST JSON. Autenticación con token Bearer, no con cookies.
	api := &authAPI{auth: d.Auth, log: d.Logger}
	mux.HandleFunc("POST /api/v1/auth/register", api.register)
	mux.HandleFunc("POST /api/v1/auth/login", api.login)
	mux.Handle("POST /api/v1/auth/logout", api.requireAuth(http.HandlerFunc(api.logout)))
	mux.Handle("GET /api/v1/auth/me", api.requireAuth(http.HandlerFunc(api.me)))
	mux.HandleFunc("POST /api/v1/auth/password/forgot", api.forgotPassword)
	mux.HandleFunc("POST /api/v1/auth/password/reset", api.resetPassword)

	// Panel web. Autenticación con cookie, por lo que las peticiones que
	// modifican estado pasan por la protección contra peticiones entre orígenes.
	web := &webAuth{auth: d.Auth, tpl: d.Renderer, log: d.Logger, cookieSecure: d.CookieSecure}
	guard := http.NewCrossOriginProtection()
	form := func(h http.HandlerFunc) http.Handler { return guard.Handler(h) }

	mux.Handle("GET /app/static/", http.StripPrefix("/app/static/", d.Static))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/app", http.StatusFound)
	})
	mux.HandleFunc("GET /app", web.home)
	mux.HandleFunc("GET /app/login", web.loginPage)
	mux.Handle("POST /app/login", form(web.login))
	mux.Handle("POST /app/logout", form(web.logout))
	mux.HandleFunc("GET /app/register", web.registerPage)
	mux.Handle("POST /app/register", form(web.register))
	mux.HandleFunc("GET /app/forgot-password", web.forgotPage)
	mux.Handle("POST /app/forgot-password", form(web.forgot))
	mux.HandleFunc("GET /app/reset-password", web.resetPage)
	mux.Handle("POST /app/reset-password", form(web.reset))

	var h http.Handler = mux
	h = withSecurityHeaders(h)
	h = withLogging(d.Logger, h)
	h = withRecover(d.Logger, h)
	return h, nil
}
