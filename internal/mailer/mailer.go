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

// MemoryMailer guarda los mensajes enviados en memoria. Es seguro para uso concurrente.
type MemoryMailer struct {
	mu   sync.Mutex
	sent []Message
}

// NewMemoryMailer crea un MemoryMailer vacío.
func NewMemoryMailer() *MemoryMailer {
	return &MemoryMailer{}
}

// Send guarda el mensaje.
func (m *MemoryMailer) Send(_ context.Context, msg Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, msg)
	return nil
}

// Sent devuelve una copia de todos los mensajes enviados, en orden de envío.
func (m *MemoryMailer) Sent() []Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Message, len(m.sent))
	copy(out, m.sent)
	return out
}

// SentTo devuelve los mensajes dirigidos a una dirección, sin distinguir mayúsculas.
func (m *MemoryMailer) SentTo(address string) []Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Message
	for _, msg := range m.sent {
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
