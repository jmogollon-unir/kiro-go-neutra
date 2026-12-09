// Package models contiene las entidades de dominio de TicketFlow.
package models

import "time"

// Role identifica el rol de un usuario en la plataforma.
type Role string

const (
	RoleGlobalAdmin Role = "global_admin"
	RoleOrgAdmin    Role = "org_admin"
	RoleAgent       Role = "agent"
	RoleCustomer    Role = "customer"
)

// Valid indica si el rol es uno de los cuatro roles definidos.
func (r Role) Valid() bool {
	switch r {
	case RoleGlobalAdmin, RoleOrgAdmin, RoleAgent, RoleCustomer:
		return true
	}
	return false
}

// User es una cuenta de la plataforma. El hash de la contraseña nunca se serializa.
type User struct {
	ID           int64     `json:"id"`
	Email        string    `json:"email"`
	Name         string    `json:"name"`
	Role         Role      `json:"role"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
}

// Session es un token de acceso emitido en el inicio de sesión. Solo se
// almacena el hash SHA-256 del token, nunca el token en claro.
type Session struct {
	ID        int64
	UserID    int64
	TokenHash string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// PasswordReset es un código de recuperación de contraseña de un solo uso.
// Solo se almacena el hash del código.
type PasswordReset struct {
	ID        int64
	UserID    int64
	CodeHash  string
	Attempts  int
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
}
