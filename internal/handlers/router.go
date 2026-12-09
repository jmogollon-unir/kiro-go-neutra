package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"ticketflow/internal/templates"
)

// Deps son las dependencias del router.
type Deps struct {
	Auth    AuthService
	Orgs    OrganizationService
	Members MembershipService
	Tickets TicketService
	Reports ReportService
	Audit   AuditService
	// Notifications lista las notificaciones de cada usuario.
	Notifications NotificationService
	// Now devuelve la hora actual. Por defecto time.Now.
	Now          func() time.Time
	Renderer     *templates.Renderer
	Static       http.Handler
	Logger       *slog.Logger
	CookieSecure bool
}

// NewRouter registra las rutas de la API (/api/v1) y del panel web (/app).
func NewRouter(d Deps) (http.Handler, error) {
	if d.Auth == nil || d.Orgs == nil || d.Members == nil || d.Tickets == nil || d.Reports == nil || d.Audit == nil || d.Notifications == nil || d.Renderer == nil || d.Static == nil || d.Logger == nil {
		return nil, errors.New("faltan dependencias del router")
	}

	if d.Now == nil {
		d.Now = time.Now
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

	// Organizaciones y usuarios. Los permisos los comprueban los servicios.
	admin := &adminAPI{orgs: d.Orgs, members: d.Members, log: d.Logger}
	authed := func(h http.HandlerFunc) http.Handler { return api.requireAuth(h) }
	mux.Handle("POST /api/v1/organizations", authed(admin.createOrganization))
	mux.Handle("GET /api/v1/organizations", authed(admin.listOrganizations))
	mux.Handle("GET /api/v1/organizations/{orgID}", authed(admin.getOrganization))
	mux.Handle("POST /api/v1/organizations/{orgID}/deactivate", authed(admin.deactivateOrganization))
	mux.Handle("GET /api/v1/organizations/{orgID}/users", authed(admin.listUsers))
	mux.Handle("POST /api/v1/organizations/{orgID}/invitations", authed(admin.invite))
	mux.Handle("PUT /api/v1/organizations/{orgID}/users/{userID}/role", authed(admin.changeRole))
	mux.Handle("POST /api/v1/organizations/{orgID}/users/{userID}/deactivate", authed(admin.setActive(false)))
	mux.Handle("POST /api/v1/organizations/{orgID}/users/{userID}/reactivate", authed(admin.setActive(true)))
	mux.HandleFunc("POST /api/v1/invitations/accept", admin.acceptInvitation)

	// Tickets. Los permisos y el ámbito de cada rol los decide el servicio.
	tk := &ticketAPI{tickets: d.Tickets, log: d.Logger}
	rp := &reportAPI{reports: d.Reports, log: d.Logger, now: d.Now}
	mux.Handle("POST /api/v1/tickets", authed(tk.create))
	mux.Handle("GET /api/v1/tickets", authed(tk.list))
	mux.Handle("GET /api/v1/tickets/stats", authed(tk.stats))
	mux.Handle("GET /api/v1/tickets/export", authed(rp.exportTickets))
	mux.Handle("GET /api/v1/tickets/{id}", authed(tk.get))
	mux.Handle("PATCH /api/v1/tickets/{id}", authed(tk.update))
	mux.Handle("PUT /api/v1/tickets/{id}/status", authed(tk.changeStatus))
	mux.Handle("PUT /api/v1/tickets/{id}/assignee", authed(tk.assign))
	mux.Handle("DELETE /api/v1/tickets/{id}/assignee", authed(tk.unassign))
	mux.Handle("DELETE /api/v1/tickets/{id}", authed(tk.delete))

	// Informes. Como las exportaciones, solo incluyen lo que el rol puede ver.
	mux.Handle("GET /api/v1/reports/monthly", authed(rp.monthly))
	mux.Handle("GET /api/v1/reports/monthly/export", authed(rp.exportMonthly))

	// Auditoría (solo administradores) y notificaciones (cada usuario las suyas).
	au := &auditAPI{audit: d.Audit, notifications: d.Notifications, log: d.Logger}
	mux.Handle("GET /api/v1/audit", authed(au.listAudit))
	mux.Handle("GET /api/v1/notifications", authed(au.listNotifications))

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

	wa := &webAdmin{webAuth: web, orgs: d.Orgs, members: d.Members}
	mux.HandleFunc("GET /app/users", wa.usersEntry)
	mux.HandleFunc("GET /app/organizations", wa.organizationsPage)
	mux.Handle("POST /app/organizations", form(wa.createOrganization))
	mux.Handle("POST /app/organizations/{orgID}/deactivate", form(wa.deactivateOrganization))
	mux.HandleFunc("GET /app/organizations/{orgID}/users", wa.usersPage)
	mux.HandleFunc("GET /app/organizations/{orgID}/invite", wa.invitePage)
	mux.Handle("POST /app/organizations/{orgID}/invite", form(wa.invite))
	mux.Handle("POST /app/organizations/{orgID}/users/{userID}/role", form(wa.changeRole))
	mux.Handle("POST /app/organizations/{orgID}/users/{userID}/deactivate", form(wa.deactivateUser))
	mux.Handle("POST /app/organizations/{orgID}/users/{userID}/reactivate", form(wa.reactivateUser))
	wt := &webTickets{webAuth: web, tickets: d.Tickets, orgs: d.Orgs}
	mux.HandleFunc("GET /app/tickets", wt.list)
	mux.HandleFunc("GET /app/tickets/new", wt.newPage)
	mux.Handle("POST /app/tickets", form(wt.create))
	mux.HandleFunc("GET /app/tickets/{id}", wt.editPage)
	mux.Handle("POST /app/tickets/{id}", form(wt.update))
	mux.Handle("POST /app/tickets/{id}/status", form(wt.changeStatus))
	mux.Handle("POST /app/tickets/{id}/assignee", form(wt.assign))
	mux.Handle("POST /app/tickets/{id}/delete", form(wt.delete))

	wr := &webReports{webTickets: wt, reports: d.Reports, now: d.Now}
	mux.HandleFunc("GET /app/export", wr.page)
	mux.HandleFunc("GET /app/export/tickets", wr.downloadTickets)
	mux.HandleFunc("GET /app/export/monthly", wr.downloadMonthly)

	wau := &webAudit{webAuth: web, audit: d.Audit}
	mux.HandleFunc("GET /app/audit", wau.page)

	mux.HandleFunc("GET /app/invitations/accept", wa.acceptPage)
	mux.Handle("POST /app/invitations/accept", form(wa.accept))

	var h http.Handler = mux
	// De dentro hacia fuera. withRecover queda dentro de withRequestInfo y
	// withLogging para que el log del pánico lleve el request_id y la petición
	// que falla también deje su línea de acceso (con estado 500).
	h = withSecurityHeaders(h)
	h = withRecover(d.Logger, h)
	h = withLogging(d.Logger, h)
	h = withRequestInfo(h)
	return h, nil
}
