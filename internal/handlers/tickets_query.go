package handlers

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
)

// queryError es un parámetro de búsqueda mal formado.
type queryError struct {
	Param   string
	Message string
}

func (e *queryError) Error() string { return e.Param + ": " + e.Message }

// ticketQueryParams son los únicos parámetros que aceptan el listado y el
// recuento por estado. Cualquier otro se rechaza para que un nombre mal
// escrito no se ignore sin avisar.
var ticketQueryParams = map[string]bool{
	"q": true, "status": true, "priority": true, "category": true, "tag": true,
	"assignee_id": true, "organization_id": true,
	"created_from": true, "created_to": true, "updated_from": true, "updated_to": true,
	"sort": true, "dir": true, "limit": true, "offset": true,
}

// parseTicketQuery convierte los parámetros de la URL en una consulta de
// tickets. Los parámetros vacíos se ignoran (los formularios HTML envían todos
// los campos). status, priority y tag admiten repetirse o separarse con comas;
// el resto solo pueden aparecer una vez. Solo comprueba el formato: los valores
// (estados, campo de ordenación...) los valida el servicio.
func parseTicketQuery(values url.Values) (services.TicketQuery, error) {
	var q services.TicketQuery

	for name, vals := range values {
		if !ticketQueryParams[name] {
			return q, &queryError{name, "parámetro desconocido"}
		}
		if len(vals) > 1 && name != "status" && name != "priority" && name != "tag" {
			return q, &queryError{name, "no puede repetirse"}
		}
	}
	one := func(name string) string { return strings.TrimSpace(values.Get(name)) }
	many := func(name string) []string {
		var out []string
		for _, v := range values[name] {
			for _, part := range strings.Split(v, ",") {
				if part = strings.TrimSpace(part); part != "" {
					out = append(out, part)
				}
			}
		}
		return out
	}

	q.Q = one("q")
	q.Category = one("category")
	q.Sort = one("sort")
	q.Dir = one("dir")
	q.Tags = many("tag")
	for _, s := range many("status") {
		q.Statuses = append(q.Statuses, models.TicketStatus(s))
	}
	for _, p := range many("priority") {
		q.Priorities = append(q.Priorities, models.TicketPriority(p))
	}

	var err error
	if v := one("assignee_id"); v == "none" {
		q.Unassigned = true
	} else if v != "" {
		if q.AssigneeID, err = parseID(v); err != nil {
			return q, &queryError{"assignee_id", "debe ser un identificador numérico o «none»"}
		}
	}
	if v := one("organization_id"); v != "" {
		if q.OrganizationID, err = parseID(v); err != nil {
			return q, &queryError{"organization_id", "debe ser un identificador numérico"}
		}
	}
	for _, d := range []struct {
		name     string
		dst      **time.Time
		endOfDay bool
	}{
		{"created_from", &q.CreatedFrom, false},
		{"created_to", &q.CreatedTo, true},
		{"updated_from", &q.UpdatedFrom, false},
		{"updated_to", &q.UpdatedTo, true},
	} {
		v := one(d.name)
		if v == "" {
			continue
		}
		t, err := parseQueryTime(v, d.endOfDay)
		if err != nil {
			return q, &queryError{d.name, "debe ser una fecha AAAA-MM-DD o RFC 3339"}
		}
		*d.dst = &t
	}
	if q.Limit, err = parseCount(one("limit")); err != nil {
		return q, &queryError{"limit", "debe ser un entero no negativo"}
	}
	if q.Offset, err = parseCount(one("offset")); err != nil {
		return q, &queryError{"offset", "debe ser un entero no negativo"}
	}
	return q, nil
}

func parseID(v string) (*int64, error) {
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return nil, fmt.Errorf("identificador no válido")
	}
	return &id, nil
}

func parseCount(v string) (int, error) {
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("número no válido")
	}
	return n, nil
}

// parseQueryTime lee una fecha AAAA-MM-DD o un instante RFC 3339, en UTC. Con
// endOfDay, una fecha sin hora se interpreta como el último segundo de ese
// día, de modo que el límite superior incluye el día completo.
func parseQueryTime(v string, endOfDay bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC(), nil
	}
	d, err := time.Parse("2006-01-02", v)
	if err != nil {
		return time.Time{}, err
	}
	if endOfDay {
		d = d.Add(24*time.Hour - time.Second)
	}
	return d.UTC(), nil
}
