// Package seed carga los datos de prueba desde los archivos JSON de fixtures/.
package seed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"time"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
)

// OrganizationCreator crea organizaciones. Lo implementa services.OrganizationService.
type OrganizationCreator interface {
	CreateOrganization(ctx context.Context, name string) (*models.Organization, error)
}

// UserCreator crea cuentas con un rol concreto. Lo implementa services.AuthService.
type UserCreator interface {
	CreateUser(ctx context.Context, in services.CreateUserInput) (*models.User, error)
}

// TicketImporter crea tickets con un estado, creador y fecha concretos. Lo
// implementa services.TicketService.
type TicketImporter interface {
	ImportTicket(ctx context.Context, in services.ImportTicketInput) (*models.Ticket, error)
}

type ticketFixture struct {
	Organization string                `json:"organization"`
	Title        string                `json:"title"`
	Description  string                `json:"description"`
	Priority     models.TicketPriority `json:"priority"`
	Status       models.TicketStatus   `json:"status"`
	Category     string                `json:"category"`
	Tags         []string              `json:"tags"`
	Creator      string                `json:"creator"`
	Assignee     string                `json:"assignee"`
	CreatedAt    time.Time             `json:"created_at"`
}

type organizationFixture struct {
	Name string `json:"name"`
}

type userFixture struct {
	Email    string      `json:"email"`
	Name     string      `json:"name"`
	Password string      `json:"password"`
	Role     models.Role `json:"role"`
	// Organization es el nombre de una organización de organizations.json.
	Organization string `json:"organization"`
}

// Load lee organizations.json, users.json y tickets.json de fsys y crea los
// datos. Rechaza campos desconocidos y cualquier dato que no supere la
// validación normal de los servicios. Se cargan en ese orden porque cada
// archivo hace referencia al anterior.
func Load(ctx context.Context, fsys fs.FS, orgs OrganizationCreator, users UserCreator, tickets TicketImporter) error {
	orgIDs, err := loadOrganizations(ctx, fsys, orgs)
	if err != nil {
		return fmt.Errorf("cargar fixtures: %w", err)
	}
	if err := loadUsers(ctx, fsys, users, orgIDs); err != nil {
		return fmt.Errorf("cargar fixtures: %w", err)
	}
	if err := loadTickets(ctx, fsys, tickets, orgIDs); err != nil {
		return fmt.Errorf("cargar fixtures: %w", err)
	}
	return nil
}

func decodeFile(fsys fs.FS, file string, dst any) error {
	raw, err := fs.ReadFile(fsys, file)
	if err != nil {
		return fmt.Errorf("leer %s: %w", file, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("decodificar %s: %w", file, err)
	}
	return nil
}

func loadOrganizations(ctx context.Context, fsys fs.FS, orgs OrganizationCreator) (map[string]int64, error) {
	const file = "organizations.json"
	var items []organizationFixture
	if err := decodeFile(fsys, file, &items); err != nil {
		return nil, err
	}
	ids := make(map[string]int64, len(items))
	for i, it := range items {
		org, err := orgs.CreateOrganization(ctx, it.Name)
		if err != nil {
			return nil, fmt.Errorf("%s, elemento %d (%q): %w", file, i, it.Name, err)
		}
		ids[org.Name] = org.ID
	}
	return ids, nil
}

func loadUsers(ctx context.Context, fsys fs.FS, users UserCreator, orgIDs map[string]int64) error {
	const file = "users.json"
	var items []userFixture
	if err := decodeFile(fsys, file, &items); err != nil {
		return err
	}
	for i, it := range items {
		var orgID *int64
		if it.Organization != "" {
			id, ok := orgIDs[it.Organization]
			if !ok {
				return fmt.Errorf("%s, elemento %d (%q): la organización %q no existe en organizations.json", file, i, it.Email, it.Organization)
			}
			orgID = &id
		}
		_, err := users.CreateUser(ctx, services.CreateUserInput{
			Email: it.Email, Name: it.Name, Password: it.Password, Role: it.Role, OrganizationID: orgID,
		})
		if err != nil {
			return fmt.Errorf("%s, elemento %d (%q): %w", file, i, it.Email, err)
		}
	}
	return nil
}

func loadTickets(ctx context.Context, fsys fs.FS, tickets TicketImporter, orgIDs map[string]int64) error {
	const file = "tickets.json"
	var items []ticketFixture
	if err := decodeFile(fsys, file, &items); err != nil {
		return err
	}
	for i, it := range items {
		orgID, ok := orgIDs[it.Organization]
		if !ok {
			return fmt.Errorf("%s, elemento %d (%q): la organización %q no existe en organizations.json", file, i, it.Title, it.Organization)
		}
		_, err := tickets.ImportTicket(ctx, services.ImportTicketInput{
			OrganizationID: orgID, Title: it.Title, Description: it.Description,
			Priority: it.Priority, Status: it.Status, Category: it.Category, Tags: it.Tags,
			CreatorEmail: it.Creator, AssigneeEmail: it.Assignee, CreatedAt: it.CreatedAt,
		})
		if err != nil {
			return fmt.Errorf("%s, elemento %d (%q): %w", file, i, it.Title, err)
		}
	}
	return nil
}
