// Package handlers expone la API REST JSON (/api/v1) y el panel web (/app).
package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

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
	default:
		log.Error("error interno", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "error interno del servidor", nil)
	}
}
