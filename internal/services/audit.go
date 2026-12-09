package services

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"ticketflow/internal/models"
	"ticketflow/internal/reqctx"
)

// maxDetailsBytes es el tamaño máximo de los datos de una entrada de auditoría.
const maxDetailsBytes = 8 << 10

// clip acorta un texto a n caracteres, añadiendo «…» si lo recorta. Se usa para
// que un título o una descripción larga no inflen el registro de auditoría.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// AuditEntry es una acción que se quiere dejar registrada.
type AuditEntry struct {
	// Actor es quien realiza la acción; nil para acciones del sistema.
	Actor *models.User
	// OrganizationID es la organización a la que afecta la acción, que decide
	// qué administradores de organización pueden verla.
	OrganizationID *int64
	Action         string
	EntityType     string
	EntityID       *int64
	// Details son los datos del cambio (valores anteriores y nuevos, por ejemplo).
	Details map[string]any
}

// Auditor registra acciones en el registro de auditoría. Las implementaciones
// no devuelven error: un fallo al auditar se escribe en el log pero no impide la acción.
type Auditor interface {
	Record(ctx context.Context, e AuditEntry)
}

// nopAuditor descarta las entradas. Es el auditor por defecto de los servicios.
type nopAuditor struct{}

func (nopAuditor) Record(context.Context, AuditEntry) {}

// AuditStore es el acceso al registro de auditoría que necesita AuditService.
type AuditStore interface {
	Create(ctx context.Context, e *models.AuditEvent) error
	List(ctx context.Context, f models.AuditFilter) ([]*models.AuditEvent, int, error)
}

// AuditService escribe y consulta el registro de auditoría. Solo los
// administradores lo consultan: el global ve todo y el de organización, lo de su organización.
type AuditService struct {
	store AuditStore
	now   func() time.Time
	log   *slog.Logger
}

// NewAuditService crea el servicio. Si now es nil usa time.Now y si log es nil, slog.Default().
func NewAuditService(store AuditStore, now func() time.Time, log *slog.Logger) *AuditService {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	return &AuditService{store: store, now: now, log: log}
}

// Record guarda la entrada con la fecha actual y los datos de la petición (IP e
// identificador) que lleve el contexto. Si no se puede guardar, lo escribe en el log.
func (s *AuditService) Record(ctx context.Context, e AuditEntry) {
	ev := &models.AuditEvent{
		CreatedAt:      s.now().UTC(),
		OrganizationID: e.OrganizationID,
		Action:         e.Action,
		EntityType:     e.EntityType,
		EntityID:       e.EntityID,
	}
	if e.Actor != nil {
		id := e.Actor.ID
		ev.ActorID, ev.ActorEmail, ev.ActorName = &id, e.Actor.Email, e.Actor.Name
	}
	if info := reqctx.From(ctx); info != nil {
		ev.IP, ev.RequestID = info.IP, info.ID
	}

	details := e.Details
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil || len(raw) > maxDetailsBytes {
		s.log.Warn("datos de auditoría no válidos o demasiado grandes", append([]any{"action", e.Action, "error", err}, reqctx.Attrs(ctx)...)...)
		raw = []byte(`{"truncated":true}`)
	}
	ev.Details = raw

	if err := s.store.Create(ctx, ev); err != nil {
		s.log.Error("no se pudo guardar la entrada de auditoría",
			append([]any{"action", e.Action, "error", err}, reqctx.Attrs(ctx)...)...)
	}
}

// AuditQuery son los criterios de la consulta del registro de auditoría.
type AuditQuery struct {
	// Action es una acción exacta (por ejemplo "ticket.assign") o una categoría
	// terminada en «.*» (por ejemplo "ticket.*").
	Action     string
	ActorID    *int64
	EntityType string
	EntityID   *int64
	// OrganizationID acota a una organización. El administrador de organización
	// solo puede indicar la suya.
	OrganizationID *int64
	// From y To delimitan la fecha de la entrada, ambos incluidos.
	From, To *time.Time
	// Dir es "desc" (por defecto, lo más reciente primero) o "asc".
	Dir    string
	Limit  int
	Offset int
}

// List devuelve una página de entradas. Solo administradores: el global ve todas
// las entradas y el de organización, las de su organización. Cualquier otro
// rol recibe ErrForbidden.
func (s *AuditService) List(ctx context.Context, actor *models.User, q AuditQuery) (*models.Page[*models.AuditEvent], error) {
	if actor == nil || (actor.Role != models.RoleGlobalAdmin && actor.Role != models.RoleOrgAdmin) {
		return nil, ErrForbidden
	}
	var f models.AuditFilter
	if actor.Role == models.RoleOrgAdmin {
		if actor.OrganizationID == nil {
			return nil, ErrForbidden
		}
		if q.OrganizationID != nil && !actor.BelongsTo(*q.OrganizationID) {
			return nil, ErrNotFound
		}
		f.OrganizationID = actor.OrganizationID
	} else {
		f.OrganizationID = q.OrganizationID
	}

	v := validation{}
	switch action := strings.TrimSpace(q.Action); {
	case action == "":
	case strings.HasSuffix(action, ".*"):
		if cat := strings.TrimSuffix(action, ".*"); models.IsAuditCategory(cat) {
			f.ActionPrefix = cat + "."
		} else {
			v.add("action", "categoría de acciones desconocida")
		}
	case models.IsAuditAction(action):
		f.Action = action
	default:
		v.add("action", "acción desconocida")
	}
	if et := strings.TrimSpace(q.EntityType); et != "" {
		known := false
		for _, t := range models.EntityTypes {
			known = known || t == et
		}
		if !known {
			v.add("entity_type", "tipo de entidad desconocido: "+strings.Join(models.EntityTypes, ", "))
		}
		f.EntityType = et
	}
	f.ActorID, f.EntityID = q.ActorID, q.EntityID
	f.From, f.To = q.From, q.To
	if q.From != nil && q.To != nil && q.From.After(*q.To) {
		v.add("from", "no puede ser posterior a to")
	}
	switch strings.ToLower(strings.TrimSpace(q.Dir)) {
	case "", "desc":
		f.Desc = true
	case "asc":
	default:
		v.add("dir", "el orden debe ser asc o desc")
	}
	if err := v.err(); err != nil {
		return nil, err
	}

	f.Limit, f.Offset = normalizePage(q.Limit, q.Offset)
	items, total, err := s.store.List(ctx, f)
	if err != nil {
		return nil, err
	}
	return &models.Page[*models.AuditEvent]{Items: items, Total: total, Limit: f.Limit, Offset: f.Offset}, nil
}

// idPtr devuelve un puntero a una copia del identificador, para las entradas de auditoría.
func idPtr(id int64) *int64 { return &id }
