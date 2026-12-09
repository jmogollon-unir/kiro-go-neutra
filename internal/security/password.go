// Package security reúne las primitivas criptográficas: hash de contraseñas,
// tokens de acceso y códigos de recuperación.
package security

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	hashScheme = "pbkdf2-sha256"
	saltLen    = 16
	keyLen     = 32
	// maxStoredIterations evita que un hash manipulado en la base de datos
	// provoque un cálculo de duración arbitraria.
	maxStoredIterations = 10_000_000
)

// Hasher calcula y verifica hashes de contraseña con PBKDF2-HMAC-SHA256.
// El formato almacenado es pbkdf2-sha256$iteraciones$sal$hash (base64 sin relleno).
type Hasher struct {
	iterations int
}

// NewHasher crea un Hasher con el número de iteraciones indicado.
func NewHasher(iterations int) (*Hasher, error) {
	if iterations < 1 || iterations > maxStoredIterations {
		return nil, fmt.Errorf("iteraciones de PBKDF2 fuera de rango: %d", iterations)
	}
	return &Hasher{iterations: iterations}, nil
}

// Hash devuelve el hash de la contraseña con una sal aleatoria nueva.
func (h *Hasher) Hash(password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generar sal: %w", err)
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, h.iterations, keyLen)
	if err != nil {
		return "", fmt.Errorf("derivar clave: %w", err)
	}
	enc := base64.RawStdEncoding
	return strings.Join([]string{
		hashScheme,
		strconv.Itoa(h.iterations),
		enc.EncodeToString(salt),
		enc.EncodeToString(key),
	}, "$"), nil
}

// ErrMalformedHash indica que el hash almacenado no tiene el formato esperado.
var ErrMalformedHash = errors.New("hash de contraseña con formato no válido")

// Verify comprueba la contraseña contra un hash almacenado. Devuelve
// (false, nil) si la contraseña no coincide y un error si el hash está dañado.
func (h *Hasher) Verify(password, stored string) (bool, error) {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != hashScheme {
		return false, ErrMalformedHash
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < 1 || iterations > maxStoredIterations {
		return false, ErrMalformedHash
	}
	enc := base64.RawStdEncoding
	salt, err := enc.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false, ErrMalformedHash
	}
	want, err := enc.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false, ErrMalformedHash
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iterations, len(want))
	if err != nil {
		return false, fmt.Errorf("derivar clave: %w", err)
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
