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
	created []services.CreateUserInput
	failOn  string
}

func (r *recorder) CreateUser(_ context.Context, in services.CreateUserInput) (*models.User, error) {
	if in.Email == r.failOn {
		return nil, errors.New("fallo simulado")
	}
	r.created = append(r.created, in)
	return &models.User{Email: in.Email, Role: in.Role}, nil
}

func fsWith(content string) fstest.MapFS {
	return fstest.MapFS{"users.json": {Data: []byte(content)}}
}

func TestLoadCreatesUsersInOrder(t *testing.T) {
	rec := &recorder{}
	err := Load(context.Background(), fsWith(`[
		{"email":"a@x.test","name":"A","password":"password-a","role":"global_admin"},
		{"email":"b@x.test","name":"B","password":"password-b","role":"customer"}
	]`), rec)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.created) != 2 {
		t.Fatalf("se crearon %d usuarios", len(rec.created))
	}
	if rec.created[0].Email != "a@x.test" || rec.created[0].Role != models.RoleGlobalAdmin ||
		rec.created[0].Password != "password-a" || rec.created[1].Role != models.RoleCustomer {
		t.Errorf("datos inesperados: %+v", rec.created)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := []struct {
		name     string
		fsys     fstest.MapFS
		contains string
	}{
		{"archivo ausente", fstest.MapFS{}, "users.json"},
		{"JSON inválido", fsWith(`[{`), "decodificar"},
		{"no es una lista", fsWith(`{"email":"a@x.test"}`), "decodificar"},
		{"campo desconocido", fsWith(`[{"email":"a@x.test","name":"A","password":"password-a","role":"agent","is_admin":true}]`), "is_admin"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Load(context.Background(), c.fsys, &recorder{})
			if err == nil || !strings.Contains(err.Error(), c.contains) {
				t.Errorf("got %v, se esperaba un error que contenga %q", err, c.contains)
			}
		})
	}
}

func TestLoadReportsFailingElement(t *testing.T) {
	rec := &recorder{failOn: "b@x.test"}
	err := Load(context.Background(), fsWith(`[
		{"email":"a@x.test","name":"A","password":"password-a","role":"agent"},
		{"email":"b@x.test","name":"B","password":"password-b","role":"agent"}
	]`), rec)
	if err == nil || !strings.Contains(err.Error(), "elemento 1") || !strings.Contains(err.Error(), "b@x.test") {
		t.Errorf("el error debe identificar el elemento: %v", err)
	}
}
