package services

import (
	"context"
	"sort"
	"strings"
	"time"

	"ticketflow/internal/models"
)

// DefaultExportMaxRows es el máximo de tickets que admite una exportación.
const DefaultExportMaxRows = 5000

// ReportService obtiene los datos de las exportaciones y de los informes.
// Aplica el mismo ámbito que el listado de tickets: cada rol obtiene solo lo
// que puede ver.
type ReportService struct {
	tickets *TicketService
	maxRows int
	audit   Auditor
}

// WithAudit hace que el servicio registre en la auditoría las exportaciones.
// Devuelve el propio servicio.
func (s *ReportService) WithAudit(a Auditor) *ReportService {
	s.audit = a
	return s
}

// ExportRecord describe una exportación ya generada, para dejarla en la auditoría.
type ExportRecord struct {
	// Kind es "tickets" o "monthly_report".
	Kind   string
	Format string
	Rows   int
	// Filters son los criterios de búsqueda con los que se generó.
	Filters map[string]string
}

// RecordExport deja constancia de una exportación: quién la hizo, en qué
// formato, cuántas filas y con qué criterios. Los criterios se acortan para que
// no inflen el registro.
func (s *ReportService) RecordExport(ctx context.Context, actor *models.User, r ExportRecord) {
	action := models.ActionExportTickets
	if r.Kind == "monthly_report" {
		action = models.ActionExportMonthly
	}
	filters := make(map[string]string, len(r.Filters))
	for k, v := range r.Filters {
		filters[clip(k, 40)] = clip(v, 200)
	}
	s.audit.Record(ctx, AuditEntry{
		Actor: actor, OrganizationID: actor.OrganizationID, Action: action,
		Details: map[string]any{"format": r.Format, "rows": r.Rows, "filters": filters},
	})
}

// NewReportService crea el servicio. Si maxRows no es positivo usa DefaultExportMaxRows.
func NewReportService(tickets *TicketService, maxRows int) *ReportService {
	if maxRows <= 0 {
		maxRows = DefaultExportMaxRows
	}
	return &ReportService{tickets: tickets, maxRows: maxRows, audit: nopAuditor{}}
}

// MaxRows es el máximo de tickets por exportación.
func (s *ReportService) MaxRows() int { return s.maxRows }

// ExportTickets devuelve todos los tickets visibles para el actor que cumplen la
// consulta, sin paginar, con el mismo filtrado y ordenación que List. Los campos
// Limit y Offset de la consulta se ignoran. Si hay más tickets que MaxRows
// devuelve ErrExportTooLarge en lugar de truncar el resultado en silencio.
func (s *ReportService) ExportTickets(ctx context.Context, actor *models.User, q TicketQuery) ([]*models.Ticket, error) {
	f, err := s.tickets.filter(actor, q)
	if err != nil {
		return nil, err
	}
	f.Limit, f.Offset = s.maxRows+1, 0
	items, _, err := s.tickets.tickets.List(ctx, f)
	if err != nil {
		return nil, err
	}
	if len(items) > s.maxRows {
		return nil, ErrExportTooLarge
	}
	return items, nil
}

// MonthlyQuery son los criterios del informe mensual.
type MonthlyQuery struct {
	// Month tiene el formato AAAA-MM. Vacío equivale al mes actual (UTC).
	Month string
	// OrganizationID acota a una organización. Los usuarios de una
	// organización solo pueden indicar la suya.
	OrganizationID *int64
}

// MonthlyReport cuenta, por agente y estado, los tickets visibles para el actor
// que se crearon durante el mes. Cada agente aparece solo si tiene tickets ese
// mes; los tickets sin agente van en una fila aparte al final.
func (s *ReportService) MonthlyReport(ctx context.Context, actor *models.User, q MonthlyQuery) (*models.MonthlyReport, error) {
	f, err := scope(actor, q.OrganizationID)
	if err != nil {
		return nil, err
	}
	month := strings.TrimSpace(q.Month)
	if month == "" {
		month = s.tickets.now().UTC().Format("2006-01")
	}
	start, err := time.ParseInLocation("2006-01", month, time.UTC)
	if err != nil {
		return nil, &ValidationError{Fields: map[string]string{"month": "el mes debe tener el formato AAAA-MM, por ejemplo 2025-03"}}
	}
	end := start.AddDate(0, 1, 0).Add(-time.Second)
	f.CreatedFrom, f.CreatedTo = &start, &end

	counts, err := s.tickets.tickets.CountByAssigneeAndStatus(ctx, f)
	if err != nil {
		return nil, err
	}

	byAgent := map[int64]*models.MonthlyAgentRow{}
	unassigned := &models.MonthlyAgentRow{}
	report := &models.MonthlyReport{Month: start.Format("2006-01"), From: start, To: end, Agents: []models.MonthlyAgentRow{}}
	for _, c := range counts {
		row := unassigned
		if c.AssigneeID != nil {
			row = byAgent[*c.AssigneeID]
			if row == nil {
				id := *c.AssigneeID
				row = &models.MonthlyAgentRow{AgentID: &id, AgentName: c.AssigneeName}
				byAgent[id] = row
			}
		}
		row.Add(c.Status, c.Count)
		report.Totals.Add(c.Status, c.Count)
	}
	for _, row := range byAgent {
		report.Agents = append(report.Agents, *row)
	}
	sort.Slice(report.Agents, func(i, j int) bool {
		a, b := report.Agents[i], report.Agents[j]
		an, bn := strings.ToLower(a.AgentName), strings.ToLower(b.AgentName)
		if an != bn {
			return an < bn
		}
		return *a.AgentID < *b.AgentID
	})
	if unassigned.Total > 0 {
		report.Agents = append(report.Agents, *unassigned)
	}
	return report, nil
}
