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

	// ErrAccountDisabled indica que la cuenta o su organización están
	// desactivadas. Solo se informa tras verificar la contraseña.
	ErrAccountDisabled = errors.New("la cuenta está desactivada")
	// ErrForbidden indica que el rol del usuario no permite la operación.
	ErrForbidden = errors.New("no tienes permiso para realizar esta operación")
	// ErrNotFound indica que el recurso no existe o queda fuera del ámbito del
	// usuario. No distingue ambos casos para no revelar recursos de otras organizaciones.
	ErrNotFound = errors.New("recurso no encontrado")
	// ErrOrganizationNameTaken indica que ya hay una organización con ese nombre.
	ErrOrganizationNameTaken = errors.New("ya existe una organización con ese nombre")
	// ErrOrganizationInactive indica que la operación no es posible porque la
	// organización está desactivada.
	ErrOrganizationInactive = errors.New("la organización está desactivada")
	// ErrSelfModification indica que un usuario intentó cambiar el rol o el
	// estado de su propia cuenta.
	ErrSelfModification = errors.New("no puedes modificar tu propia cuenta")
	// ErrInvalidInvitation indica una invitación inexistente, usada, expirada o
	// de una organización desactivada. No distingue entre estos casos.
	ErrInvalidInvitation = errors.New("la invitación no es válida o ha expirado")
	// ErrOrganizationRequired indica que la operación exige pertenecer a una
	// organización y el usuario no pertenece a ninguna.
	ErrOrganizationRequired = errors.New("debes pertenecer a una organización para crear tickets")
	// ErrExportTooLarge indica que la exportación tiene más tickets que el máximo permitido.
	ErrExportTooLarge = errors.New("la exportación supera el número máximo de tickets; acota la búsqueda")
	// ErrMailFailed indica que no se pudo enviar el correo de invitación.
	ErrMailFailed = errors.New("no se pudo enviar el correo")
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
