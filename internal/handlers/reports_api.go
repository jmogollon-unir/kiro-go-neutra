package handlers

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"ticketflow/internal/export"
	"ticketflow/internal/models"
	"ticketflow/internal/services"
)

// ReportService es lo que los handlers necesitan del servicio de informes y exportaciones.
type ReportService interface {
	ExportTickets(ctx context.Context, actor *models.User, q services.TicketQuery) ([]*models.Ticket, error)
	MonthlyReport(ctx context.Context, actor *models.User, q services.MonthlyQuery) (*models.MonthlyReport, error)
	MaxRows() int
}

// reportAPI agrupa los endpoints de exportación e informes. Todos requieren un
// token Bearer; el servicio limita los datos a lo que el rol puede ver.
type reportAPI struct {
	reports ReportService
	log     *slog.Logger
	now     func() time.Time
}

func (a *reportAPI) actor(r *http.Request) *models.User {
	u, _ := UserFromContext(r.Context())
	return u
}

// ticketsDocument prepara el CSV y el PDF de una lista de tickets.
func ticketsDocument(tickets []*models.Ticket, meta export.Meta) export.Document {
	return export.Document{
		CSV: func(w io.Writer) error { return export.TicketsCSV(w, tickets) },
		PDF: func(w io.Writer) error { return export.TicketsPDF(w, tickets, meta) },
	}
}

// monthlyDocument prepara el CSV y el PDF del informe mensual.
func monthlyDocument(report *models.MonthlyReport, meta export.Meta) export.Document {
	return export.Document{
		CSV: func(w io.Writer) error { return export.MonthlyCSV(w, report) },
		PDF: func(w io.Writer) error { return export.MonthlyPDF(w, report, meta) },
	}
}

// writeExport envía el archivo como descarga.
func writeExport(w http.ResponseWriter, res *export.Result) {
	h := w.Header()
	h.Set("Content-Type", res.ContentType)
	h.Set("Content-Disposition", export.ContentDisposition(res.FileName))
	h.Set("Content-Length", strconv.Itoa(len(res.Body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res.Body)
}

// ticketsExport genera la exportación de tickets visibles para el actor.
func ticketsExport(r *http.Request, svc ReportService, log *slog.Logger, actor *models.User, req exportRequest, q services.TicketQuery, now time.Time) (*export.Result, error) {
	tickets, err := svc.ExportTickets(r.Context(), actor, q)
	if err != nil {
		return nil, err
	}
	res, err := export.Render(req.Format, req.BaseName, now, ticketsDocument(tickets, export.Meta{GeneratedAt: now, GeneratedBy: actor.Name}))
	if err != nil {
		return nil, err
	}
	log.Info("exportación", "user_id", actor.ID, "kind", "tickets", "format", string(req.Format), "rows", len(tickets), "bytes", len(res.Body))
	return res, nil
}

// monthlyExport genera la exportación del informe mensual.
func monthlyExport(r *http.Request, svc ReportService, log *slog.Logger, actor *models.User, req exportRequest, q services.MonthlyQuery, now time.Time) (*export.Result, error) {
	report, err := svc.MonthlyReport(r.Context(), actor, q)
	if err != nil {
		return nil, err
	}
	res, err := export.Render(req.Format, req.BaseName, now, monthlyDocument(report, export.Meta{GeneratedAt: now, GeneratedBy: actor.Name}))
	if err != nil {
		return nil, err
	}
	log.Info("exportación", "user_id", actor.ID, "kind", "monthly", "format", string(req.Format), "rows", len(report.Agents), "bytes", len(res.Body))
	return res, nil
}

func (a *reportAPI) exportTickets(w http.ResponseWriter, r *http.Request) {
	now := a.now()
	req, q, err := parseTicketExport(r.URL.Query(), now)
	if err != nil {
		writeQueryError(w, a.log, err)
		return
	}
	res, err := ticketsExport(r, a.reports, a.log, a.actor(r), req, q, now)
	if err != nil {
		writeQueryError(w, a.log, err)
		return
	}
	writeExport(w, res)
}

func (a *reportAPI) monthly(w http.ResponseWriter, r *http.Request) {
	q, err := parseMonthlyQuery(r.URL.Query())
	if err != nil {
		writeQueryError(w, a.log, err)
		return
	}
	report, err := a.reports.MonthlyReport(r.Context(), a.actor(r), q)
	if err != nil {
		writeQueryError(w, a.log, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (a *reportAPI) exportMonthly(w http.ResponseWriter, r *http.Request) {
	now := a.now()
	req, q, err := parseMonthlyExport(r.URL.Query(), now)
	if err != nil {
		writeQueryError(w, a.log, err)
		return
	}
	res, err := monthlyExport(r, a.reports, a.log, a.actor(r), req, q, now)
	if err != nil {
		writeQueryError(w, a.log, err)
		return
	}
	writeExport(w, res)
}
