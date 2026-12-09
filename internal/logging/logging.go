// Package logging crea el logger estructurado de la aplicación.
package logging

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// Formatos de log.
const (
	FormatJSON = "json"
	FormatText = "text"
)

// ParseLevel interpreta un nivel de log (debug, info, warn o error), sin
// distinguir mayúsculas. Vacío equivale a info.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("nivel de log desconocido: %q (usa debug, info, warn o error)", s)
}

// New crea un logger que escribe en w. El formato json escribe un objeto JSON
// por línea, con las claves time, level y msg más los atributos de cada
// registro; text escribe pares clave=valor. Vacío equivale a json.
func New(w io.Writer, format string, level slog.Level) (*slog.Logger, error) {
	opts := &slog.HandlerOptions{Level: level}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", FormatJSON:
		return slog.New(slog.NewJSONHandler(w, opts)), nil
	case FormatText:
		return slog.New(slog.NewTextHandler(w, opts)), nil
	}
	return nil, fmt.Errorf("formato de log desconocido: %q (usa json o text)", format)
}
