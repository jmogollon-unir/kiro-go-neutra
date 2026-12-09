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

// OrganizationRoles son los roles que se pueden asignar dentro de una
// organización. El administrador global no pertenece a ninguna.
var OrganizationRoles = []Role{RoleOrgAdmin, RoleAgent, RoleCustomer}

// Valid indica si el rol es uno de los cuatro roles definidos.
func (r Role) Valid() bool {
	switch r {
	case RoleGlobalAdmin, RoleOrgAdmin, RoleAgent, RoleCustomer:
		return true
	}
	return false
}

// IsOrganizationRole indica si el rol puede asignarse a un miembro de una organización.
func (r Role) IsOrganizationRole() bool {
	return r.Valid() && r != RoleGlobalAdmin
}

// RequiresOrganization indica si el rol exige pertenecer a una organización.
// Los clientes pueden existir sin organización (cuentas de autorregistro).
func (r Role) RequiresOrganization() bool {
	return r == RoleOrgAdmin || r == RoleAgent
}

// Label es el nombre del rol para mostrarlo en el panel.
func (r Role) Label() string {
	switch r {
	case RoleGlobalAdmin:
		return "Administrador global"
	case RoleOrgAdmin:
		return "Administrador de organización"
	case RoleAgent:
		return "Agente de soporte"
	case RoleCustomer:
		return "Cliente"
	}
	return string(r)
}

// User es una cuenta de la plataforma. El hash de la contraseña nunca se serializa.
type User struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
	Role  Role   `json:"role"`
	// OrganizationID es nil para el administrador global y para los clientes
	// que se registraron por su cuenta.
	OrganizationID *int64 `json:"organization_id"`
	// Active es el estado propio de la cuenta. Una cuenta desactivada no puede
	// iniciar sesión ni usar sus tokens.
	Active       bool      `json:"active"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`

	// OrganizationActive es false si la organización del usuario está
	// desactivada. Es true para los usuarios sin organización.
	OrganizationActive bool `json:"-"`
}

// CanSignIn indica si la cuenta puede iniciar sesión: ella y su organización deben estar activas.
func (u *User) CanSignIn() bool {
	return u.Active && u.OrganizationActive
}

// IsGlobalAdmin indica si el usuario es administrador global.
func (u *User) IsGlobalAdmin() bool { return u.Role == RoleGlobalAdmin }

// CanManageUsers indica si el rol incluye la gestión de usuarios.
func (u *User) CanManageUsers() bool {
	return u.Role == RoleGlobalAdmin || u.Role == RoleOrgAdmin
}

// BelongsTo indica si el usuario pertenece a la organización indicada.
func (u *User) BelongsTo(orgID int64) bool {
	return u.OrganizationID != nil && *u.OrganizationID == orgID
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
