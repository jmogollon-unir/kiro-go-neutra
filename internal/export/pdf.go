package export

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"

	"ticketflow/internal/models"
)

// Meta son los datos que aparecen en la cabecera de los PDF.
type Meta struct {
	GeneratedAt time.Time
	// GeneratedBy es el nombre del usuario que pidió el documento.
	GeneratedBy string
}

const (
	pageMargin = 15.0
	rowHeight  = 7.0
	textPad    = 1.5
	// contentWidth es el ancho útil de la página A4 con los márgenes (mm).
	contentWidth = 180.0
)

// column es una columna de una tabla del PDF.
type column struct {
	title string
	width float64
	align string
}

// pdfDoc envuelve fpdf con las convenciones comunes de los documentos.
type pdfDoc struct {
	pdf     *fpdf.Fpdf
	tr      func(string) string
	columns []column
}

// newPDFDoc crea un documento A4 con título, líneas de resumen, tabla con la
// cabecera repetida en cada página y pie con el número de página. Usa las
// fuentes estándar de PDF; fpdf traduce el texto UTF-8 a Windows-1252, que cubre
// el español. Los caracteres que no están en esa tabla se sustituyen por un punto.
func newPDFDoc(title string, lines []string, columns []column, meta Meta) *pdfDoc {
	pdf := fpdf.New("P", "mm", "A4", "")
	d := &pdfDoc{pdf: pdf, tr: pdf.UnicodeTranslatorFromDescriptor(""), columns: columns}

	pdf.SetTitle(title, true)
	pdf.SetAuthor("TicketFlow", true)
	pdf.SetCreator("TicketFlow", true)
	if !meta.GeneratedAt.IsZero() {
		pdf.SetCreationDate(meta.GeneratedAt.UTC())
		pdf.SetModificationDate(meta.GeneratedAt.UTC())
	}
	pdf.SetMargins(pageMargin, pageMargin, pageMargin)
	pdf.SetAutoPageBreak(true, 18)
	pdf.AliasNbPages("")

	pdf.SetHeaderFunc(func() {
		if pdf.PageNo() == 1 {
			pdf.SetFont("Helvetica", "B", 16)
			pdf.SetTextColor(29, 53, 87)
			pdf.CellFormat(0, 10, d.tr(title), "", 1, "L", false, 0, "")
			pdf.SetFont("Helvetica", "", 9)
			pdf.SetTextColor(91, 104, 117)
			for _, l := range lines {
				pdf.CellFormat(0, 5, d.fit(l, contentWidth), "", 1, "L", false, 0, "")
			}
			pdf.Ln(4)
		}
		d.tableHeader()
	})
	pdf.SetFooterFunc(func() {
		pdf.SetY(-12)
		pdf.SetFont("Helvetica", "I", 8)
		pdf.SetTextColor(91, 104, 117)
		pdf.CellFormat(0, 8, d.tr(fmt.Sprintf("TicketFlow · Página %d de {nb}", pdf.PageNo())), "", 0, "C", false, 0, "")
	})
	pdf.AddPage()
	return d
}

// fit traduce el texto y lo acorta con «...» para que quepa en el ancho dado (mm).
func (d *pdfDoc) fit(s string, width float64) string {
	t := d.tr(strings.Join(strings.Fields(s), " "))
	if d.pdf.GetStringWidth(t) <= width-2*textPad {
		return t
	}
	for len(t) > 0 && d.pdf.GetStringWidth(t+"...") > width-2*textPad {
		t = t[:len(t)-1] // cada carácter ocupa un byte en Windows-1252
	}
	return strings.TrimRight(t, " ") + "..."
}

func (d *pdfDoc) tableHeader() {
	pdf := d.pdf
	pdf.SetFont("Helvetica", "B", 9)
	pdf.SetFillColor(29, 53, 87)
	pdf.SetTextColor(255, 255, 255)
	pdf.SetDrawColor(29, 53, 87)
	for _, c := range d.columns {
		pdf.CellFormat(c.width, rowHeight, d.tr(c.title), "1", 0, c.align, true, 0, "")
	}
	pdf.Ln(-1)
}

// row escribe una fila de la tabla. Los textos se acortan para caber en su columna.
func (d *pdfDoc) row(cells []string, shaded, bold bool) {
	pdf := d.pdf
	style := ""
	if bold {
		style = "B"
	}
	pdf.SetFont("Helvetica", style, 9)
	pdf.SetTextColor(29, 39, 51)
	pdf.SetDrawColor(205, 211, 218)
	pdf.SetFillColor(243, 245, 248)
	for i, c := range d.columns {
		pdf.CellFormat(c.width, rowHeight, d.fit(cells[i], c.width), "1", 0, c.align, shaded, 0, "")
	}
	pdf.Ln(-1)
}

func (d *pdfDoc) note(text string) {
	d.pdf.SetFont("Helvetica", "I", 10)
	d.pdf.SetTextColor(91, 104, 117)
	d.pdf.Ln(2)
	d.pdf.CellFormat(0, 8, d.tr(text), "", 1, "L", false, 0, "")
}

func (d *pdfDoc) write(w io.Writer) error {
	if err := d.pdf.Output(w); err != nil {
		return err
	}
	return d.pdf.Error()
}

func generatedLine(meta Meta) string {
	line := "Generado el " + meta.GeneratedAt.UTC().Format("02/01/2006 15:04") + " UTC"
	if meta.GeneratedBy != "" {
		line += " por " + meta.GeneratedBy
	}
	return line
}

// TicketsPDF escribe el resumen de tickets: número, título, estado, prioridad
// y fecha de creación. Los títulos largos se acortan; el texto completo está en el CSV.
func TicketsPDF(w io.Writer, tickets []*models.Ticket, meta Meta) error {
	d := newPDFDoc("Resumen de tickets",
		[]string{generatedLine(meta), fmt.Sprintf("%d ticket(s)", len(tickets))},
		[]column{
			{"#", 14, "R"}, {"Título", 88, "L"}, {"Estado", 28, "L"}, {"Prioridad", 24, "L"}, {"Fecha", 26, "C"},
		}, meta)
	for i, t := range tickets {
		d.row([]string{
			strconv.FormatInt(t.ID, 10), t.Title, t.Status.Label(), t.Priority.Label(), t.CreatedAt.UTC().Format("02/01/2006"),
		}, i%2 == 1, false)
	}
	if len(tickets) == 0 {
		d.note("No hay tickets que coincidan con la búsqueda.")
	}
	return d.write(w)
}

var monthNames = [...]string{
	"enero", "febrero", "marzo", "abril", "mayo", "junio",
	"julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre",
}

// MonthTitle devuelve el mes de un informe en español, por ejemplo «febrero de 2025».
func MonthTitle(r *models.MonthlyReport) string {
	return fmt.Sprintf("%s de %d", monthNames[r.From.Month()-1], r.From.Year())
}

// MonthlyPDF escribe el informe mensual: tickets creados en el mes por agente y estado.
func MonthlyPDF(w io.Writer, r *models.MonthlyReport, meta Meta) error {
	d := newPDFDoc("Informe mensual de tickets",
		[]string{
			"Mes: " + MonthTitle(r),
			"Tickets creados en el mes, por agente asignado y estado actual.",
			generatedLine(meta),
		},
		[]column{
			{"Agente", 60, "L"}, {"Abiertos", 20, "R"}, {"En progreso", 20, "R"}, {"En espera", 20, "R"},
			{"Resueltos", 20, "R"}, {"Cerrados", 20, "R"}, {"Total", 20, "R"},
		}, meta)
	cells := func(name string, row models.MonthlyAgentRow) []string {
		return []string{
			name, strconv.Itoa(row.Open), strconv.Itoa(row.InProgress), strconv.Itoa(row.OnHold),
			strconv.Itoa(row.Resolved), strconv.Itoa(row.Closed), strconv.Itoa(row.Total),
		}
	}
	for i, row := range r.Agents {
		name := row.AgentName
		if row.AgentID == nil {
			name = UnassignedLabel
		}
		d.row(cells(name, row), i%2 == 1, false)
	}
	if len(r.Agents) == 0 {
		d.note("No hay tickets creados en este mes.")
	}
	d.row(cells(TotalLabel, r.Totals), false, true)
	return d.write(w)
}
