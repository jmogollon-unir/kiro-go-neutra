package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"ticketflow/internal/export"
	"ticketflow/internal/models"
	"ticketflow/internal/services"
	"ticketflow/internal/templates"
)

// webReports agrupa la página de exportación del panel y sus descargas.
type webReports struct {
	*webTickets
	reports ReportService
	now     func() time.Time
}

func exportFormatOptions() []templates.FormatOption {
	opts := make([]templates.FormatOption, len(export.Formats))
	for i, f := range export.Formats {
		opts[i] = templates.FormatOption{Value: string(f), Label: f.Label()}
	}
	return opts
}

// monthlyFieldKey traduce el nombre de un parámetro del formulario del informe
// mensual al nombre con el que se muestra el error junto a su campo.
func monthlyFieldKey(param string) string { return "monthly_" + param }

// renderExportPage muestra la página de exportación. values son los criterios
// con los que se rellena el formulario de tickets; fieldErrors, los errores por campo.
func (h *webReports) renderExportPage(w http.ResponseWriter, r *http.Request, user *models.User, status int, values url.Values, fieldErrors map[string]string, errMsg string) {
	p := templates.Page{
		Title:         "Exportar",
		User:          user,
		Error:         errMsg,
		FieldErrors:   fieldErrors,
		ExportFormats: exportFormatOptions(),
		MaxExportRows: h.reports.MaxRows(),
	}
	fillTicketFilters(&p, values)
	p.Form = map[string]string{
		"format":           values.Get("format"),
		"filename":         values.Get("filename"),
		"monthly_month":    h.now().UTC().Format("2006-01"),
		"monthly_format":   values.Get("monthly_format"),
		"monthly_filename": values.Get("monthly_filename"),
	}
	if m := values.Get("monthly_month"); m != "" {
		p.Form["monthly_month"] = m
	}
	if err := h.loadAssignees(r, user, &p); err != nil {
		h.fail(w, user, err)
		return
	}
	h.render(w, status, "export", p)
}

func (h *webReports) page(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	h.renderExportPage(w, r, user, http.StatusOK, r.URL.Query(), nil, "")
}

// failExport muestra el error de una descarga que no se pudo generar. Los
// errores de formato y nombre se muestran junto a su campo; el resto, en un aviso.
func (h *webReports) failExport(w http.ResponseWriter, r *http.Request, user *models.User, values url.Values, monthly bool, err error) {
	var (
		qe *queryError
		ve *services.ValidationError
	)
	fields := map[string]string{}
	status, msg := http.StatusBadRequest, ""
	switch {
	case errors.As(err, &qe):
		if qe.Param == "format" || qe.Param == "filename" || (monthly && qe.Param == "month") {
			key := qe.Param
			if monthly {
				key = monthlyFieldKey(key)
			}
			fields[key] = qe.Message
		} else {
			msg = "Búsqueda no válida: " + qe.Error() + "."
		}
	case errors.As(err, &ve):
		if monthly && ve.Fields["month"] != "" {
			fields[monthlyFieldKey("month")] = ve.Fields["month"]
		} else {
			msg = "Búsqueda no válida: " + ve.Error() + "."
		}
	case errors.Is(err, services.ErrExportTooLarge):
		status = http.StatusUnprocessableEntity
		msg = fmt.Sprintf("La exportación supera el máximo de %d tickets. Acota la búsqueda con algún filtro.", h.reports.MaxRows())
	default:
		h.fail(w, user, err)
		return
	}
	if monthly {
		// El formulario del informe usa sus propios valores; los filtros de tickets se conservan vacíos.
		values = url.Values{
			"monthly_month":    {values.Get("month")},
			"monthly_format":   {values.Get("format")},
			"monthly_filename": {values.Get("filename")},
		}
	}
	h.renderExportPage(w, r, user, status, values, fields, msg)
}

func (h *webReports) downloadTickets(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	values := r.URL.Query()
	now := h.now()
	req, q, err := parseTicketExport(values, now)
	if err != nil {
		h.failExport(w, r, user, values, false, err)
		return
	}
	res, err := ticketsExport(r, h.reports, h.log, user, req, q, now)
	if err != nil {
		h.failExport(w, r, user, values, false, err)
		return
	}
	writeExport(w, res)
}

func (h *webReports) downloadMonthly(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	values := r.URL.Query()
	now := h.now()
	req, q, err := parseMonthlyExport(values, now)
	if err != nil {
		h.failExport(w, r, user, values, true, err)
		return
	}
	res, err := monthlyExport(r, h.reports, h.log, user, req, q, now)
	if err != nil {
		h.failExport(w, r, user, values, true, err)
		return
	}
	writeExport(w, res)
}

// exportLink devuelve la URL de la página de exportación con los criterios de
// búsqueda actuales, sin paginación ni avisos.
func exportLink(values url.Values) string {
	v := url.Values{}
	for k, vals := range values {
		switch k {
		case "offset", "limit", "notice", "format", "filename":
			continue
		}
		v[k] = vals
	}
	if len(v) == 0 {
		return "/app/export"
	}
	return "/app/export?" + v.Encode()
}
