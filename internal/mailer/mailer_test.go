package mailer

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strconv"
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

func TestBoundedMemoryMailerKeepsOnlyTheLastMessages(t *testing.T) {
	m := NewBoundedMemoryMailer(3)
	ctx := context.Background()
	for i := 1; i <= 10; i++ {
		_ = m.Send(ctx, Message{To: "a@x.test", Subject: strconv.Itoa(i)})
		got := m.Sent()
		want := min(i, 3)
		if len(got) != want {
			t.Fatalf("tras %d envíos hay %d mensajes, se esperaban %d", i, len(got), want)
		}
		if got[len(got)-1].Subject != strconv.Itoa(i) {
			t.Fatalf("el último mensaje debe ser el %d, es %q", i, got[len(got)-1].Subject)
		}
	}
	got := m.Sent()
	if got[0].Subject != "8" || got[1].Subject != "9" || got[2].Subject != "10" {
		t.Errorf("deben quedar los tres últimos en orden: %+v", got)
	}
	if n := len(m.SentTo("a@x.test")); n != 3 {
		t.Errorf("SentTo también respeta el límite: %d", n)
	}
	m.Clear()
	if len(m.Sent()) != 0 {
		t.Error("Clear debe vaciarlo")
	}
}

func TestBoundedMemoryMailerDoesNotGrowWithoutLimit(t *testing.T) {
	m := NewBoundedMemoryMailer(100)
	for range 10_000 {
		_ = m.Send(context.Background(), Message{To: "a@x.test"})
	}
	m.mu.Lock()
	stored := len(m.sent)
	m.mu.Unlock()
	if stored >= 2*100 {
		t.Errorf("la memoria interna debe compactarse: %d mensajes guardados", stored)
	}
	if n := len(m.Sent()); n != 100 {
		t.Errorf("visibles: %d", n)
	}
}

func TestBoundedMemoryMailerConcurrentSend(t *testing.T) {
	m := NewBoundedMemoryMailer(50)
	var wg sync.WaitGroup
	for range 400 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = m.Send(context.Background(), Message{To: "a@x.test"})
			_ = m.Sent()
		}()
	}
	wg.Wait()
	if n := len(m.Sent()); n != 50 {
		t.Errorf("visibles: %d, se esperaban 50", n)
	}
}

func TestUnboundedMemoryMailerKeepsEverything(t *testing.T) {
	m := NewMemoryMailer()
	for range 5000 {
		_ = m.Send(context.Background(), Message{To: "a@x.test"})
	}
	if n := len(m.Sent()); n != 5000 {
		t.Errorf("sin límite se conservan todos: %d", n)
	}
	if DefaultMemoryLimit <= 0 {
		t.Error("el límite por defecto debe ser positivo")
	}
}
