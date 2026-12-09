// Package mailer define la interfaz de envío de correo y su implementación en
// memoria, que guarda los mensajes para poder consultarlos en las pruebas.
package mailer

import (
	"context"
	"log/slog"
	"strings"
	"sync"
)

// Message es un correo electrónico de texto plano.
type Message struct {
	To      string
	Subject string
	Body    string
}

// Mailer envía correos.
type Mailer interface {
	Send(ctx context.Context, msg Message) error
}

// DefaultMemoryLimit es el número de mensajes que conserva el correo en memoria
// del binario. Los mensajes no se pueden sacar del proceso, así que sin un límite
// crecerían mientras la aplicación siga en marcha.
const DefaultMemoryLimit = 10_000

// MemoryMailer guarda los mensajes enviados en memoria. Es seguro para uso concurrente.
type MemoryMailer struct {
	mu   sync.Mutex
	sent []Message
	max  int
}

// NewMemoryMailer crea un MemoryMailer vacío que conserva todos los mensajes.
func NewMemoryMailer() *MemoryMailer {
	return &MemoryMailer{}
}

// NewBoundedMemoryMailer crea un MemoryMailer que conserva solo los últimos max
// mensajes; al llegar un mensaje nuevo, el más antiguo se descarta.
func NewBoundedMemoryMailer(max int) *MemoryMailer {
	return &MemoryMailer{max: max}
}

// Send guarda el mensaje.
func (m *MemoryMailer) Send(_ context.Context, msg Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, msg)
	// Se compacta de vez en cuando, no en cada mensaje, para que el coste sea constante.
	if m.max > 0 && len(m.sent) >= 2*m.max {
		m.sent = append([]Message(nil), m.sent[len(m.sent)-m.max:]...)
	}
	return nil
}

// visible devuelve los mensajes que se conservan. Hay que llamarlo con el bloqueo tomado.
func (m *MemoryMailer) visible() []Message {
	if m.max > 0 && len(m.sent) > m.max {
		return m.sent[len(m.sent)-m.max:]
	}
	return m.sent
}

// Sent devuelve una copia de los mensajes conservados, en orden de envío.
func (m *MemoryMailer) Sent() []Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.visible()
	out := make([]Message, len(v))
	copy(out, v)
	return out
}

// SentTo devuelve los mensajes dirigidos a una dirección, sin distinguir mayúsculas.
func (m *MemoryMailer) SentTo(address string) []Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Message
	for _, msg := range m.visible() {
		if strings.EqualFold(msg.To, address) {
			out = append(out, msg)
		}
	}
	return out
}

// Clear elimina los mensajes guardados.
func (m *MemoryMailer) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = nil
}

// Logging envuelve otro Mailer y escribe cada mensaje en el log. Sirve para
// desarrollo manual, ya que el correo en memoria no es visible desde fuera del
// proceso. No debe activarse en producción porque registra los códigos.
type Logging struct {
	Next   Mailer
	Logger *slog.Logger
}

// Send registra el mensaje y lo delega en Next.
func (l Logging) Send(ctx context.Context, msg Message) error {
	l.Logger.Info("correo enviado", "to", msg.To, "subject", msg.Subject, "body", msg.Body)
	return l.Next.Send(ctx, msg)
}
