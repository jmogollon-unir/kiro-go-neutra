package handlers

import (
	"net/url"
	"strings"
	"time"

	"ticketflow/internal/export"
	"ticketflow/internal/services"
)

// exportRequest son los parámetros comunes de las exportaciones.
type exportRequest struct {
	Format export.Format
	// BaseName es el nombre del archivo sin extensión, ya validado.
	BaseName string
}

// parseExportOptions lee y valida los parámetros format y filename, y devuelve
// el resto de la consulta sin ellos. Sin format se exporta en CSV; sin filename
// se usa defaultName. Los errores se devuelven como *queryError.
func parseExportOptions(values url.Values, defaultName string) (exportRequest, url.Values, error) {
	rest := url.Values{}
	for k, v := range values {
		if k != "format" && k != "filename" {
			rest[k] = v
		}
	}
	for _, name := range []string{"format", "filename"} {
		if len(values[name]) > 1 {
			return exportRequest{}, nil, &queryError{name, "no puede repetirse"}
		}
	}

	req := exportRequest{Format: export.CSV}
	if raw := strings.TrimSpace(values.Get("format")); raw != "" {
		f, ok := export.ParseFormat(raw)
		if !ok {
			return req, nil, &queryError{"format", "debe ser csv, pdf o zip"}
		}
		req.Format = f
	}
	name, err := export.SafeBaseName(values.Get("filename"), req.Format, defaultName)
	if err != nil {
		return req, nil, &queryError{"filename", err.Error()}
	}
	req.BaseName = name
	return req, rest, nil
}

// parseTicketExport interpreta una exportación de tickets: los mismos criterios
// de búsqueda que el listado (menos limit y offset, que no tienen sentido aquí)
// más format y filename.
func parseTicketExport(values url.Values, now time.Time) (exportRequest, services.TicketQuery, error) {
	req, rest, err := parseExportOptions(values, "tickets-"+now.UTC().Format("2006-01-02"))
	if err != nil {
		return req, services.TicketQuery{}, err
	}
	q, err := parseTicketQuery(rest)
	if err != nil {
		return req, q, err
	}
	for _, p := range []string{"limit", "offset"} {
		if strings.TrimSpace(rest.Get(p)) != "" {
			return req, q, &queryError{p, "no se admite en las exportaciones: se exportan todos los tickets que cumplan la búsqueda"}
		}
	}
	return req, q, nil
}

// reportQueryParams son los parámetros del informe mensual.
var reportQueryParams = map[string]bool{"month": true, "organization_id": true}

// parseMonthlyQuery interpreta los parámetros del informe mensual.
func parseMonthlyQuery(values url.Values) (services.MonthlyQuery, error) {
	var q services.MonthlyQuery
	for name, vals := range values {
		if !reportQueryParams[name] {
			return q, &queryError{name, "parámetro desconocido"}
		}
		if len(vals) > 1 {
			return q, &queryError{name, "no puede repetirse"}
		}
	}
	q.Month = strings.TrimSpace(values.Get("month"))
	if v := strings.TrimSpace(values.Get("organization_id")); v != "" {
		id, err := parseID(v)
		if err != nil {
			return q, &queryError{"organization_id", "debe ser un identificador numérico"}
		}
		q.OrganizationID = id
	}
	return q, nil
}

// parseMonthlyExport interpreta una exportación del informe mensual. El nombre
// por defecto lleva el mes pedido, o el actual si no se indica.
func parseMonthlyExport(values url.Values, now time.Time) (exportRequest, services.MonthlyQuery, error) {
	month := strings.TrimSpace(values.Get("month"))
	if month == "" {
		month = now.UTC().Format("2006-01")
	}
	// Un mes mal formado se rechaza después, con su mensaje propio; para el nombre
	// por defecto solo se usa si tiene un aspecto razonable.
	nameMonth := month
	if _, err := time.Parse("2006-01", month); err != nil {
		nameMonth = now.UTC().Format("2006-01")
	}
	req, rest, err := parseExportOptions(values, "informe-mensual-"+nameMonth)
	if err != nil {
		return req, services.MonthlyQuery{}, err
	}
	q, err := parseMonthlyQuery(rest)
	return req, q, err
}
