package seed

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
)

type recorder struct {
	orgs    []string
	created []services.CreateUserInput
	failOn  string
}

func (r *recorder) CreateOrganization(_ context.Context, name string) (*models.Organization, error) {
	if name == r.failOn {
		return nil, errors.New("fallo simulado")
	}
	r.orgs = append(r.orgs, name)
	return &models.Organization{ID: int64(len(r.orgs)) * 10, Name: name, Active: true}, nil
}

func (r *recorder) CreateUser(_ context.Context, in services.CreateUserInput) (*models.User, error) {
	if in.Email == r.failOn {
		return nil, errors.New("fallo simulado")
	}
	r.created = append(r.created, in)
	return &models.User{Email: in.Email, Role: in.Role}, nil
}

const orgsJSON = `[{"name":"Acme"},{"name":"Globex"}]`

func fixtures(orgs, users string) fstest.MapFS {
	return fstest.MapFS{
		"organizations.json": {Data: []byte(orgs)},
		"users.json":         {Data: []byte(users)},
	}
}

func TestLoadCreatesOrganizationsThenUsers(t *testing.T) {
	rec := &recorder{}
	err := Load(context.Background(), fixtures(orgsJSON, `[
		{"email":"a@x.test","name":"A","password":"password-a","role":"global_admin"},
		{"email":"b@x.test","name":"B","password":"password-b","role":"agent","organization":"Globex"},
		{"email":"c@x.test","name":"C","password":"password-c","role":"customer"}
	]`), rec, rec)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.orgs) != 2 || rec.orgs[0] != "Acme" || rec.orgs[1] != "Globex" {
		t.Errorf("organizaciones: %v", rec.orgs)
	}
	if len(rec.created) != 3 {
		t.Fatalf("se crearon %d usuarios", len(rec.created))
	}
	a, b, c := rec.created[0], rec.created[1], rec.created[2]
	if a.Role != models.RoleGlobalAdmin || a.OrganizationID != nil || a.Password != "password-a" {
		t.Errorf("administrador global: %+v", a)
	}
	if b.Role != models.RoleAgent || b.OrganizationID == nil || *b.OrganizationID != 20 {
		t.Errorf("agente de Globex debe apuntar a su organización (id 20): %+v", b)
	}
	if c.OrganizationID != nil {
		t.Errorf("un usuario sin organización no debe recibir ninguna: %+v", c)
	}
}

func TestLoadErrors(t *testing.T) {
	user := `[{"email":"a@x.test","name":"A","password":"password-a","role":"agent","organization":"Acme"}]`
	cases := []struct {
		name     string
		fsys     fstest.MapFS
		contains string
	}{
		{"sin organizations.json", fstest.MapFS{"users.json": {Data: []byte(`[]`)}}, "organizations.json"},
		{"sin users.json", fstest.MapFS{"organizations.json": {Data: []byte(orgsJSON)}}, "users.json"},
		{"JSON inválido", fixtures(orgsJSON, `[{`), "decodificar"},
		{"organizaciones inválidas", fixtures(`{"name":"Acme"}`, `[]`), "decodificar"},
		{"no es una lista", fixtures(orgsJSON, `{"email":"a@x.test"}`), "decodificar"},
		{"campo desconocido en usuario", fixtures(orgsJSON, `[{"email":"a@x.test","name":"A","password":"password-a","role":"agent","is_admin":true}]`), "is_admin"},
		{"campo desconocido en organización", fixtures(`[{"name":"Acme","owner":"x"}]`, user), "owner"},
		{"organización inexistente", fixtures(`[{"name":"Otra"}]`, user), `"Acme" no existe`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := &recorder{}
			err := Load(context.Background(), c.fsys, rec, rec)
			if err == nil || !strings.Contains(err.Error(), c.contains) {
				t.Errorf("got %v, se esperaba un error que contenga %q", err, c.contains)
			}
		})
	}
}

func TestLoadReportsFailingElement(t *testing.T) {
	users := `[
		{"email":"a@x.test","name":"A","password":"password-a","role":"customer"},
		{"email":"b@x.test","name":"B","password":"password-b","role":"customer"}
	]`
	rec := &recorder{failOn: "b@x.test"}
	err := Load(context.Background(), fixtures(orgsJSON, users), rec, rec)
	if err == nil || !strings.Contains(err.Error(), "elemento 1") || !strings.Contains(err.Error(), "b@x.test") {
		t.Errorf("el error debe identificar el elemento: %v", err)
	}

	rec = &recorder{failOn: "Globex"}
	err = Load(context.Background(), fixtures(orgsJSON, `[]`), rec, rec)
	if err == nil || !strings.Contains(err.Error(), "organizations.json, elemento 1") {
		t.Errorf("el error debe identificar la organización: %v", err)
	}
}
