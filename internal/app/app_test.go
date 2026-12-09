package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"ticketflow/internal/config"
	"ticketflow/internal/mailer"
)

var codeRE = regexp.MustCompile(`[A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5}`)

type testApp struct {
	t      *testing.T
	srv    *httptest.Server
	mail   *mailer.MemoryMailer
	client *http.Client // con cookies y sin seguir redirecciones
	logs   *bytes.Buffer
}

func testConfig() config.Config {
	cfg := config.Defaults()
	cfg.HashIterations = 1000
	cfg.FixturesDir = "../../fixtures"
	return cfg
}

func newTestApp(t *testing.T, cfg config.Config) *testApp {
	t.Helper()
	logs := &bytes.Buffer{}
	mail := mailer.NewMemoryMailer()
	return buildTestApp(t, cfg, mail, mail, logs, slog.NewTextHandler(logs, nil))
}

// buildTestApp arranca la aplicación con el mailer y el manejador de log indicados.
// mail es el buzón en memoria que consultan los tests; send es lo que usa la aplicación
// (el mismo buzón, o un envoltorio que falle).
func buildTestApp(t *testing.T, cfg config.Config, mail *mailer.MemoryMailer, send mailer.Mailer, logs *bytes.Buffer, h slog.Handler) *testApp {
	t.Helper()
	a, err := New(context.Background(), cfg, slog.New(h), send)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler)
	t.Cleanup(func() {
		srv.Close()
		a.Close()
	})
	jar, _ := cookiejar.New(nil)
	return &testApp{
		t: t, srv: srv, mail: mail, logs: logs,
		client: &http.Client{
			Jar:           jar,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// api envía una petición JSON y devuelve estado y cuerpo.
func (a *testApp) api(method, path, token string, body any) (int, []byte) {
	a.t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			a.t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, a.srv.URL+path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	// Cliente sin cookies: la API solo debe usar el token.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

type m = map[string]any

func decode(t *testing.T, raw []byte) m {
	t.Helper()
	var out m
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("JSON no válido: %q", raw)
	}
	return out
}

func (a *testApp) login(email, password string) string {
	a.t.Helper()
	status, raw := a.api("POST", "/api/v1/auth/login", "", m{"email": email, "password": password})
	if status != http.StatusOK {
		a.t.Fatalf("login de %s: estado %d: %s", email, status, raw)
	}
	return decode(a.t, raw)["access_token"].(string)
}

func (a *testApp) lastCode(to string) string {
	a.t.Helper()
	msgs := a.mail.SentTo(to)
	if len(msgs) == 0 {
		a.t.Fatalf("sin correos para %s", to)
	}
	code := codeRE.FindString(msgs[len(msgs)-1].Body)
	if code == "" {
		a.t.Fatalf("sin código en el correo: %q", msgs[len(msgs)-1].Body)
	}
	return code
}

// web envía un formulario o hace un GET con el cliente que guarda cookies.
func (a *testApp) web(method, path string, form url.Values, headers map[string]string) (*http.Response, string) {
	a.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, a.srv.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, string(raw)
}

func (a *testApp) sessionCookie() *http.Cookie {
	u, _ := url.Parse(a.srv.URL + "/app")
	for _, c := range a.client.Jar.Cookies(u) {
		if c.Name == "ticketflow_session" {
			return c
		}
	}
	return nil
}

// ---------- Arranque y fixtures ----------

func TestFixturesAreLoadedWithAllRoles(t *testing.T) {
	a := newTestApp(t, testConfig())
	want := map[string]string{
		"admin@ticketflow.test":    "global_admin",
		"orgadmin@ticketflow.test": "org_admin",
		"agente@ticketflow.test":   "agent",
		"cliente@ticketflow.test":  "customer",
	}
	passwords := map[string]string{
		"admin@ticketflow.test":    "Admin-Global-2024",
		"orgadmin@ticketflow.test": "Org-Admin-2024",
		"agente@ticketflow.test":   "Agente-Soporte-2024",
		"cliente@ticketflow.test":  "Cliente-Demo-2024",
	}
	for email, role := range want {
		token := a.login(email, passwords[email])
		status, raw := a.api("GET", "/api/v1/auth/me", token, nil)
		if status != 200 || decode(t, raw)["role"] != role {
			t.Errorf("%s: estado %d, cuerpo %s, rol esperado %s", email, status, raw, role)
		}
	}
}

func TestStartupFailsWithoutFixturesAndCanSkipThem(t *testing.T) {
	cfg := testConfig()
	cfg.FixturesDir = t.TempDir()
	if _, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), mailer.NewMemoryMailer()); err == nil {
		t.Error("se esperaba un error si faltan los fixtures")
	}

	cfg.LoadFixtures = false
	a := newTestApp(t, cfg)
	status, _ := a.api("POST", "/api/v1/auth/login", "", m{"email": "admin@ticketflow.test", "password": "Admin-Global-2024"})
	if status != http.StatusUnauthorized {
		t.Errorf("sin fixtures no debe existir ningún usuario: estado %d", status)
	}
}

func TestNewRequiresLoggerAndMailer(t *testing.T) {
	if _, err := New(context.Background(), testConfig(), nil, mailer.NewMemoryMailer()); err == nil {
		t.Error("se esperaba un error sin logger")
	}
	if _, err := New(context.Background(), testConfig(), slog.Default(), nil); err == nil {
		t.Error("se esperaba un error sin mailer")
	}
}

// ---------- API ----------

func TestAPIRegisterLoginMeLogout(t *testing.T) {
	a := newTestApp(t, testConfig())

	status, raw := a.api("POST", "/api/v1/auth/register", "", m{"email": "Nuevo@Example.com", "name": "Nuria Nueva", "password": "una-clave-larga"})
	if status != http.StatusCreated {
		t.Fatalf("registro: estado %d: %s", status, raw)
	}
	user := decode(t, raw)
	if user["email"] != "nuevo@example.com" || user["name"] != "Nuria Nueva" || user["role"] != "customer" || user["id"] == nil {
		t.Errorf("usuario inesperado: %v", user)
	}
	if strings.Contains(string(raw), "password") || strings.Contains(string(raw), "pbkdf2") {
		t.Errorf("la respuesta expone datos de la contraseña: %s", raw)
	}

	status, raw = a.api("POST", "/api/v1/auth/login", "", m{"email": "nuevo@example.com", "password": "una-clave-larga"})
	if status != http.StatusOK {
		t.Fatalf("login: estado %d: %s", status, raw)
	}
	login := decode(t, raw)
	token, _ := login["access_token"].(string)
	if token == "" || login["token_type"] != "Bearer" {
		t.Fatalf("respuesta de login inesperada: %v", login)
	}
	expires, err := time.Parse(time.RFC3339, login["expires_at"].(string))
	if err != nil || time.Until(expires) < 23*time.Hour || time.Until(expires) > 25*time.Hour {
		t.Errorf("expires_at = %v (%v), se esperaban ~24 h", login["expires_at"], err)
	}
	if login["user"].(m)["email"] != "nuevo@example.com" {
		t.Errorf("usuario del login: %v", login["user"])
	}

	status, raw = a.api("GET", "/api/v1/auth/me", token, nil)
	if status != 200 || decode(t, raw)["email"] != "nuevo@example.com" {
		t.Errorf("me: estado %d: %s", status, raw)
	}

	if status, raw = a.api("POST", "/api/v1/auth/logout", token, nil); status != http.StatusNoContent || len(raw) != 0 {
		t.Errorf("logout: estado %d: %s", status, raw)
	}
	if status, _ = a.api("GET", "/api/v1/auth/me", token, nil); status != http.StatusUnauthorized {
		t.Errorf("tras el logout el token debe ser inválido: estado %d", status)
	}
	if status, _ = a.api("POST", "/api/v1/auth/logout", token, nil); status != http.StatusUnauthorized {
		t.Errorf("segundo logout con el mismo token: estado %d", status)
	}
}

func TestAPIRegisterCannotChooseRole(t *testing.T) {
	a := newTestApp(t, testConfig())
	status, raw := a.api("POST", "/api/v1/auth/register", "", m{
		"email": "intruso@example.com", "name": "Intruso", "password": "una-clave-larga", "role": "global_admin",
	})
	if status != http.StatusBadRequest {
		t.Errorf("estado %d, se esperaba 400: %s", status, raw)
	}
	if status, _ := a.api("POST", "/api/v1/auth/login", "", m{"email": "intruso@example.com", "password": "una-clave-larga"}); status != http.StatusUnauthorized {
		t.Error("no debe crearse la cuenta si la petición se rechazó")
	}
}

func TestAPIRegisterErrors(t *testing.T) {
	a := newTestApp(t, testConfig())

	status, raw := a.api("POST", "/api/v1/auth/register", "", m{"email": "malo", "name": "", "password": "123"})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("estado %d: %s", status, raw)
	}
	body := decode(t, raw)["error"].(m)
	fields := body["fields"].(m)
	if body["code"] != "validation_error" || fields["email"] == nil || fields["name"] == nil || fields["password"] == nil {
		t.Errorf("error inesperado: %v", body)
	}

	status, raw = a.api("POST", "/api/v1/auth/register", "", m{"email": "CLIENTE@ticketflow.test", "name": "Otro", "password": "una-clave-larga"})
	if status != http.StatusConflict || decode(t, raw)["error"].(m)["code"] != "email_taken" {
		t.Errorf("correo duplicado: estado %d: %s", status, raw)
	}
}

func TestAPILoginErrorsDoNotRevealWhetherAccountExists(t *testing.T) {
	a := newTestApp(t, testConfig())
	s1, b1 := a.api("POST", "/api/v1/auth/login", "", m{"email": "cliente@ticketflow.test", "password": "equivocada"})
	s2, b2 := a.api("POST", "/api/v1/auth/login", "", m{"email": "nadie@ticketflow.test", "password": "equivocada"})
	if s1 != http.StatusUnauthorized || s2 != http.StatusUnauthorized || !bytes.Equal(b1, b2) {
		t.Errorf("respuestas distintas: (%d %s) vs (%d %s)", s1, b1, s2, b2)
	}
}

func TestAPITokenExpires(t *testing.T) {
	cfg := testConfig()
	// El vencimiento se guarda en segundos enteros, así que con 1 s de vigencia
	// un token recién emitido podría ya haber caducado. Con 2 s no hay carrera.
	cfg.TokenTTL = 2 * time.Second
	a := newTestApp(t, cfg)
	token := a.login("cliente@ticketflow.test", "Cliente-Demo-2024")

	if status, _ := a.api("GET", "/api/v1/auth/me", token, nil); status != http.StatusOK {
		t.Fatalf("el token recién emitido debe valer: estado %d", status)
	}
	time.Sleep(2200 * time.Millisecond)
	status, raw := a.api("GET", "/api/v1/auth/me", token, nil)
	if status != http.StatusUnauthorized || decode(t, raw)["error"].(m)["code"] != "invalid_token" {
		t.Errorf("token expirado: estado %d: %s", status, raw)
	}
}

func TestAPIPasswordRecoveryFlow(t *testing.T) {
	a := newTestApp(t, testConfig())
	email := "cliente@ticketflow.test"
	oldToken := a.login(email, "Cliente-Demo-2024")

	status, raw := a.api("POST", "/api/v1/auth/password/forgot", "", m{"email": email})
	if status != http.StatusAccepted {
		t.Fatalf("forgot: estado %d: %s", status, raw)
	}
	forgotBody := string(raw)
	code := a.lastCode(email)
	if strings.Contains(forgotBody, code) {
		t.Error("la respuesta de la API no debe incluir el código")
	}

	// Un código incorrecto no sirve.
	status, raw = a.api("POST", "/api/v1/auth/password/reset", "", m{"email": email, "code": "AAAAA-AAAAA", "new_password": "clave-nueva-123"})
	if status != http.StatusBadRequest || decode(t, raw)["error"].(m)["code"] != "invalid_reset_code" {
		t.Errorf("código incorrecto: estado %d: %s", status, raw)
	}

	if status, raw = a.api("POST", "/api/v1/auth/password/reset", "", m{"email": email, "code": code, "new_password": "clave-nueva-123"}); status != http.StatusNoContent {
		t.Fatalf("reset: estado %d: %s", status, raw)
	}

	if status, _ = a.api("POST", "/api/v1/auth/login", "", m{"email": email, "password": "Cliente-Demo-2024"}); status != http.StatusUnauthorized {
		t.Error("la contraseña antigua no debe funcionar")
	}
	a.login(email, "clave-nueva-123")
	if status, _ = a.api("GET", "/api/v1/auth/me", oldToken, nil); status != http.StatusUnauthorized {
		t.Error("los tokens anteriores deben revocarse al cambiar la contraseña")
	}

	// El código solo se puede usar una vez.
	status, raw = a.api("POST", "/api/v1/auth/password/reset", "", m{"email": email, "code": code, "new_password": "otra-clave-456"})
	if status != http.StatusBadRequest || decode(t, raw)["error"].(m)["code"] != "invalid_reset_code" {
		t.Errorf("reutilización del código: estado %d: %s", status, raw)
	}
	if status, _ = a.api("POST", "/api/v1/auth/login", "", m{"email": email, "password": "otra-clave-456"}); status != http.StatusUnauthorized {
		t.Error("la reutilización del código cambió la contraseña")
	}
}

func TestAPIForgotPasswordDoesNotRevealWhetherAccountExists(t *testing.T) {
	a := newTestApp(t, testConfig())
	s1, b1 := a.api("POST", "/api/v1/auth/password/forgot", "", m{"email": "cliente@ticketflow.test"})
	s2, b2 := a.api("POST", "/api/v1/auth/password/forgot", "", m{"email": "nadie@ticketflow.test"})
	if s1 != http.StatusAccepted || s2 != http.StatusAccepted || !bytes.Equal(b1, b2) {
		t.Errorf("respuestas distintas: (%d %s) vs (%d %s)", s1, b1, s2, b2)
	}
	if n := len(a.mail.Sent()); n != 1 {
		t.Errorf("se esperaba 1 correo (solo la cuenta existente), hay %d", n)
	}
	if status, _ := a.api("POST", "/api/v1/auth/password/forgot", "", m{"email": "no-es-correo"}); status != http.StatusUnprocessableEntity {
		t.Errorf("correo mal formado: estado %d", status)
	}
}

func TestAPIResetCodeExpires(t *testing.T) {
	cfg := testConfig()
	cfg.ResetCodeTTL = time.Second
	a := newTestApp(t, cfg)
	email := "cliente@ticketflow.test"
	a.api("POST", "/api/v1/auth/password/forgot", "", m{"email": email})
	code := a.lastCode(email)

	time.Sleep(1200 * time.Millisecond)
	status, _ := a.api("POST", "/api/v1/auth/password/reset", "", m{"email": email, "code": code, "new_password": "clave-nueva-123"})
	if status != http.StatusBadRequest {
		t.Errorf("código expirado: estado %d", status)
	}
}

func TestAPIResetLocksAfterRepeatedWrongCodes(t *testing.T) {
	a := newTestApp(t, testConfig())
	email := "cliente@ticketflow.test"
	a.api("POST", "/api/v1/auth/password/forgot", "", m{"email": email})
	code := a.lastCode(email)

	for range 5 {
		a.api("POST", "/api/v1/auth/password/reset", "", m{"email": email, "code": "AAAAA-AAAAA", "new_password": "clave-nueva-123"})
	}
	status, _ := a.api("POST", "/api/v1/auth/password/reset", "", m{"email": email, "code": code, "new_password": "clave-nueva-123"})
	if status != http.StatusBadRequest {
		t.Errorf("tras 5 fallos el código debe quedar bloqueado: estado %d", status)
	}
}

func TestAPIIgnoresSessionCookie(t *testing.T) {
	a := newTestApp(t, testConfig())
	a.web("POST", "/app/login", url.Values{"email": {"cliente@ticketflow.test"}, "password": {"Cliente-Demo-2024"}}, nil)
	c := a.sessionCookie()
	if c == nil {
		t.Fatal("no se creó la cookie de sesión")
	}
	req, _ := http.NewRequest("GET", a.srv.URL+"/api/v1/auth/me", nil)
	req.AddCookie(c)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("la API no debe aceptar la cookie de sesión: estado %d", resp.StatusCode)
	}
}

// ---------- Panel web ----------

func TestWebPagesRender(t *testing.T) {
	a := newTestApp(t, testConfig())
	for path, heading := range map[string]string{
		"/app/login":           "Iniciar sesión",
		"/app/register":        "Crear cuenta",
		"/app/forgot-password": "Recuperar contraseña",
		"/app/reset-password":  "Restablecer contraseña",
	} {
		resp, body := a.web("GET", path, nil, nil)
		if resp.StatusCode != 200 || !strings.Contains(body, "<h1>"+heading+"</h1>") {
			t.Errorf("%s: estado %d, sin el título %q", path, resp.StatusCode, heading)
		}
	}
	resp, body := a.web("GET", "/app/static/style.css", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "font-family") {
		t.Errorf("CSS: estado %d", resp.StatusCode)
	}
	resp, _ = a.web("GET", "/", nil, nil)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/app" {
		t.Errorf("raíz: estado %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestWebHomeRequiresLogin(t *testing.T) {
	a := newTestApp(t, testConfig())
	resp, _ := a.web("GET", "/app", nil, nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/app/login" {
		t.Errorf("estado %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestWebRegisterLoginLogout(t *testing.T) {
	a := newTestApp(t, testConfig())

	resp, _ := a.web("POST", "/app/register", url.Values{
		"name": {"Rosa Web"}, "email": {"rosa@example.com"}, "password": {"clave-larga-1"}, "password_confirm": {"clave-larga-1"},
	}, nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/app/login?registered=1" {
		t.Fatalf("registro: estado %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	_, body := a.web("GET", "/app/login?registered=1", nil, nil)
	if !strings.Contains(body, "Cuenta creada") {
		t.Error("falta el aviso de cuenta creada")
	}

	resp, _ = a.web("POST", "/app/login", url.Values{"email": {"rosa@example.com"}, "password": {"clave-larga-1"}}, nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/app" {
		t.Fatalf("login: estado %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	cookie := a.sessionCookie()
	if cookie == nil || cookie.Value == "" {
		t.Fatal("no se creó la cookie de sesión")
	}
	var setCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "ticketflow_session" {
			setCookie = c
		}
	}
	if setCookie == nil || !setCookie.HttpOnly || setCookie.SameSite != http.SameSiteLaxMode || setCookie.Path != "/app" || setCookie.Expires.IsZero() {
		t.Errorf("atributos de la cookie incorrectos: %+v", setCookie)
	}

	resp, body = a.web("GET", "/app", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "Rosa Web") || !strings.Contains(body, "rosa@example.com") || !strings.Contains(body, "customer") {
		t.Errorf("home: estado %d, cuerpo:\n%s", resp.StatusCode, body)
	}
	if resp, _ = a.web("GET", "/app/login", nil, nil); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/app" {
		t.Errorf("con sesión iniciada, /app/login debe redirigir a /app: estado %d", resp.StatusCode)
	}

	resp, _ = a.web("POST", "/app/logout", url.Values{}, nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/app/login" {
		t.Errorf("logout: estado %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if a.sessionCookie() != nil {
		t.Error("la cookie de sesión debe borrarse en el logout")
	}
	// El token de la cookie ya no sirve ni siquiera si alguien lo conservó.
	status, _ := a.api("GET", "/api/v1/auth/me", cookie.Value, nil)
	if status != http.StatusUnauthorized {
		t.Errorf("el token cerrado sigue activo: estado %d", status)
	}
	if resp, _ = a.web("GET", "/app", nil, nil); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("tras el logout /app debe redirigir: estado %d", resp.StatusCode)
	}
}

func TestWebRegisterErrors(t *testing.T) {
	a := newTestApp(t, testConfig())
	post := func(name, email, pw, confirm string) (int, string) {
		resp, body := a.web("POST", "/app/register", url.Values{
			"name": {name}, "email": {email}, "password": {pw}, "password_confirm": {confirm},
		}, nil)
		return resp.StatusCode, body
	}

	if status, body := post("Ana", "ana@example.com", "clave-larga-1", "otra-distinta"); status != http.StatusUnprocessableEntity || !strings.Contains(body, "no coinciden") {
		t.Errorf("contraseñas distintas: estado %d", status)
	}
	status, body := post("", "no-es-correo", "123", "123")
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "correo electrónico válido") || !strings.Contains(body, "entre 8 y 128") || !strings.Contains(body, "nombre es obligatorio") {
		t.Errorf("campos inválidos: estado %d", status)
	}
	if strings.Contains(body, "clave-larga") || strings.Contains(body, `value="123"`) {
		t.Error("el formulario no debe devolver contraseñas")
	}
	status, body = post("Otro Cliente", "cliente@ticketflow.test", "clave-larga-1", "clave-larga-1")
	if status != http.StatusConflict || !strings.Contains(body, "ya existe una cuenta") || !strings.Contains(body, `value="Otro Cliente"`) {
		t.Errorf("correo duplicado: estado %d", status)
	}
}

func TestWebLoginFailureKeepsEmailOnly(t *testing.T) {
	a := newTestApp(t, testConfig())
	resp, body := a.web("POST", "/app/login", url.Values{"email": {"cliente@ticketflow.test"}, "password": {"incorrecta-xyz"}}, nil)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "Correo o contraseña incorrectos") {
		t.Errorf("estado %d", resp.StatusCode)
	}
	if !strings.Contains(body, `value="cliente@ticketflow.test"`) || strings.Contains(body, "incorrecta-xyz") {
		t.Error("debe conservar el correo y no reimprimir la contraseña")
	}
	if a.sessionCookie() != nil {
		t.Error("un login fallido no debe crear cookie")
	}
}

func TestWebPasswordRecoveryFlow(t *testing.T) {
	a := newTestApp(t, testConfig())
	email := "agente@ticketflow.test"

	resp, body := a.web("POST", "/app/forgot-password", url.Values{"email": {email}}, nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "hemos enviado un código") || !strings.Contains(body, `value="`+email+`"`) {
		t.Fatalf("forgot: estado %d, cuerpo:\n%s", resp.StatusCode, body)
	}
	code := a.lastCode(email)
	if strings.Contains(body, code) {
		t.Error("la página no debe mostrar el código")
	}

	resp, body = a.web("POST", "/app/reset-password", url.Values{
		"email": {email}, "code": {"AAAAA-AAAAA"}, "new_password": {"clave-web-nueva"}, "password_confirm": {"clave-web-nueva"},
	}, nil)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "no es válido o ha caducado") {
		t.Errorf("código incorrecto: estado %d", resp.StatusCode)
	}
	resp, body = a.web("POST", "/app/reset-password", url.Values{
		"email": {email}, "code": {code}, "new_password": {"clave-web-nueva"}, "password_confirm": {"distinta-xx"},
	}, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "no coinciden") {
		t.Errorf("confirmación distinta: estado %d", resp.StatusCode)
	}

	resp, _ = a.web("POST", "/app/reset-password", url.Values{
		"email": {email}, "code": {strings.ToLower(code)}, "new_password": {"clave-web-nueva"}, "password_confirm": {"clave-web-nueva"},
	}, nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/app/login?reset=1" {
		t.Fatalf("reset: estado %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, body = a.web("GET", "/app/login?reset=1", nil, nil); !strings.Contains(body, "Contraseña actualizada") {
		t.Error("falta el aviso de contraseña actualizada")
	}
	a.login(email, "clave-web-nueva")

	// Mismo código otra vez: ya consumido.
	resp, _ = a.web("POST", "/app/reset-password", url.Values{
		"email": {email}, "code": {code}, "new_password": {"otra-clave-yy"}, "password_confirm": {"otra-clave-yy"},
	}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("reutilización: estado %d", resp.StatusCode)
	}
}

func TestWebForgotPasswordDoesNotRevealWhetherAccountExists(t *testing.T) {
	a := newTestApp(t, testConfig())
	r1, b1 := a.web("POST", "/app/forgot-password", url.Values{"email": {"cliente@ticketflow.test"}}, nil)
	r2, b2 := a.web("POST", "/app/forgot-password", url.Values{"email": {"nadie@ticketflow.test"}}, nil)
	if r1.StatusCode != 200 || r2.StatusCode != 200 {
		t.Fatalf("estados %d y %d", r1.StatusCode, r2.StatusCode)
	}
	if strings.ReplaceAll(b1, "cliente@ticketflow.test", "X") != strings.ReplaceAll(b2, "nadie@ticketflow.test", "X") {
		t.Error("las páginas difieren según exista o no la cuenta")
	}
	if r, _ := a.web("POST", "/app/forgot-password", url.Values{"email": {"mal"}}, nil); r.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("correo mal formado: estado %d", r.StatusCode)
	}
}

func TestWebRejectsCrossOriginPosts(t *testing.T) {
	a := newTestApp(t, testConfig())
	form := url.Values{"email": {"cliente@ticketflow.test"}, "password": {"Cliente-Demo-2024"}}

	resp, _ := a.web("POST", "/app/login", form, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("POST entre orígenes: estado %d, se esperaba 403", resp.StatusCode)
	}
	if a.sessionCookie() != nil {
		t.Error("una petición bloqueada no debe iniciar sesión")
	}
	resp, _ = a.web("POST", "/app/login", form, map[string]string{"Origin": "https://sitio-malicioso.example"})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("Origin ajeno: estado %d, se esperaba 403", resp.StatusCode)
	}
	resp, _ = a.web("POST", "/app/login", form, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("mismo origen: estado %d, se esperaba 303", resp.StatusCode)
	}
}

func TestSecretsAreNotWrittenToLogs(t *testing.T) {
	a := newTestApp(t, testConfig())
	token := a.login("cliente@ticketflow.test", "Cliente-Demo-2024")
	a.api("POST", "/api/v1/auth/password/forgot", "", m{"email": "cliente@ticketflow.test"})
	code := a.lastCode("cliente@ticketflow.test")
	a.api("POST", "/api/v1/auth/password/reset", "", m{"email": "cliente@ticketflow.test", "code": code, "new_password": "clave-secreta-777"})

	logs := a.logs.String()
	for _, secret := range []string{token, code, "Cliente-Demo-2024", "clave-secreta-777"} {
		if strings.Contains(logs, secret) {
			t.Errorf("el log contiene un dato secreto: %q", secret)
		}
	}
}

func TestLogMailsOptionWritesMessagesToLog(t *testing.T) {
	cfg := testConfig()
	cfg.LogMails = true
	a := newTestApp(t, cfg)
	a.api("POST", "/api/v1/auth/password/forgot", "", m{"email": "cliente@ticketflow.test"})
	code := a.lastCode("cliente@ticketflow.test")
	if !strings.Contains(a.logs.String(), code) {
		t.Error("con LogMails el código debe aparecer en el log")
	}
}
