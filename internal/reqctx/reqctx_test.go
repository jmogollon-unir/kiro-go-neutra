package reqctx

import (
	"context"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestNewIDIsUniqueHex(t *testing.T) {
	seen := map[string]bool{}
	re := regexp.MustCompile(`^[0-9a-f]{16}$`)
	for range 500 {
		id := NewID()
		if !re.MatchString(id) {
			t.Fatalf("formato inesperado: %q", id)
		}
		if seen[id] {
			t.Fatalf("identificador repetido: %q", id)
		}
		seen[id] = true
	}
}

func TestFromRequestReusesOnlyValidIncomingIDs(t *testing.T) {
	valid := []string{"abc123", "req-1.2_3", "A", strings.Repeat("a", 64)}
	for _, id := range valid {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("X-Request-ID", id)
		if got := FromRequest(r).ID; got != id {
			t.Errorf("%q debe reutilizarse, got %q", id, got)
		}
	}
	invalid := []string{
		"", strings.Repeat("a", 65), "con espacio", "con\nsalto", "con\r\ninyección", `"comillas"`, "a=b", "a,b", "ñandú", "<script>",
		"a b\tc", "id\x00nulo", "../x",
	}
	for _, id := range invalid {
		r := httptest.NewRequest("GET", "/", nil)
		if id != "" {
			r.Header["X-Request-Id"] = []string{id} // se asigna directo: Header.Set rechazaría los saltos de línea
		}
		got := FromRequest(r).ID
		if got == id && id != "" {
			t.Errorf("%q no debe reutilizarse", id)
		}
		if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(got) {
			t.Errorf("%q: debe generarse un identificador nuevo, got %q", id, got)
		}
	}
}

func TestFromRequestIP(t *testing.T) {
	for addr, want := range map[string]string{
		"192.0.2.1:54321": "192.0.2.1", "[2001:db8::1]:443": "2001:db8::1", "10.0.0.5": "10.0.0.5", "": "",
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = addr
		if got := FromRequest(r).IP; got != want {
			t.Errorf("RemoteAddr %q: IP %q, se esperaba %q", addr, got, want)
		}
	}
	// No se confía en las cabeceras que el cliente puede falsificar.
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "192.0.2.1:1"
	r.Header.Set("X-Forwarded-For", "6.6.6.6")
	r.Header.Set("X-Real-IP", "7.7.7.7")
	if got := FromRequest(r).IP; got != "192.0.2.1" {
		t.Errorf("la IP viene de la conexión, no de cabeceras: %q", got)
	}
}

func TestContextRoundTrip(t *testing.T) {
	if From(context.Background()) != nil {
		t.Error("un contexto vacío no tiene información de petición")
	}
	SetUser(context.Background(), 5) // sin información, no hace nada ni falla
	if Attrs(context.Background()) != nil {
		t.Error("sin información no hay atributos")
	}

	info := &Info{ID: "req-1", IP: "10.0.0.1"}
	ctx := With(context.Background(), info)
	if From(ctx) != info {
		t.Error("From debe devolver la misma información")
	}
	SetUser(ctx, 42)
	if info.UserID != 42 {
		t.Errorf("SetUser: %d", info.UserID)
	}
	attrs := Attrs(ctx)
	if len(attrs) != 2 || attrs[0] != "request_id" || attrs[1] != "req-1" {
		t.Errorf("Attrs: %v", attrs)
	}
	if Attrs(With(context.Background(), &Info{})) != nil {
		t.Error("sin identificador no hay atributos")
	}
}
