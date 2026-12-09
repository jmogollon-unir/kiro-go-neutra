// Package config lee la configuración de la aplicación desde variables de entorno.
package config

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config agrupa los parámetros de ejecución de TicketFlow.
type Config struct {
	// Addr es la dirección de escucha del servidor HTTP.
	Addr string
	// TokenTTL es la vigencia de un token de acceso.
	TokenTTL time.Duration
	// ResetCodeTTL es la vigencia de un código de recuperación de contraseña.
	ResetCodeTTL time.Duration
	// InvitationTTL es la vigencia del enlace de invitación a una organización.
	InvitationTTL time.Duration
	// BaseURL es la URL pública de la aplicación, sin barra final. Se usa para
	// construir los enlaces que se envían por correo.
	BaseURL string
	// ExportMaxRows es el máximo de tickets que admite una exportación.
	ExportMaxRows int
	// AuditMaxEvents es el número de entradas de auditoría que se conservan.
	AuditMaxEvents int
	// NotificationsMax es el número de notificaciones que se conservan.
	NotificationsMax int
	// LogFormat es el formato del log: json o text.
	LogFormat string
	// LogLevel es el nivel mínimo del log: debug, info, warn o error.
	LogLevel string
	// HashIterations es el número de iteraciones de PBKDF2 para las contraseñas.
	HashIterations int
	// FixturesDir es el directorio con los datos de prueba en JSON.
	FixturesDir string
	// LoadFixtures indica si se cargan los datos de prueba al arrancar.
	LoadFixtures bool
	// CookieSecure marca la cookie de sesión del panel web como Secure.
	CookieSecure bool
	// LogMails escribe en el log los correos enviados (solo para desarrollo).
	LogMails bool
}

// Valores por defecto.
const (
	DefaultAddr          = ":8080"
	DefaultTokenTTL      = 24 * time.Hour
	DefaultResetCodeTTL  = 15 * time.Minute
	DefaultInvitationTTL = 72 * time.Hour
	DefaultBaseURL       = "http://localhost:8080"
	DefaultExportMaxRows = 5000

	// MaxExportMaxRows es el máximo aceptado al leer el entorno; una
	// exportación se genera en memoria.
	MaxExportMaxRows      = 100_000
	DefaultAuditMaxEvents = 50_000
	DefaultNotifications  = 50_000
	DefaultLogFormat      = "json"
	DefaultLogLevel       = "info"

	// MaxRetention es el máximo aceptado para los límites de auditoría y
	// notificaciones; se guardan en memoria.
	MaxRetention = 1_000_000

	DefaultHashIterations = 600_000
	DefaultFixturesDir    = "fixtures"

	// MinHashIterations es el mínimo aceptado al leer el entorno.
	MinHashIterations = 10_000
)

// Defaults devuelve la configuración por defecto.
func Defaults() Config {
	return Config{
		Addr:             DefaultAddr,
		TokenTTL:         DefaultTokenTTL,
		ResetCodeTTL:     DefaultResetCodeTTL,
		InvitationTTL:    DefaultInvitationTTL,
		BaseURL:          DefaultBaseURL,
		ExportMaxRows:    DefaultExportMaxRows,
		AuditMaxEvents:   DefaultAuditMaxEvents,
		NotificationsMax: DefaultNotifications,
		LogFormat:        DefaultLogFormat,
		LogLevel:         DefaultLogLevel,
		HashIterations:   DefaultHashIterations,
		FixturesDir:      DefaultFixturesDir,
		LoadFixtures:     true,
	}
}

// Load construye la configuración a partir de las variables de entorno
// TICKETFLOW_*. getenv suele ser os.Getenv; se inyecta para poder probarlo.
func Load(getenv func(string) string) (Config, error) {
	cfg := Defaults()

	if v := getenv("TICKETFLOW_ADDR"); v != "" {
		cfg.Addr = v
	}
	if v := getenv("TICKETFLOW_FIXTURES_DIR"); v != "" {
		cfg.FixturesDir = v
	}

	var err error
	if cfg.TokenTTL, err = duration(getenv, "TICKETFLOW_TOKEN_TTL", cfg.TokenTTL); err != nil {
		return Config{}, err
	}
	if cfg.ResetCodeTTL, err = duration(getenv, "TICKETFLOW_RESET_CODE_TTL", cfg.ResetCodeTTL); err != nil {
		return Config{}, err
	}
	if cfg.InvitationTTL, err = duration(getenv, "TICKETFLOW_INVITATION_TTL", cfg.InvitationTTL); err != nil {
		return Config{}, err
	}
	if v := getenv("TICKETFLOW_BASE_URL"); v != "" {
		if cfg.BaseURL, err = baseURL(v); err != nil {
			return Config{}, err
		}
	}
	if cfg.LoadFixtures, err = boolean(getenv, "TICKETFLOW_LOAD_FIXTURES", cfg.LoadFixtures); err != nil {
		return Config{}, err
	}
	if cfg.CookieSecure, err = boolean(getenv, "TICKETFLOW_COOKIE_SECURE", cfg.CookieSecure); err != nil {
		return Config{}, err
	}
	if cfg.LogMails, err = boolean(getenv, "TICKETFLOW_LOG_MAILS", cfg.LogMails); err != nil {
		return Config{}, err
	}

	if v := getenv("TICKETFLOW_EXPORT_MAX_ROWS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("TICKETFLOW_EXPORT_MAX_ROWS: %q no es un entero", v)
		}
		if n < 1 || n > MaxExportMaxRows {
			return Config{}, fmt.Errorf("TICKETFLOW_EXPORT_MAX_ROWS: debe estar entre 1 y %d", MaxExportMaxRows)
		}
		cfg.ExportMaxRows = n
	}

	for _, r := range []struct {
		key string
		dst *int
	}{
		{"TICKETFLOW_AUDIT_MAX_EVENTS", &cfg.AuditMaxEvents},
		{"TICKETFLOW_NOTIFICATIONS_MAX", &cfg.NotificationsMax},
	} {
		v := getenv(r.key)
		if v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("%s: %q no es un entero", r.key, v)
		}
		if n < 1 || n > MaxRetention {
			return Config{}, fmt.Errorf("%s: debe estar entre 1 y %d", r.key, MaxRetention)
		}
		*r.dst = n
	}

	if v := strings.ToLower(strings.TrimSpace(getenv("TICKETFLOW_LOG_FORMAT"))); v != "" {
		if v != "json" && v != "text" {
			return Config{}, fmt.Errorf("TICKETFLOW_LOG_FORMAT: %q no es válido (usa json o text)", v)
		}
		cfg.LogFormat = v
	}
	if v := strings.ToLower(strings.TrimSpace(getenv("TICKETFLOW_LOG_LEVEL"))); v != "" {
		switch v {
		case "debug", "info", "warn", "error":
			cfg.LogLevel = v
		default:
			return Config{}, fmt.Errorf("TICKETFLOW_LOG_LEVEL: %q no es válido (usa debug, info, warn o error)", v)
		}
	}

	if v := getenv("TICKETFLOW_PASSWORD_HASH_ITERATIONS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("TICKETFLOW_PASSWORD_HASH_ITERATIONS: %q no es un entero", v)
		}
		if n < MinHashIterations {
			return Config{}, fmt.Errorf("TICKETFLOW_PASSWORD_HASH_ITERATIONS: el mínimo es %d", MinHashIterations)
		}
		cfg.HashIterations = n
	}

	return cfg, nil
}

func duration(getenv func(string) string, key string, def time.Duration) (time.Duration, error) {
	v := getenv(key)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %q no es una duración válida (ejemplo: 30m)", key, v)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s: la duración debe ser positiva", key)
	}
	return d, nil
}

func boolean(getenv func(string) string, key string, def bool) (bool, error) {
	v := getenv(key)
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s: %q no es un booleano válido", key, v)
	}
	return b, nil
}

// baseURL valida la URL pública y le quita la barra final.
func baseURL(v string) (string, error) {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", fmt.Errorf("TICKETFLOW_BASE_URL: %q debe ser una URL http(s) con host, sin credenciales, query ni fragmento", v)
	}
	return strings.TrimRight(v, "/"), nil
}
