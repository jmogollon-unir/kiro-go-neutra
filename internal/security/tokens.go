package security

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

const (
	tokenBytes = 32

	// codeAlphabet tiene 32 símbolos (sin 0, O, 1, I) para que cada byte
	// aleatorio se reparta de forma uniforme con una máscara de 5 bits.
	codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	codeLength   = 10
)

// NewToken genera un token de acceso de 256 bits codificado en base64url.
func NewToken() (string, error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generar token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken devuelve el SHA-256 en hexadecimal de un token o código. Es
// suficiente para valores de alta entropía; no sirve para contraseñas.
func HashToken(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// EqualHashes compara dos hashes hexadecimales en tiempo constante.
func EqualHashes(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// NewResetCode genera un código de recuperación de 10 símbolos (50 bits) con el
// formato XXXXX-XXXXX.
func NewResetCode() (string, error) {
	b := make([]byte, codeLength)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generar código: %w", err)
	}
	out := make([]byte, 0, codeLength+1)
	for i, v := range b {
		if i == codeLength/2 {
			out = append(out, '-')
		}
		out = append(out, codeAlphabet[v&31])
	}
	return string(out), nil
}

// NormalizeResetCode deja el código en su forma canónica: mayúsculas y sin
// espacios ni guiones, de modo que "abcde-fghjk" y "ABCDEFGHJK" sean iguales.
func NormalizeResetCode(code string) string {
	code = strings.ToUpper(code)
	return strings.NewReplacer(" ", "", "-", "", "\t", "").Replace(code)
}
