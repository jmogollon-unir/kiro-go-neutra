// Package app ensambla las capas de TicketFlow: base de datos, repositorios,
// servicios y handlers.
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"ticketflow/internal/config"
	"ticketflow/internal/database"
	"ticketflow/internal/handlers"
	"ticketflow/internal/mailer"
	"ticketflow/internal/repositories"
	"ticketflow/internal/security"
	"ticketflow/internal/seed"
	"ticketflow/internal/services"
	"ticketflow/internal/templates"
)

// App es la aplicación ya ensamblada.
type App struct {
	// Handler atiende todas las rutas (/api/v1 y /app).
	Handler http.Handler
	// Auth es el servicio de autenticación.
	Auth *services.AuthService
	// Organizations y Members son los servicios de organizaciones y de usuarios.
	Organizations *services.OrganizationService
	Members       *services.MembershipService
	// Tickets es el servicio de tickets.
	Tickets *services.TicketService
	// Reports es el servicio de informes y exportaciones.
	Reports *services.ReportService
	// Audit es el servicio del registro de auditoría y Notifications el de las notificaciones.
	Audit         *services.AuditService
	Notifications *services.NotificationService

	db *sql.DB
}

// New crea la base de datos en memoria, carga los fixtures si la configuración
// lo indica y construye el handler HTTP. mail es el transporte de correo.
func New(ctx context.Context, cfg config.Config, logger *slog.Logger, mail mailer.Mailer) (*App, error) {
	if logger == nil || mail == nil {
		return nil, errors.New("logger y mailer son obligatorios")
	}
	if cfg.LogMails {
		mail = mailer.Logging{Next: mail, Logger: logger}
	}

	db, err := database.OpenMemory(ctx)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			db.Close()
		}
	}()

	hasher, err := security.NewHasher(cfg.HashIterations)
	if err != nil {
		return nil, err
	}
	userRepo := repositories.NewUserRepository(db)
	orgRepo := repositories.NewOrganizationRepository(db)
	auditSvc := services.NewAuditService(repositories.NewAuditRepository(db, cfg.AuditMaxEvents), nil, logger)
	notifySvc := services.NewNotificationService(
		repositories.NewNotificationRepository(db, cfg.NotificationsMax), userRepo, mail, cfg.BaseURL, nil, logger)
	authSvc, err := services.NewAuthService(
		userRepo,
		repositories.NewSessionRepository(db),
		repositories.NewPasswordResetRepository(db),
		hasher, mail,
		services.AuthOptions{
			TokenTTL:     cfg.TokenTTL,
			ResetCodeTTL: cfg.ResetCodeTTL,
			Logger:       logger,
		})
	if err != nil {
		return nil, err
	}

	authSvc.WithAudit(auditSvc)

	orgSvc := services.NewOrganizationService(orgRepo, nil).WithAudit(auditSvc)
	memberSvc, err := services.NewMembershipService(userRepo, orgRepo, repositories.NewInvitationRepository(db), hasher, mail,
		services.MembershipOptions{
			BaseURL:       cfg.BaseURL,
			InvitationTTL: cfg.InvitationTTL,
			Logger:        logger,
		})
	if err != nil {
		return nil, err
	}

	memberSvc.WithAudit(auditSvc).WithNotifier(notifySvc)

	ticketSvc := services.NewTicketService(repositories.NewTicketRepository(db), userRepo, orgRepo, nil).
		WithAudit(auditSvc).WithNotifier(notifySvc)

	reportSvc := services.NewReportService(ticketSvc, cfg.ExportMaxRows).WithAudit(auditSvc)

	if cfg.LoadFixtures {
		if err := seed.Load(ctx, os.DirFS(cfg.FixturesDir), orgSvc, authSvc, ticketSvc); err != nil {
			return nil, err
		}
	}

	renderer, err := templates.New()
	if err != nil {
		return nil, err
	}
	static, err := templates.Static()
	if err != nil {
		return nil, err
	}
	handler, err := handlers.NewRouter(handlers.Deps{
		Auth:          authSvc,
		Orgs:          orgSvc,
		Members:       memberSvc,
		Tickets:       ticketSvc,
		Reports:       reportSvc,
		Audit:         auditSvc,
		Notifications: notifySvc,
		Renderer:      renderer,
		Static:        static,
		Logger:        logger,
		CookieSecure:  cfg.CookieSecure,
	})
	if err != nil {
		return nil, fmt.Errorf("crear router: %w", err)
	}

	ok = true
	return &App{Handler: handler, Auth: authSvc, Organizations: orgSvc, Members: memberSvc, Tickets: ticketSvc, Reports: reportSvc, Audit: auditSvc, Notifications: notifySvc, db: db}, nil
}

// Close libera la base de datos.
func (a *App) Close() error {
	return a.db.Close()
}
