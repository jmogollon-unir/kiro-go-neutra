package export

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"ticketflow/internal/models"
)

func ticketsPDF(t *testing.T, tickets []*models.Ticket) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := TicketsPDF(&buf, tickets, meta0); err != nil {
		t.Fatal(err)
	}
	checkPDF(t, buf.Bytes())
	return buf.Bytes()
}

func TestTicketsPDFContent(t *testing.T) {
	a := ticket(7, "VPN caída")
	a.Status, a.Priority = models.StatusInProgress, models.PriorityUrgent
	b := ticket(12, "Impresora atascada")
	b.Status, b.Priority = models.StatusClosed, models.PriorityLow
	b.CreatedAt = time.Date(2025, 3, 5, 9, 0, 0, 0, time.UTC)

	data := ticketsPDF(t, []*models.Ticket{a, b})
	text := pdfText(t, data)
	for _, want := range []string{
		"Resumen de tickets", "2 ticket(s)", "Generado el 10/03/2025 12:00 UTC por Ana Pérez",
		"Título", "Estado", "Prioridad", "Fecha",
		"7", "VPN caída", "En progreso", "Urgente", "01/02/2025",
		"12", "Impresora atascada", "Cerrado", "Baja", "05/03/2025",
		"TicketFlow · Página 1 de 1",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("falta %q en el PDF:\n%s", want, text)
		}
	}
	if pdfPages(t, data) != 1 {
		t.Errorf("páginas: %d", pdfPages(t, data))
	}
	// El resumen solo lleva título, estado, prioridad y fecha: no la descripción.
	if strings.Contains(text, "Descripción de") {
		t.Error("el PDF no debe incluir las descripciones")
	}
}

// pdfInfo devuelve un campo de texto de los metadatos del PDF (Title, Author...),
// que fpdf guarda como cadena UTF-16BE precedida de la marca FE FF.
func pdfInfo(t *testing.T, data []byte, field string) string {
	t.Helper()
	start := bytes.Index(data, []byte("/"+field+" (\xfe\xff"))
	if start < 0 {
		t.Fatalf("falta /%s en el PDF", field)
	}
	raw := data[start+len(field)+5:] // "/Campo (" y la marca FE FF
	raw = raw[:bytes.Index(raw, []byte(")\n"))]
	units := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		units = append(units, uint16(raw[i])<<8|uint16(raw[i+1]))
	}
	return string(utf16.Decode(units))
}

func TestTicketsPDFMetadata(t *testing.T) {
	data := ticketsPDF(t, []*models.Ticket{ticket(1, "T")})
	if !bytes.Contains(data, []byte("D:20250310120000")) {
		t.Errorf("la fecha de creación del documento debe ser la indicada")
	}
	if got := pdfInfo(t, data, "Author"); got != "TicketFlow" {
		t.Errorf("autor: %q", got)
	}
	if got := pdfInfo(t, data, "Title"); got != "Resumen de tickets" {
		t.Errorf("título: %q", got)
	}
}

func TestTicketsPDFContentIsRepeatable(t *testing.T) {
	// fpdf no garantiza que los bytes sean idénticos entre ejecuciones (serializa
	// algún mapa sin orden fijo), pero el contenido visible sí debe serlo.
	in := []*models.Ticket{ticket(1, "Uno"), ticket(2, "Dos")}
	if a, b := pdfText(t, ticketsPDF(t, in)), pdfText(t, ticketsPDF(t, in)); a != b {
		t.Errorf("el texto del PDF cambia entre ejecuciones:\n%s\n---\n%s", a, b)
	}
}

func TestTicketsPDFSpanishCharactersAndSpecials(t *testing.T) {
	for _, title := range []string{
		"Sesión caducada: ñandú ¿Qué? ¡Ya! Óscar Núñez",
		"Cobro de 20 € — “comillas” y …",
		`Paréntesis (anidados (así)) y barra \ invertida`,
		"Mayúsculas: ÁÉÍÓÚ Ü Ñ",
	} {
		text := pdfText(t, ticketsPDF(t, []*models.Ticket{ticket(1, title)}))
		if !strings.Contains(text, title) {
			t.Errorf("el título %q no aparece íntegro en el PDF:\n%s", title, text)
		}
	}
}

func TestTicketsPDFHandlesCharactersOutsideTheFontEncoding(t *testing.T) {
	// El alfabeto japonés y los emoji no existen en las fuentes estándar de PDF.
	// No debe fallar: se sustituyen y el resto del texto se conserva.
	text := pdfText(t, ticketsPDF(t, []*models.Ticket{ticket(1, "Servidor 日本語 caído 😀")}))
	if !strings.Contains(text, "Servidor") || !strings.Contains(text, "caído") {
		t.Errorf("el texto representable debe conservarse: %s", text)
	}
	if strings.Contains(text, "日") || strings.Contains(text, "😀") {
		t.Error("los caracteres no representables deben sustituirse")
	}
}

func TestTicketsPDFTruncatesLongTitlesToFitTheColumn(t *testing.T) {
	long := "Título larguísimo " + strings.Repeat("palabra ", 60) + "FINAL-UNICO"
	text := pdfText(t, ticketsPDF(t, []*models.Ticket{ticket(1, long)}))
	if !strings.Contains(text, "Título larguísimo palabra") || !strings.Contains(text, "...") {
		t.Errorf("el título largo debe acortarse con puntos suspensivos:\n%s", text)
	}
	if strings.Contains(text, "FINAL-UNICO") {
		t.Error("el final del título largo no cabe y no debe aparecer")
	}
	// Un título que cabe no se toca.
	if text := pdfText(t, ticketsPDF(t, []*models.Ticket{ticket(1, "Corto")})); strings.Contains(text, "...") {
		t.Error("un título corto no debe acortarse")
	}
}

func TestTicketsPDFCollapsesWhitespaceInTitles(t *testing.T) {
	text := pdfText(t, ticketsPDF(t, []*models.Ticket{ticket(1, "Dos   espacios\ty\ttabulador")}))
	if !strings.Contains(text, "Dos espacios y tabulador") {
		t.Errorf("espacios sin colapsar:\n%s", text)
	}
}

func TestTicketsPDFPaginatesAndRepeatsTheTableHeader(t *testing.T) {
	var tickets []*models.Ticket
	for i := 1; i <= 120; i++ {
		tickets = append(tickets, ticket(int64(i), fmt.Sprintf("Ticket número %03d", i)))
	}
	data := ticketsPDF(t, tickets)
	pages := pdfPages(t, data)
	if pages < 3 {
		t.Fatalf("120 filas deben ocupar varias páginas: %d", pages)
	}
	text := pdfText(t, data)
	if got := strings.Count(text, "Prioridad"); got != pages {
		t.Errorf("la cabecera de la tabla debe repetirse en cada página: %d veces en %d páginas", got, pages)
	}
	if got := strings.Count(text, "Resumen de tickets"); got != 1 {
		t.Errorf("el título solo va en la primera página: %d veces", got)
	}
	for _, want := range []string{"Ticket número 001", "Ticket número 060", "Ticket número 120", "120 ticket(s)"} {
		if !strings.Contains(text, want) {
			t.Errorf("falta %q", want)
		}
	}
	for p := 1; p <= pages; p++ {
		if !strings.Contains(text, fmt.Sprintf("Página %d de %d", p, pages)) {
			t.Errorf("falta el pie de la página %d de %d", p, pages)
		}
	}
	if strings.Contains(text, "{nb}") {
		t.Error("el marcador del total de páginas debe sustituirse")
	}
}

func TestTicketsPDFEmpty(t *testing.T) {
	for _, in := range [][]*models.Ticket{nil, {}} {
		text := pdfText(t, ticketsPDF(t, in))
		if !strings.Contains(text, "0 ticket(s)") || !strings.Contains(text, "No hay tickets que coincidan con la búsqueda.") {
			t.Errorf("PDF vacío:\n%s", text)
		}
	}
}

func TestTicketsPDFWithoutGeneratedBy(t *testing.T) {
	var buf bytes.Buffer
	if err := TicketsPDF(&buf, nil, Meta{GeneratedAt: t0}); err != nil {
		t.Fatal(err)
	}
	text := pdfText(t, buf.Bytes())
	if !strings.Contains(text, "Generado el 10/03/2025 12:00 UTC") || strings.Contains(text, " por ") {
		t.Errorf("sin autor no debe haber «por»:\n%s", text)
	}
}

func TestMonthTitle(t *testing.T) {
	for in, want := range map[string]string{
		"2025-01": "enero de 2025", "2025-02": "febrero de 2025", "2024-09": "septiembre de 2024", "2030-12": "diciembre de 2030",
	} {
		from, _ := time.Parse("2006-01", in)
		if got := MonthTitle(&models.MonthlyReport{From: from}); got != want {
			t.Errorf("%s: %q, se esperaba %q", in, got, want)
		}
	}
}

func TestMonthlyPDF(t *testing.T) {
	from := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	r := &models.MonthlyReport{
		Month: "2025-02", From: from, To: from.AddDate(0, 1, 0).Add(-time.Second),
		Agents: []models.MonthlyAgentRow{
			{AgentID: ptr(3), AgentName: "Alicia Agente", Open: 1, InProgress: 2, OnHold: 3, Resolved: 4, Closed: 5, Total: 15},
			{AgentName: "", Open: 2, Total: 2},
		},
		Totals: models.MonthlyAgentRow{Open: 3, InProgress: 2, OnHold: 3, Resolved: 4, Closed: 5, Total: 17},
	}
	var buf bytes.Buffer
	if err := MonthlyPDF(&buf, r, meta0); err != nil {
		t.Fatal(err)
	}
	checkPDF(t, buf.Bytes())
	text := pdfText(t, buf.Bytes())
	for _, want := range []string{
		"Informe mensual de tickets", "Mes: febrero de 2025", "Generado el 10/03/2025 12:00 UTC por Ana Pérez",
		"Agente", "Abiertos", "En progreso", "En espera", "Resueltos", "Cerrados", "Total",
		"Alicia Agente", "Sin asignar", "15", "17",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("falta %q:\n%s", want, text)
		}
	}
	// La fila de totales va al final de la tabla.
	if i, j := strings.Index(text, "Sin asignar"), strings.LastIndex(text, "Total"); i > j {
		t.Error("la fila de totales debe ir después de las de los agentes")
	}
}

func TestMonthlyPDFEmpty(t *testing.T) {
	from := time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	if err := MonthlyPDF(&buf, &models.MonthlyReport{Month: "2025-04", From: from, Agents: []models.MonthlyAgentRow{}}, meta0); err != nil {
		t.Fatal(err)
	}
	text := pdfText(t, buf.Bytes())
	if !strings.Contains(text, "No hay tickets creados en este mes.") || !strings.Contains(text, "abril de 2025") {
		t.Errorf("informe vacío:\n%s", text)
	}
}

func TestMonthlyPDFEscapesAgentNames(t *testing.T) {
	from := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	r := &models.MonthlyReport{Month: "2025-02", From: from, Agents: []models.MonthlyAgentRow{{AgentID: ptr(1), AgentName: "Ana (la) \\ Núñez", Open: 1, Total: 1}}}
	var buf bytes.Buffer
	_ = MonthlyPDF(&buf, r, meta0)
	if text := pdfText(t, buf.Bytes()); !strings.Contains(text, "Ana (la) \\ Núñez") {
		t.Errorf("nombre con caracteres especiales:\n%s", text)
	}
}
