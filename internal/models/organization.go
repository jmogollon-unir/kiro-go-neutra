package models

import "time"

// Organization es una empresa cliente de la plataforma de soporte.
type Organization struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Active    bool      `json:"active"`
	CreatedAt time.Time `json:"created_at"`
}

// Invitation es una invitación pendiente o aceptada para unirse a una
// organización. Solo se almacena el hash del token del enlace.
type Invitation struct {
	ID             int64      `json:"id"`
	OrganizationID int64      `json:"organization_id"`
	Email          string     `json:"email"`
	Role           Role       `json:"role"`
	InvitedBy      int64      `json:"invited_by"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      time.Time  `json:"expires_at"`
	AcceptedAt     *time.Time `json:"accepted_at,omitempty"`
	TokenHash      string     `json:"-"`
}

// InvitationInfo son los datos de una invitación vigente que se muestran a
// quien la recibe antes de aceptarla.
type InvitationInfo struct {
	Email            string
	Role             Role
	OrganizationName string
	ExpiresAt        time.Time
}

// Page es una página de resultados de un listado.
type Page[T any] struct {
	Items  []T `json:"items"`
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}
