package templates

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ticketflow/internal/models"
)

func TestRenderAllPages(t *testing.T) {
	r, err := New()
	if err != nil {
		t.Fatal(err)
	}
	user := &models.User{Name: "Ana", Email: "ana@x.test", Role: models.RoleAgent}
	for _, name := range pages {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			if err := r.Render(rec, http.StatusOK, name, Page{Title: "Título " + name, User: user}); err != nil {
				t.Fatal(err)
			}
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
				t.Errorf("estado %d, Content-Type %q", rec.Code, rec.Header().Get("Content-Type"))
			}
			if !strings.Contains(body, "Título "+name) || !strings.Contains(body, `lang="es"`) {
				t.Errorf("la página no usa el layout: %s", body)
			}
		})
	}
}

func TestRenderEscapesUserInput(t *testing.T) {
	r, _ := New()
	rec := httptest.NewRecorder()
	evil := `"><script>alert(1)</script>`
	err := r.Render(rec, http.StatusUnprocessableEntity, "register", Page{
		Title:       "Crear cuenta",
		Form:        map[string]string{"name": evil, "email": evil},
		FieldErrors: map[string]string{"name": evil},
		Error:       evil,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("estado %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "<script>alert(1)") {
		t.Errorf("el HTML no escapó la entrada del usuario:\n%s", rec.Body.String())
	}
}

func TestRenderShowsErrorsNoticeAndFormValues(t *testing.T) {
	r, _ := New()
	rec := httptest.NewRecorder()
	_ = r.Render(rec, http.StatusOK, "login", Page{
		Title: "Iniciar sesión", Notice: "Aviso de prueba", Error: "Error de prueba",
		Form: map[string]string{"email": "ana@x.test"},
	})
	body := rec.Body.String()
	for _, want := range []string{"Aviso de prueba", "Error de prueba", `value="ana@x.test"`} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q en la página", want)
		}
	}
}

func TestRenderNeverPrefillsPasswordFields(t *testing.T) {
	r, _ := New()
	for _, name := range []string{"login", "register", "reset_password"} {
		rec := httptest.NewRecorder()
		_ = r.Render(rec, http.StatusOK, name, Page{
			Title: "x",
			Form:  map[string]string{"password": "secreto", "new_password": "secreto", "code": "ABCDE-FGHJK"},
		})
		if strings.Contains(rec.Body.String(), "secreto") || strings.Contains(rec.Body.String(), "ABCDE-FGHJK") {
			t.Errorf("%s reimprime una contraseña o un código", name)
		}
	}
}

func TestRenderLogoutFormOnlyWhenAuthenticated(t *testing.T) {
	r, _ := New()
	anon, auth := httptest.NewRecorder(), httptest.NewRecorder()
	_ = r.Render(anon, http.StatusOK, "login", Page{Title: "x"})
	_ = r.Render(auth, http.StatusOK, "home", Page{Title: "x", User: &models.User{Name: "Ana", Email: "a@x.test", Role: models.RoleCustomer}})
	if strings.Contains(anon.Body.String(), "/app/logout") {
		t.Error("un visitante no debe ver el cierre de sesión")
	}
	if !strings.Contains(auth.Body.String(), `action="/app/logout"`) {
		t.Error("un usuario autenticado debe ver el cierre de sesión")
	}
}

func TestRenderUnknownTemplate(t *testing.T) {
	r, _ := New()
	rec := httptest.NewRecorder()
	if err := r.Render(rec, http.StatusOK, "no-existe", Page{}); err == nil {
		t.Error("se esperaba un error")
	}
	if rec.Body.Len() != 0 {
		t.Error("no debe escribirse nada si la plantilla no existe")
	}
}

func TestStaticServesCSS(t *testing.T) {
	h, err := Static()
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/style.css", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "css") {
		t.Errorf("estado %d, Content-Type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}
