package models

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRoleValid(t *testing.T) {
	for _, r := range []Role{RoleGlobalAdmin, RoleOrgAdmin, RoleAgent, RoleCustomer} {
		if !r.Valid() {
			t.Errorf("%q debe ser válido", r)
		}
	}
	for _, r := range []Role{"", "admin", "GLOBAL_ADMIN", "root"} {
		if r.Valid() {
			t.Errorf("%q no debe ser válido", r)
		}
	}
}

func TestUserJSONNeverIncludesPasswordHash(t *testing.T) {
	raw, err := json.Marshal(User{ID: 1, Email: "a@x.test", Name: "A", Role: RoleAgent, PasswordHash: "pbkdf2-sha256$secreto"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secreto") || strings.Contains(strings.ToLower(string(raw)), "password") {
		t.Errorf("el JSON expone el hash: %s", raw)
	}
	if !strings.Contains(string(raw), `"role":"agent"`) {
		t.Errorf("falta el rol: %s", raw)
	}
}
