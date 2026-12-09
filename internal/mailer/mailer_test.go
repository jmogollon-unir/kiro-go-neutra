package mailer

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

func TestMemoryMailerStoresMessagesInOrder(t *testing.T) {
	m := NewMemoryMailer()
	ctx := context.Background()
	_ = m.Send(ctx, Message{To: "a@x.test", Subject: "uno", Body: "1"})
	_ = m.Send(ctx, Message{To: "b@x.test", Subject: "dos", Body: "2"})
	_ = m.Send(ctx, Message{To: "A@X.test", Subject: "tres", Body: "3"})

	sent := m.Sent()
	if len(sent) != 3 || sent[0].Subject != "uno" || sent[2].Subject != "tres" {
		t.Fatalf("mensajes inesperados: %+v", sent)
	}
	if got := m.SentTo("a@x.test"); len(got) != 2 {
		t.Errorf("SentTo debe ignorar mayúsculas: got %d mensajes", len(got))
	}
	if got := m.SentTo("nadie@x.test"); len(got) != 0 {
		t.Errorf("SentTo de un destinatario sin correos: %+v", got)
	}
}

func TestMemoryMailerSentReturnsCopy(t *testing.T) {
	m := NewMemoryMailer()
	_ = m.Send(context.Background(), Message{To: "a@x.test"})
	m.Sent()[0].To = "modificado"
	if m.Sent()[0].To != "a@x.test" {
		t.Error("modificar el resultado de Sent alteró el estado interno")
	}
}

func TestMemoryMailerClear(t *testing.T) {
	m := NewMemoryMailer()
	_ = m.Send(context.Background(), Message{To: "a@x.test"})
	m.Clear()
	if len(m.Sent()) != 0 {
		t.Error("Clear no vació los mensajes")
	}
}

func TestMemoryMailerConcurrentSend(t *testing.T) {
	m := NewMemoryMailer()
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = m.Send(context.Background(), Message{To: "a@x.test"})
		}()
	}
	wg.Wait()
	if n := len(m.Sent()); n != 50 {
		t.Errorf("se esperaban 50 mensajes, hay %d", n)
	}
}

type failingMailer struct{}

func (failingMailer) Send(context.Context, Message) error { return errors.New("smtp caído") }

func TestLoggingMailerLogsAndDelegates(t *testing.T) {
	var buf bytes.Buffer
	next := NewMemoryMailer()
	l := Logging{Next: next, Logger: slog.New(slog.NewTextHandler(&buf, nil))}

	if err := l.Send(context.Background(), Message{To: "a@x.test", Subject: "hola", Body: "ABCDE-FGHJK"}); err != nil {
		t.Fatal(err)
	}
	if len(next.Sent()) != 1 {
		t.Error("el mensaje no llegó al mailer delegado")
	}
	if !strings.Contains(buf.String(), "a@x.test") || !strings.Contains(buf.String(), "ABCDE-FGHJK") {
		t.Errorf("el log no contiene el mensaje: %s", buf.String())
	}

	l.Next = failingMailer{}
	if err := l.Send(context.Background(), Message{To: "a@x.test"}); err == nil {
		t.Error("el error del mailer delegado debe propagarse")
	}
}
