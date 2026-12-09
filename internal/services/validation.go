package services

import (
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxEmailLen    = 254
	maxNameLen     = 100
	minPasswordLen = 8
	maxPasswordLen = 128
)

// NormalizeEmail recorta espacios y pasa el correo a minúsculas.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// validEmail comprueba que el correo (ya normalizado) sea una dirección simple
// del tipo usuario@dominio.tld, sin nombre visible ni comentarios.
func validEmail(email string) bool {
	if email == "" || len(email) > maxEmailLen {
		return false
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Name != "" || addr.Address != email {
		return false
	}
	at := strings.LastIndexByte(email, '@')
	domain := email[at+1:]
	return at > 0 && strings.Contains(domain, ".") && !strings.HasSuffix(domain, ".")
}

func validName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	if n == 0 || n > maxNameLen {
		return name, false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return name, false
		}
	}
	return name, true
}

func validPassword(password string) bool {
	n := utf8.RuneCountInString(password)
	return n >= minPasswordLen && n <= maxPasswordLen
}

const (
	msgEmailInvalid    = "indica un correo electrónico válido"
	msgNameInvalid     = "el nombre es obligatorio y admite hasta 100 caracteres sin saltos de línea"
	msgPasswordInvalid = "la contraseña debe tener entre 8 y 128 caracteres"
	msgRoleInvalid     = "el rol debe ser org_admin, agent o customer"
)
