package export

import (
	"bytes"
	"encoding/csv"
	"slices"
	"strings"
	"testing"
	"time"

	"ticketflow/internal/models"
)

func readCSV(t *testing.T, data []byte) [][]string {
	t.Helper()
	if !bytes.HasPrefix(data, []byte(utf8BOM)) {
		t.Fatal("el CSV debe empezar por el BOM UTF-8")
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte(utf8BOM))))
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("CSV no válido: %v\n%q", err, data)
	}
	return rows
}

func TestTicketsCSVFormat(t *testing.T) {
	assignee := int64(7)
	tk := ticket(42, "VPN caída")
	tk.Description = "Línea 1\nLínea 2, con coma y \"comillas\""
	tk.Status, tk.Priority, tk.Category = models.StatusInProgress, models.PriorityUrgent, "Red"
	tk.Tags = []string{"remoto", "vpn"}
	tk.AssigneeID, tk.AssigneeName = &assignee, "Alicia"

	var buf bytes.Buffer
	if err := TicketsCSV(&buf, []*models.Ticket{tk, ticket(43, "Sin agente")}); err != nil {
		t.Fatal(err)
	}
	raw := buf.String()
	if !strings.HasPrefix(raw, utf8BOM) {
		t.Error("falta el BOM")
	}
	if strings.Count(raw, "\r\n") < 3 {
		t.Errorf("las filas deben terminar en CRLF: %q", raw)
	}

	rows := readCSV(t, buf.Bytes())
	if len(rows) != 3 {
		t.Fatalf("filas: %d", len(rows))
	}
	if !slices.Equal(rows[0], TicketCSVHeader) {
		t.Errorf("cabecera: %v", rows[0])
	}
	want := []string{
		"42", "Acme", "VPN caída", "Línea 1\nLínea 2, con coma y \"comillas\"", "in_progress", "urgent", "Red",
		"remoto;vpn", "Carlos", "Alicia", "2025-02-01T14:45:00Z", "2025-02-02T08:00:00Z",
	}
	if !slices.Equal(rows[1], want) {
		t.Errorf("fila 1:\n got %q\nwant %q", rows[1], want)
	}
	if rows[2][9] != "" || rows[2][7] != "" {
		t.Errorf("sin agente ni etiquetas deben quedar vacíos: %q", rows[2])
	}
}

func TestTicketsCSVDatesAreUTC(t *testing.T) {
	tk := ticket(1, "T")
	tk.CreatedAt = time.Date(2025, 2, 1, 15, 45, 0, 0, time.FixedZone("CET", 3600))
	var buf bytes.Buffer
	_ = TicketsCSV(&buf, []*models.Ticket{tk})
	if got := readCSV(t, buf.Bytes())[1][10]; got != "2025-02-01T14:45:00Z" {
		t.Errorf("created_at = %q", got)
	}
}

func TestTicketsCSVKeepsUnicode(t *testing.T) {
	var buf bytes.Buffer
	_ = TicketsCSV(&buf, []*models.Ticket{ticket(1, "Ñandú ¿Qué? Óscar 日本語 😀")})
	if got := readCSV(t, buf.Bytes())[1][2]; got != "Ñandú ¿Qué? Óscar 日本語 😀" {
		t.Errorf("título: %q", got)
	}
}

func TestTicketsCSVEmpty(t *testing.T) {
	for _, in := range [][]*models.Ticket{nil, {}} {
		var buf bytes.Buffer
		if err := TicketsCSV(&buf, in); err != nil {
			t.Fatal(err)
		}
		if rows := readCSV(t, buf.Bytes()); len(rows) != 1 {
			t.Errorf("sin tickets solo debe haber cabecera: %v", rows)
		}
	}
}

func TestCellNeutralizesFormulas(t *testing.T) {
	dangerous := []string{
		`=1+1`, `=HYPERLINK("http://evil.example","clic")`, `+34600111222`, `-2+3`, `@SUM(A1:A9)`,
		"\t=cmd", "\r=cmd", `=cmd|' /C calc'!A0`,
	}
	for _, s := range dangerous {
		if got := cell(s); got != "'"+s {
			t.Errorf("cell(%q) = %q, se esperaba el texto con una comilla delante", s, got)
		}
	}
	safe := []string{"", "Hola", "a=b", "1+1", "x@y.test", "- no al principio", " =espacio delante", "'ya con comilla", "日本語", "(=)", "#1"}
	// " =espacio delante" empieza por espacio: las hojas de cálculo no lo evalúan.
	for _, s := range safe {
		want := s
		if s == "- no al principio" {
			want = "'" + s // empieza por «-»
		}
		if got := cell(s); got != want {
			t.Errorf("cell(%q) = %q, se esperaba %q", s, got, want)
		}
	}
}

func TestTicketsCSVNeutralizesEveryTextColumn(t *testing.T) {
	evil := `=HYPERLINK("http://evil.example","x")`
	tk := ticket(1, evil)
	tk.OrganizationName, tk.Description, tk.Category = "+org", "@desc", "-cat"
	tk.Tags = []string{"=tag"}
	tk.CreatorName, tk.AssigneeName = "=creador", "+agente"

	var buf bytes.Buffer
	_ = TicketsCSV(&buf, []*models.Ticket{tk})
	row := readCSV(t, buf.Bytes())[1]
	for i, name := range TicketCSVHeader {
		switch name {
		case "organization", "title", "description", "category", "tags", "creator", "assignee":
			if !strings.HasPrefix(row[i], "'") {
				t.Errorf("la columna %s no está protegida: %q", name, row[i])
			}
		}
	}
	// Las columnas controladas por el sistema no se alteran.
	if row[0] != "1" || row[4] != "open" || row[5] != "medium" || !strings.HasPrefix(row[10], "2025-") {
		t.Errorf("columnas del sistema alteradas: %q", row)
	}
	// Ninguna celda de la fila empieza por un carácter de fórmula.
	for i, c := range row {
		if c != "" && strings.ContainsRune("=+-@\t\r", rune(c[0])) {
			t.Errorf("la celda %d empieza por un carácter de fórmula: %q", i, c)
		}
	}
}

func TestMonthlyCSV(t *testing.T) {
	r := &models.MonthlyReport{
		Month: "2025-02",
		Agents: []models.MonthlyAgentRow{
			{AgentID: ptr(3), AgentName: "Alicia, la agente", Open: 1, InProgress: 2, OnHold: 0, Resolved: 3, Closed: 4, Total: 10},
			{AgentID: ptr(9), AgentName: "=evil()", Open: 1, Total: 1},
			{AgentName: "", Open: 2, Total: 2},
		},
		Totals: models.MonthlyAgentRow{Open: 4, InProgress: 2, Resolved: 3, Closed: 4, Total: 13},
	}
	var buf bytes.Buffer
	if err := MonthlyCSV(&buf, r); err != nil {
		t.Fatal(err)
	}
	rows := readCSV(t, buf.Bytes())
	want := [][]string{
		MonthlyCSVHeader,
		{"2025-02", "3", "Alicia, la agente", "1", "2", "0", "3", "4", "10"},
		{"2025-02", "9", "'=evil()", "1", "0", "0", "0", "0", "1"},
		{"2025-02", "", "Sin asignar", "2", "0", "0", "0", "0", "2"},
		{"2025-02", "", "Total", "4", "2", "0", "3", "4", "13"},
	}
	if len(rows) != len(want) {
		t.Fatalf("filas: %d, se esperaban %d\n%q", len(rows), len(want), rows)
	}
	for i := range want {
		if !slices.Equal(rows[i], want[i]) {
			t.Errorf("fila %d:\n got %q\nwant %q", i, rows[i], want[i])
		}
	}
}

func TestMonthlyCSVWithoutAgents(t *testing.T) {
	var buf bytes.Buffer
	_ = MonthlyCSV(&buf, &models.MonthlyReport{Month: "2025-04", Agents: []models.MonthlyAgentRow{}})
	rows := readCSV(t, buf.Bytes())
	if len(rows) != 2 || rows[1][2] != "Total" || rows[1][8] != "0" {
		t.Errorf("sin agentes solo queda la fila de totales: %q", rows)
	}
}
