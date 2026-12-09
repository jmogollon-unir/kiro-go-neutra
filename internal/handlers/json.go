// Package handlers expone la API REST JSON (/api/v1) y el panel web (/app).
package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"ticketflow/internal/services"
)

// maxBodyBytes limita el tamaño del cuerpo de las peticiones.
const maxBodyBytes = 64 << 10

// apiError es el cuerpo de error de la API.
type apiError struct {
	Error apiErrorBody `json:"error"`
}

type apiErrorBody struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string, fields map[string]string) {
	writeJSON(w, status, apiError{Error: apiErrorBody{Code: code, Message: message, Fields: fields}})
}

// decodeJSON lee un único objeto JSON del cuerpo, rechazando campos
// desconocidos y datos sobrantes. Si falla, responde con el error y devuelve false.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	err := dec.Decode(dst)
	if err == nil {
		// Debe quedar el final del cuerpo; otro valor JSON detrás es un error.
		if _, extra := dec.Token(); !errors.Is(extra, io.EOF) {
			err = errors.New("el cuerpo debe contener un único objeto JSON")
		}
	}
	if err == nil {
		return true
	}

	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "el cuerpo de la petición es demasiado grande", nil)
		return false
	}
	writeError(w, http.StatusBadRequest, "invalid_json", "el cuerpo no es un JSON válido para este endpoint: "+err.Error(), nil)
	return false
}

// writeServiceError traduce un error de servicio a una respuesta HTTP de la API.
func writeServiceError(w http.ResponseWriter, log *slog.Logger, err error) {
	var ve *services.ValidationError
	switch {
	case errors.As(err, &ve):
		writeError(w, http.StatusUnprocessableEntity, "validation_error", "hay campos no válidos", ve.Fields)
	case errors.Is(err, services.ErrEmailTaken):
		writeError(w, http.StatusConflict, "email_taken", err.Error(), nil)
	case errors.Is(err, services.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "invalid_credentials", err.Error(), nil)
	case errors.Is(err, services.ErrInvalidToken):
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeError(w, http.StatusUnauthorized, "invalid_token", err.Error(), nil)
	case errors.Is(err, services.ErrInvalidResetCode):
		writeError(w, http.StatusBadRequest, "invalid_reset_code", err.Error(), nil)
	case errors.Is(err, services.ErrAccountDisabled):
		writeError(w, http.StatusForbidden, "account_disabled", err.Error(), nil)
	case errors.Is(err, services.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", err.Error(), nil)
	case errors.Is(err, services.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error(), nil)
	case errors.Is(err, services.ErrOrganizationNameTaken):
		writeError(w, http.StatusConflict, "organization_exists", err.Error(), nil)
	case errors.Is(err, services.ErrOrganizationInactive):
		writeError(w, http.StatusConflict, "organization_inactive", err.Error(), nil)
	case errors.Is(err, services.ErrSelfModification):
		writeError(w, http.StatusConflict, "self_modification", err.Error(), nil)
	case errors.Is(err, services.ErrInvalidInvitation):
		writeError(w, http.StatusBadRequest, "invalid_invitation", err.Error(), nil)
	case errors.Is(err, services.ErrExportTooLarge):
		writeError(w, http.StatusUnprocessableEntity, "export_too_large", err.Error(), nil)
	case errors.Is(err, services.ErrOrganizationRequired):
		writeError(w, http.StatusForbidden, "organization_required", err.Error(), nil)
	case errors.Is(err, services.ErrMailFailed):
		writeError(w, http.StatusBadGateway, "mail_failed", err.Error(), nil)
	default:
		log.Error("error interno", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "error interno del servidor", nil)
	}
}

// pathID lee un identificador numérico positivo de la ruta. Si no es válido
// responde 404, igual que para un recurso inexistente.
func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "not_found", services.ErrNotFound.Error(), nil)
		return 0, false
	}
	return id, true
}

// pagination lee los parámetros limit y offset de la query. Si alguno no es un
// entero no negativo responde 400.
func pagination(w http.ResponseWriter, r *http.Request) (limit, offset int, ok bool) {
	q := r.URL.Query()
	for _, p := range []struct {
		name string
		dst  *int
	}{{"limit", &limit}, {"offset", &offset}} {
		v := q.Get(p.name)
		if v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "invalid_query", p.name+" debe ser un entero no negativo", nil)
			return 0, 0, false
		}
		*p.dst = n
	}
	return limit, offset, true
}

// writeQueryError responde 400 a los parámetros de búsqueda no válidos y
// delega cualquier otro error en la traducción habitual.
func writeQueryError(w http.ResponseWriter, log *slog.Logger, err error) {
	var (
		qe *queryError
		ve *services.ValidationError
	)
	switch {
	case errors.As(err, &qe):
		writeError(w, http.StatusBadRequest, "invalid_query", "parámetro de búsqueda no válido", map[string]string{qe.Param: qe.Message})
	case errors.As(err, &ve):
		writeError(w, http.StatusBadRequest, "invalid_query", "parámetros de búsqueda no válidos", ve.Fields)
	default:
		writeServiceError(w, log, err)
	}
}
