package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ticketflow/internal/models"
	"ticketflow/internal/services"
	"ticketflow/internal/templates"
)

// stubAuth devuelve el mismo error en todas las operaciones.
type stubAuth struct{ err error }

func (s stubAuth) Register(context.Context, services.RegisterInput) (*models.User, error) {
	return nil, s.err
}
func (s stubAuth) Login(context.Context, string, string) (*services.LoginResult, error) {
	return nil, s.err
}
func (s stubAuth) Authenticate(context.Context, string) (*models.User, error) { return nil, s.err }
func (s stubAuth) Logout(context.Context, string) error                       { return s.err }
func (s stubAuth) RequestPasswordReset(context.Context, string) error         { return s.err }
func (s stubAuth) ResetPassword(context.Context, string, string, string) error {
	return s.err
}

func newRouter(t *testing.T, auth AuthService) (http.Handler, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	renderer, err := templates.New()
	if err != nil {
		t.Fatal(err)
	}
	static, err := templates.Static()
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewRouter(Deps{
		Auth: auth, Renderer: renderer, Static: static,
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return h, &logs
}

func do(h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e apiError
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("cuerpo no es un error JSON: %q", rec.Body.String())
	}
	return e.Error.Code
}

func TestNewRouterRequiresDependencies(t *testing.T) {
	if _, err := NewRouter(Deps{}); err == nil {
		t.Error("se esperaba un error por dependencias ausentes")
	}
}

func TestAPIServiceErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{services.ErrEmailTaken, http.StatusConflict, "email_taken"},
		{services.ErrInvalidCredentials, http.StatusUnauthorized, "invalid_credentials"},
		{services.ErrInvalidResetCode, http.StatusBadRequest, "invalid_reset_code"},
		{&services.ValidationError{Fields: map[string]string{"email": "mal"}}, http.StatusUnprocessableEntity, "validation_error"},
		{errors.New("conexión rota con la base de datos en 10.0.0.5"), http.StatusInternalServerError, "internal_error"},
	}
	for _, c := range cases {
		h, _ := newRouter(t, stubAuth{err: c.err})
		rec := do(h, "POST", "/api/v1/auth/login", `{"email":"a@x.test","password":"x"}`, nil)
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("%v: estado %d / código %q, se esperaba %d / %q", c.err, rec.Code, errorCode(t, rec), c.status, c.code)
		}
	}
}

func TestInternalErrorsAreNotLeakedToClients(t *testing.T) {
	secret := "conexión rota con la base de datos en 10.0.0.5"
	h, logs := newRouter(t, stubAuth{err: errors.New(secret)})

	api := do(h, "POST", "/api/v1/auth/login", `{"email":"a@x.test","password":"x"}`, nil)
	web := do(h, "POST", "/app/login", "email=a%40x.test&password=x", map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	for name, rec := range map[string]*httptest.ResponseRecorder{"api": api, "web": web} {
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("%s: estado %d, se esperaba 500", name, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "10.0.0.5") {
			t.Errorf("%s: el cuerpo filtra el error interno: %s", name, rec.Body.String())
		}
	}
	if !strings.Contains(logs.String(), "10.0.0.5") {
		t.Error("el error interno debe quedar en el log")
	}
}

func TestInvalidTokenReturns401WithChallenge(t *testing.T) {
	h, _ := newRouter(t, stubAuth{err: services.ErrInvalidToken})
	rec := do(h, "GET", "/api/v1/auth/me", "", map[string]string{"Authorization": "Bearer abc"})
	if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "invalid_token" {
		t.Errorf("estado %d, código %q", rec.Code, errorCode(t, rec))
	}
	if !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
		t.Errorf("falta WWW-Authenticate: %q", rec.Header().Get("WWW-Authenticate"))
	}
}

func TestMissingOrMalformedAuthorizationHeader(t *testing.T) {
	h, _ := newRouter(t, stubAuth{})
	for _, header := range []string{"", "Bearer", "Bearer   ", "Basic dXNlcjpwYXNz", "abc"} {
		headers := map[string]string{}
		if header != "" {
			headers["Authorization"] = header
		}
		for _, route := range [][2]string{{"GET", "/api/v1/auth/me"}, {"POST", "/api/v1/auth/logout"}} {
			rec := do(h, route[0], route[1], "", headers)
			if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "missing_token" {
				t.Errorf("%s %s con %q: estado %d, código %q", route[0], route[1], header, rec.Code, errorCode(t, rec))
			}
		}
	}
}

func TestBearerSchemeIsCaseInsensitive(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "bEaReR token-123")
	if tok, ok := bearerToken(r); !ok || tok != "token-123" {
		t.Errorf("bearerToken = (%q, %v)", tok, ok)
	}
}

func TestDecodeJSONRejectsBadBodies(t *testing.T) {
	h, _ := newRouter(t, stubAuth{err: services.ErrInvalidCredentials})
	cases := []struct {
		name, body string
		status     int
		code       string
	}{
		{"vacío", ``, http.StatusBadRequest, "invalid_json"},
		{"no es JSON", `hola`, http.StatusBadRequest, "invalid_json"},
		{"campo desconocido", `{"email":"a@x.test","password":"x","role":"global_admin"}`, http.StatusBadRequest, "invalid_json"},
		{"tipo incorrecto", `{"email":5}`, http.StatusBadRequest, "invalid_json"},
		{"dos objetos", `{"email":"a@x.test"}{"email":"b@x.test"}`, http.StatusBadRequest, "invalid_json"},
		{"datos tras el objeto", `{"email":"a@x.test"} basura`, http.StatusBadRequest, "invalid_json"},
		{"demasiado grande", `{"email":"` + strings.Repeat("a", maxBodyBytes) + `"}`, http.StatusRequestEntityTooLarge, "body_too_large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(h, "POST", "/api/v1/auth/login", c.body, nil)
			if rec.Code != c.status || errorCode(t, rec) != c.code {
				t.Errorf("estado %d / código %q, se esperaba %d / %q", rec.Code, errorCode(t, rec), c.status, c.code)
			}
		})
	}
}

func TestWrongMethodReturns405(t *testing.T) {
	h, _ := newRouter(t, stubAuth{})
	for _, route := range [][2]string{
		{"GET", "/api/v1/auth/login"},
		{"POST", "/api/v1/auth/me"},
		{"GET", "/api/v1/auth/password/reset"},
		{"GET", "/app/logout"},
	} {
		if rec := do(h, route[0], route[1], "", nil); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: estado %d, se esperaba 405", route[0], route[1], rec.Code)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	h, _ := newRouter(t, stubAuth{})
	rec := do(h, "GET", "/app/login", "", nil)
	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, se esperaba %q", header, got, want)
		}
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Errorf("CSP = %q", rec.Header().Get("Content-Security-Policy"))
	}
	if cc := do(h, "GET", "/app/static/style.css", "", nil).Header().Get("Cache-Control"); cc == "no-store" {
		t.Error("los archivos estáticos no deben marcarse como no-store")
	}
}

func TestPanicIsRecoveredAs500(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	h := withRecover(log, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("fallo grave") }))
	rec := do(h, "GET", "/", "", nil)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "fallo grave") {
		t.Errorf("estado %d, cuerpo %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logs.String(), "fallo grave") {
		t.Error("el pánico debe registrarse")
	}
}

func TestLoggingDoesNotRecordQueryString(t *testing.T) {
	var logs bytes.Buffer
	h := withLogging(slog.New(slog.NewTextHandler(&logs, nil)), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "x")
	}))
	do(h, "GET", "/app/reset-password?email=ana@x.test&code=SECRETO", "", nil)
	out := logs.String()
	if strings.Contains(out, "SECRETO") || strings.Contains(out, "ana@x.test") {
		t.Errorf("el log contiene la query: %s", out)
	}
	if !strings.Contains(out, "status=418") || !strings.Contains(out, "path=/app/reset-password") {
		t.Errorf("el log no registra estado y ruta: %s", out)
	}
}
