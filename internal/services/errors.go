// Package services contiene la lógica de negocio de TicketFlow.
package services

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	// ErrEmailTaken indica que el correo ya pertenece a otra cuenta.
	ErrEmailTaken = errors.New("el correo ya está registrado")
	// ErrInvalidCredentials indica correo o contraseña incorrectos. No distingue
	// entre ambos casos para no revelar qué correos existen.
	ErrInvalidCredentials = errors.New("correo o contraseña incorrectos")
	// ErrInvalidToken indica un token de acceso ausente, desconocido o expirado.
	ErrInvalidToken = errors.New("token de acceso no válido o expirado")
	// ErrInvalidResetCode indica un código de recuperación incorrecto, usado,
	// expirado o con los intentos agotados. No distingue entre estos casos.
	ErrInvalidResetCode = errors.New("código de recuperación no válido o expirado")
)

// ValidationError agrupa los errores de validación por campo.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string {
	keys := make([]string, 0, len(e.Fields))
	for k := range e.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s: %s", k, e.Fields[k]))
	}
	return "datos no válidos (" + strings.Join(parts, "; ") + ")"
}

// validation acumula errores de campo y los convierte en un *ValidationError.
type validation map[string]string

func (v validation) add(field, msg string) {
	if _, exists := v[field]; !exists {
		v[field] = msg
	}
}

func (v validation) err() error {
	if len(v) == 0 {
		return nil
	}
	return &ValidationError{Fields: v}
}
