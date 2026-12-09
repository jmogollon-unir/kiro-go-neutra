package models

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRoleHelpers(t *testing.T) {
	cases := []struct {
		role               Role
		orgRole, requireOr bool
		label              string
	}{
		{RoleGlobalAdmin, false, false, "Administrador global"},
		{RoleOrgAdmin, true, true, "Administrador de organización"},
		{RoleAgent, true, true, "Agente de soporte"},
		{RoleCustomer, true, false, "Cliente"},
		{"root", false, false, "root"},
	}
	for _, c := range cases {
		if got := c.role.IsOrganizationRole(); got != c.orgRole {
			t.Errorf("%s.IsOrganizationRole() = %v", c.role, got)
		}
		if got := c.role.RequiresOrganization(); got != c.requireOr {
			t.Errorf("%s.RequiresOrganization() = %v", c.role, got)
		}
		if got := c.role.Label(); got != c.label {
			t.Errorf("%s.Label() = %q", c.role, got)
		}
	}
	if len(OrganizationRoles) != 3 {
		t.Errorf("OrganizationRoles = %v", OrganizationRoles)
	}
	for _, r := range OrganizationRoles {
		if !r.IsOrganizationRole() {
			t.Errorf("%s en OrganizationRoles no es un rol de organización", r)
		}
	}
}

func TestUserPermissionHelpers(t *testing.T) {
	two, three := int64(2), int64(3)
	cases := []struct {
		name                       string
		user                       User
		canSignIn, global, manages bool
	}{
		{"admin global activo", User{Role: RoleGlobalAdmin, Active: true, OrganizationActive: true}, true, true, true},
		{"admin de organización", User{Role: RoleOrgAdmin, OrganizationID: &two, Active: true, OrganizationActive: true}, true, false, true},
		{"agente", User{Role: RoleAgent, OrganizationID: &two, Active: true, OrganizationActive: true}, true, false, false},
		{"cliente", User{Role: RoleCustomer, Active: true, OrganizationActive: true}, true, false, false},
		{"cuenta desactivada", User{Role: RoleAgent, OrganizationID: &two, Active: false, OrganizationActive: true}, false, false, false},
		{"organización desactivada", User{Role: RoleOrgAdmin, OrganizationID: &two, Active: true, OrganizationActive: false}, false, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := c.user
			if u.CanSignIn() != c.canSignIn || u.IsGlobalAdmin() != c.global || u.CanManageUsers() != c.manages {
				t.Errorf("CanSignIn=%v IsGlobalAdmin=%v CanManageUsers=%v", u.CanSignIn(), u.IsGlobalAdmin(), u.CanManageUsers())
			}
		})
	}

	member := User{OrganizationID: &two}
	if !member.BelongsTo(2) || member.BelongsTo(3) {
		t.Error("BelongsTo no compara bien la organización")
	}
	if (&User{}).BelongsTo(2) || (&User{OrganizationID: &three}).BelongsTo(2) {
		t.Error("un usuario sin organización o de otra no pertenece a la organización 2")
	}
}

func TestUserJSONIncludesOrganizationAndActive(t *testing.T) {
	id := int64(7)
	raw, _ := json.Marshal(User{ID: 1, Role: RoleAgent, OrganizationID: &id, Active: true, OrganizationActive: true})
	if !strings.Contains(string(raw), `"organization_id":7`) || !strings.Contains(string(raw), `"active":true`) {
		t.Errorf("JSON inesperado: %s", raw)
	}
	if strings.Contains(string(raw), "OrganizationActive") || strings.Contains(string(raw), "organization_active") {
		t.Errorf("el campo interno OrganizationActive no debe serializarse: %s", raw)
	}
	raw, _ = json.Marshal(User{ID: 2, Role: RoleGlobalAdmin})
	if !strings.Contains(string(raw), `"organization_id":null`) {
		t.Errorf("sin organización debe serializarse como null: %s", raw)
	}
}

func TestInvitationJSONHidesTokenHash(t *testing.T) {
	raw, _ := json.Marshal(Invitation{ID: 1, Email: "a@x.test", Role: RoleAgent, TokenHash: "secreto", ExpiresAt: time.Unix(0, 0).UTC()})
	if strings.Contains(string(raw), "secreto") || strings.Contains(strings.ToLower(string(raw)), "token") {
		t.Errorf("el JSON expone el hash del token: %s", raw)
	}
	if strings.Contains(string(raw), "accepted_at") {
		t.Errorf("accepted_at debe omitirse mientras esté pendiente: %s", raw)
	}
}
