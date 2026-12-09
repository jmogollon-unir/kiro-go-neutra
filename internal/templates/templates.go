// Package templates contiene las plantillas HTML del panel web y el renderizador.
package templates

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"

	"ticketflow/internal/models"
)

//go:embed *.html
var pageFiles embed.FS

//go:embed static
var staticFiles embed.FS

// pages son las plantillas de página; cada una se combina con layout.html.
var pages = []string{
	"login", "register", "forgot_password", "reset_password", "home",
	"organizations", "users", "invite", "accept_invitation", "error",
	"tickets", "ticket_form", "export", "audit",
}

// Option es una opción de un desplegable.
type Option struct {
	Value string
	Label string
}

// FormatOption es un formato de exportación que se ofrece en el formulario.
type FormatOption struct {
	Value string
	Label string
}

// StatusCount es el número de tickets de un estado, con el enlace al listado filtrado.
type StatusCount struct {
	Status models.TicketStatus
	Count  int
	URL    string
}

// SortOption es un campo por el que se puede ordenar el listado de tickets.
type SortOption struct {
	Value string
	Label string
}

// Page son los datos de todas las plantillas. Cada página usa solo los campos que le interesan.
type Page struct {
	Title string
	// User es el usuario autenticado, si lo hay.
	User *models.User
	// Notice es un mensaje informativo.
	Notice string
	// Error es un error general del formulario.
	Error string
	// FieldErrors son los errores por campo.
	FieldErrors map[string]string
	// Form son los valores que el usuario escribió (nunca contraseñas ni códigos).
	Form map[string]string

	// Organization es la organización de la página de usuarios o de invitación.
	Organization *models.Organization
	// Organizations es el listado de organizaciones.
	Organizations []*models.Organization
	// Members es el listado de usuarios de una organización.
	Members []*models.User
	// Roles son los roles asignables dentro de una organización.
	Roles []models.Role
	// Invitation y Token se usan en la página de aceptación de invitaciones.
	Invitation *models.InvitationInfo
	Token      string

	// Tickets.
	Tickets    []*models.Ticket
	Ticket     *models.Ticket
	Priorities []models.TicketPriority
	Statuses   []models.TicketStatus
	// StatusChoices son los estados a los que el usuario puede cambiar el ticket.
	StatusChoices []models.TicketStatus
	// Filters son los valores del formulario de búsqueda tal y como llegaron.
	Filters          map[string]string
	SelectedStatus   map[models.TicketStatus]bool
	SelectedPriority map[models.TicketPriority]bool
	StatusCounts     []StatusCount
	SortOptions      []SortOption
	// SortLinks son los enlaces de las cabeceras de columna, por campo.
	SortLinks map[string]string
	// Assignees son los agentes a los que se puede asignar o por los que se puede filtrar.
	Assignees []*models.User
	// CurrentAssignee es el agente asignado al ticket que se edita (0 si no hay).
	CurrentAssignee  int64
	CanAssign        bool
	CanDelete        bool
	ShowOrganization bool
	PrevURL          string
	NextURL          string

	// Auditoría.
	AuditEvents  []*models.AuditEvent
	AuditOptions []Option
	EntityTypes  []string

	// Exportación.
	ExportURL     string
	ExportFormats []FormatOption
	MaxExportRows int

	// Paginación.
	Total      int
	Offset     int
	HasPrev    bool
	HasNext    bool
	PrevOffset int
	NextOffset int
}

// Renderer compila las plantillas una vez y las ejecuta por nombre.
type Renderer struct {
	pages map[string]*template.Template
}

// New compila todas las plantillas del panel.
func New() (*Renderer, error) {
	r := &Renderer{pages: make(map[string]*template.Template, len(pages))}
	for _, name := range pages {
		t, err := template.ParseFS(pageFiles, "layout.html", "ticket_filters.html", name+".html")
		if err != nil {
			return nil, fmt.Errorf("compilar plantilla %s: %w", name, err)
		}
		r.pages[name] = t
	}
	return r, nil
}

// Render escribe la página con el código de estado indicado. Primero se genera
// en un búfer, de modo que un error de plantilla no deja una respuesta a medias.
func (r *Renderer) Render(w http.ResponseWriter, status int, name string, data Page) error {
	t, ok := r.pages[name]
	if !ok {
		return fmt.Errorf("plantilla desconocida: %s", name)
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		return fmt.Errorf("ejecutar plantilla %s: %w", name, err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := buf.WriteTo(w)
	return err
}

// Static devuelve un handler que sirve los archivos estáticos (CSS) embebidos.
func Static() (http.Handler, error) {
	sub, err := fs.Sub(staticFiles, "static")
	if err != nil {
		return nil, fmt.Errorf("abrir archivos estáticos: %w", err)
	}
	return http.FileServerFS(sub), nil
}
