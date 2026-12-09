package security

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func newTestHasher(t *testing.T) *Hasher {
	t.Helper()
	h, err := NewHasher(1000)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestNewHasherRejectsInvalidIterations(t *testing.T) {
	for _, n := range []int{0, -5, maxStoredIterations + 1} {
		if _, err := NewHasher(n); err == nil {
			t.Errorf("NewHasher(%d): se esperaba un error", n)
		}
	}
}

func TestHashAndVerify(t *testing.T) {
	h := newTestHasher(t)
	hash, err := h.Hash("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "pbkdf2-sha256$1000$") {
		t.Errorf("formato inesperado: %q", hash)
	}
	if strings.Contains(hash, "correct horse") {
		t.Error("el hash contiene la contraseña en claro")
	}

	ok, err := h.Verify("correct horse battery", hash)
	if err != nil || !ok {
		t.Errorf("Verify con la contraseña correcta = (%v, %v)", ok, err)
	}
	ok, err = h.Verify("incorrecta", hash)
	if err != nil || ok {
		t.Errorf("Verify con contraseña incorrecta = (%v, %v)", ok, err)
	}
}

func TestHashUsesRandomSalt(t *testing.T) {
	h := newTestHasher(t)
	a, _ := h.Hash("misma")
	b, _ := h.Hash("misma")
	if a == b {
		t.Error("dos hashes de la misma contraseña son idénticos: la sal no es aleatoria")
	}
}

func TestVerifyUsesStoredIterations(t *testing.T) {
	slow, _ := NewHasher(2000)
	hash, _ := slow.Hash("secreto-largo")
	fast := newTestHasher(t)
	ok, err := fast.Verify("secreto-largo", hash)
	if err != nil || !ok {
		t.Errorf("un hash con otras iteraciones debe verificarse: (%v, %v)", ok, err)
	}
}

func TestVerifyMalformedHash(t *testing.T) {
	h := newTestHasher(t)
	cases := []string{
		"",
		"texto-plano",
		"bcrypt$1000$c2Fs$aGFzaA",
		"pbkdf2-sha256$abc$c2Fs$aGFzaA",
		"pbkdf2-sha256$0$c2Fs$aGFzaA",
		"pbkdf2-sha256$99999999999$c2Fs$aGFzaA",
		"pbkdf2-sha256$1000$!!!$aGFzaA",
		"pbkdf2-sha256$1000$c2Fs$!!!",
		"pbkdf2-sha256$1000$$aGFzaA",
		"pbkdf2-sha256$1000$c2Fs$",
		"pbkdf2-sha256$1000$c2Fs$aGFzaA$extra",
	}
	for _, stored := range cases {
		ok, err := h.Verify("x", stored)
		if ok || !errors.Is(err, ErrMalformedHash) {
			t.Errorf("Verify(%q) = (%v, %v); se esperaba ErrMalformedHash", stored, ok, err)
		}
	}
}

func TestNewTokenIsUniqueAndURLSafe(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		tok, err := NewToken()
		if err != nil {
			t.Fatal(err)
		}
		if len(tok) != 43 { // 32 bytes en base64url sin relleno
			t.Fatalf("longitud %d, se esperaban 43", len(tok))
		}
		if !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(tok) {
			t.Fatalf("token con caracteres no seguros: %q", tok)
		}
		if seen[tok] {
			t.Fatal("token repetido")
		}
		seen[tok] = true
	}
}

func TestHashTokenIsDeterministicAndHidesValue(t *testing.T) {
	a := HashToken("abc")
	if a != HashToken("abc") {
		t.Error("HashToken no es determinista")
	}
	if a == HashToken("abd") {
		t.Error("valores distintos dieron el mismo hash")
	}
	if len(a) != 64 {
		t.Errorf("longitud %d, se esperaban 64 caracteres hex", len(a))
	}
	if !EqualHashes(a, HashToken("abc")) || EqualHashes(a, HashToken("abd")) {
		t.Error("EqualHashes no distingue correctamente")
	}
}

func TestNewResetCodeFormat(t *testing.T) {
	re := regexp.MustCompile(`^[A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5}$`)
	seen := map[string]bool{}
	for range 200 {
		code, err := NewResetCode()
		if err != nil {
			t.Fatal(err)
		}
		if !re.MatchString(code) {
			t.Fatalf("formato inesperado: %q", code)
		}
		if seen[code] {
			t.Fatalf("código repetido: %q", code)
		}
		seen[code] = true
	}
}

func TestNormalizeResetCode(t *testing.T) {
	cases := map[string]string{
		"ABCDE-FGHJK":   "ABCDEFGHJK",
		"abcde-fghjk":   "ABCDEFGHJK",
		" abcde fghjk ": "ABCDEFGHJK",
		"ABCDEFGHJK":    "ABCDEFGHJK",
		"":              "",
		"- -":           "",
	}
	for in, want := range cases {
		if got := NormalizeResetCode(in); got != want {
			t.Errorf("NormalizeResetCode(%q) = %q, se esperaba %q", in, got, want)
		}
	}
}
