// Package seed carga los datos de prueba desde los archivos JSON de fixtures/.
package seed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
)

// UserCreator crea cuentas con un rol concreto. Lo implementa services.AuthService.
type UserCreator interface {
	CreateUser(ctx context.Context, in services.CreateUserInput) (*models.User, error)
}

type userFixture struct {
	Email    string      `json:"email"`
	Name     string      `json:"name"`
	Password string      `json:"password"`
	Role     models.Role `json:"role"`
}

// Load lee users.json de fsys y crea los usuarios. Rechaza campos desconocidos
// y cualquier dato que no supere la validación normal del servicio.
func Load(ctx context.Context, fsys fs.FS, users UserCreator) error {
	if err := loadUsers(ctx, fsys, users); err != nil {
		return fmt.Errorf("cargar fixtures: %w", err)
	}
	return nil
}

func loadUsers(ctx context.Context, fsys fs.FS, users UserCreator) error {
	const file = "users.json"
	raw, err := fs.ReadFile(fsys, file)
	if err != nil {
		return fmt.Errorf("leer %s: %w", file, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var items []userFixture
	if err := dec.Decode(&items); err != nil {
		return fmt.Errorf("decodificar %s: %w", file, err)
	}
	for i, it := range items {
		_, err := users.CreateUser(ctx, services.CreateUserInput{
			Email: it.Email, Name: it.Name, Password: it.Password, Role: it.Role,
		})
		if err != nil {
			return fmt.Errorf("%s, elemento %d (%q): %w", file, i, it.Email, err)
		}
	}
	return nil
}
