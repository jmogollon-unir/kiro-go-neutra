// Package reqctx lleva por el contexto los datos de la petición HTTP que
// necesitan el log y la auditoría (identificador, IP y usuario), sin que los
// servicios dependan de net/http.
package reqctx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"regexp"
)

// Info son los datos de una petición. Un middleware la crea al empezar y el
// código de autenticación rellena UserID cuando identifica al usuario. Se usa
// desde una sola goroutine (la de la petición), por lo que no necesita bloqueo.
type Info struct {
	// ID identifica la petición en el log y en las respuestas (X-Request-ID).
	ID string
	// IP es la dirección del cliente directo de la conexión. Detrás de un
	// proxy será la del proxy: no se confía en cabeceras como X-Forwarded-For.
	IP string
	// UserID es el usuario autenticado, o 0 si todavía no se ha identificado.
	UserID int64
}

type ctxKey struct{}

// With devuelve un contexto que lleva info.
func With(ctx context.Context, info *Info) context.Context {
	return context.WithValue(ctx, ctxKey{}, info)
}

// From devuelve la información de la petición, o nil si el contexto no la tiene.
func From(ctx context.Context) *Info {
	info, _ := ctx.Value(ctxKey{}).(*Info)
	return info
}

// SetUser anota el usuario autenticado en la información de la petición, si la hay.
func SetUser(ctx context.Context, userID int64) {
	if info := From(ctx); info != nil {
		info.UserID = userID
	}
}

// Attrs devuelve los atributos de log (request_id) de la petición del contexto.
func Attrs(ctx context.Context) []any {
	if info := From(ctx); info != nil && info.ID != "" {
		return []any{"request_id", info.ID}
	}
	return nil
}

// validIncomingID acepta solo identificadores cortos y sin caracteres que
// permitan inyectar líneas o campos en el log.
var validIncomingID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// NewID genera un identificador de petición aleatorio de 16 caracteres.
func NewID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "0000000000000000"
	}
	return hex.EncodeToString(b)
}

// FromRequest crea la información de una petición. Reutiliza la cabecera
// X-Request-ID si es un identificador válido (para seguir una petición a través
// de un proxy) y genera uno nuevo en caso contrario.
func FromRequest(r *http.Request) *Info {
	id := r.Header.Get("X-Request-ID")
	if !validIncomingID.MatchString(id) {
		id = NewID()
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	return &Info{ID: id, IP: ip}
}
