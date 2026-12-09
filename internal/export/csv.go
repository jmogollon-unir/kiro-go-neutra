package export

import (
	"encoding/csv"
	"io"
	"strconv"
	"strings"
	"time"

	"ticketflow/internal/models"
)

// utf8BOM permite que Excel reconozca el CSV como UTF-8 y muestre bien los acentos.
const utf8BOM = "\xEF\xBB\xBF"

// TicketCSVHeader son las columnas del CSV de tickets. Los nombres coinciden con
// los campos de la API.
var TicketCSVHeader = []string{
	"id", "organization", "title", "description", "status", "priority", "category",
	"tags", "creator", "assignee", "created_at", "updated_at",
}

// MonthlyCSVHeader son las columnas del CSV del informe mensual.
var MonthlyCSVHeader = []string{"month", "agent_id", "agent_name", "open", "in_progress", "on_hold", "resolved", "closed", "total"}

// cell neutraliza las fórmulas: si un texto escrito por un usuario empieza por
// =, +, -, @, tabulador o retorno de carro, Excel y LibreOffice lo ejecutarían
// como fórmula al abrir el CSV. Anteponer una comilla simple lo deja como texto
// (recomendación de OWASP contra la inyección de CSV).
func cell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func newCSV(w io.Writer) (*csv.Writer, error) {
	if _, err := io.WriteString(w, utf8BOM); err != nil {
		return nil, err
	}
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	return cw, nil
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// TicketsCSV escribe los tickets en CSV, con BOM UTF-8, saltos de línea CRLF y
// los textos de usuario protegidos contra la inyección de fórmulas.
func TicketsCSV(w io.Writer, tickets []*models.Ticket) error {
	cw, err := newCSV(w)
	if err != nil {
		return err
	}
	if err := cw.Write(TicketCSVHeader); err != nil {
		return err
	}
	for _, t := range tickets {
		err := cw.Write([]string{
			strconv.FormatInt(t.ID, 10),
			cell(t.OrganizationName),
			cell(t.Title),
			cell(t.Description),
			string(t.Status),
			string(t.Priority),
			cell(t.Category),
			cell(strings.Join(t.Tags, ";")),
			cell(t.CreatorName),
			cell(t.AssigneeName),
			stamp(t.CreatedAt),
			stamp(t.UpdatedAt),
		})
		if err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// UnassignedLabel es el nombre que reciben en los informes los tickets sin agente.
const UnassignedLabel = "Sin asignar"

// TotalLabel es el nombre de la última fila del informe mensual.
const TotalLabel = "Total"

func monthlyRecord(month string, r models.MonthlyAgentRow, name string) []string {
	id := ""
	if r.AgentID != nil {
		id = strconv.FormatInt(*r.AgentID, 10)
	}
	return []string{
		month, id, cell(name),
		strconv.Itoa(r.Open), strconv.Itoa(r.InProgress), strconv.Itoa(r.OnHold),
		strconv.Itoa(r.Resolved), strconv.Itoa(r.Closed), strconv.Itoa(r.Total),
	}
}

// MonthlyCSV escribe el informe mensual: una fila por agente, la de los tickets
// sin agente (si la hay) y una última fila con los totales.
func MonthlyCSV(w io.Writer, r *models.MonthlyReport) error {
	cw, err := newCSV(w)
	if err != nil {
		return err
	}
	if err := cw.Write(MonthlyCSVHeader); err != nil {
		return err
	}
	for _, row := range r.Agents {
		name := row.AgentName
		if row.AgentID == nil {
			name = UnassignedLabel
		}
		if err := cw.Write(monthlyRecord(r.Month, row, name)); err != nil {
			return err
		}
	}
	if err := cw.Write(monthlyRecord(r.Month, r.Totals, TotalLabel)); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}
