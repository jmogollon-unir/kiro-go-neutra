package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg != Defaults() {
		t.Errorf("sin variables se esperaban los valores por defecto, got %+v", cfg)
	}
	if cfg.Addr != ":8080" || cfg.TokenTTL != 24*time.Hour || cfg.ResetCodeTTL != 15*time.Minute ||
		cfg.InvitationTTL != 72*time.Hour || cfg.ExportMaxRows != 5000 || cfg.AuditMaxEvents != 50_000 || cfg.NotificationsMax != 50_000 ||
		cfg.LogFormat != "json" || cfg.LogLevel != "info" || cfg.BaseURL != "http://localhost:8080" ||
		cfg.HashIterations != 600_000 || cfg.FixturesDir != "fixtures" || !cfg.LoadFixtures ||
		cfg.CookieSecure || cfg.LogMails {
		t.Errorf("valores por defecto inesperados: %+v", cfg)
	}
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"TICKETFLOW_ADDR":                     "127.0.0.1:9000",
		"TICKETFLOW_TOKEN_TTL":                "2h30m",
		"TICKETFLOW_RESET_CODE_TTL":           "5m",
		"TICKETFLOW_INVITATION_TTL":           "48h",
		"TICKETFLOW_BASE_URL":                 "https://tickets.example.com/",
		"TICKETFLOW_EXPORT_MAX_ROWS":          "250",
		"TICKETFLOW_AUDIT_MAX_EVENTS":         "1234",
		"TICKETFLOW_NOTIFICATIONS_MAX":        "567",
		"TICKETFLOW_LOG_FORMAT":               "TEXT",
		"TICKETFLOW_LOG_LEVEL":                "Debug",
		"TICKETFLOW_PASSWORD_HASH_ITERATIONS": "20000",
		"TICKETFLOW_FIXTURES_DIR":             "/tmp/fx",
		"TICKETFLOW_LOAD_FIXTURES":            "false",
		"TICKETFLOW_COOKIE_SECURE":            "true",
		"TICKETFLOW_LOG_MAILS":                "1",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Addr: "127.0.0.1:9000", TokenTTL: 150 * time.Minute, ResetCodeTTL: 5 * time.Minute,
		InvitationTTL: 48 * time.Hour, BaseURL: "https://tickets.example.com", ExportMaxRows: 250, AuditMaxEvents: 1234, NotificationsMax: 567, LogFormat: "text", LogLevel: "debug",
		HashIterations: 20000, FixturesDir: "/tmp/fx", LoadFixtures: false,
		CookieSecure: true, LogMails: true,
	}
	if cfg != want {
		t.Errorf("got %+v, want %+v", cfg, want)
	}
}

func TestLoadInvalidValues(t *testing.T) {
	cases := []struct {
		key, value, contains string
	}{
		{"TICKETFLOW_TOKEN_TTL", "mucho", "TICKETFLOW_TOKEN_TTL"},
		{"TICKETFLOW_TOKEN_TTL", "0s", "positiva"},
		{"TICKETFLOW_TOKEN_TTL", "-1h", "positiva"},
		{"TICKETFLOW_RESET_CODE_TTL", "x", "TICKETFLOW_RESET_CODE_TTL"},
		{"TICKETFLOW_INVITATION_TTL", "siempre", "TICKETFLOW_INVITATION_TTL"},
		{"TICKETFLOW_INVITATION_TTL", "0s", "positiva"},
		{"TICKETFLOW_BASE_URL", "tickets.example.com", "TICKETFLOW_BASE_URL"},
		{"TICKETFLOW_BASE_URL", "ftp://tickets.example.com", "TICKETFLOW_BASE_URL"},
		{"TICKETFLOW_BASE_URL", "https://user:pw@tickets.example.com", "TICKETFLOW_BASE_URL"},
		{"TICKETFLOW_BASE_URL", "https://tickets.example.com/?x=1", "TICKETFLOW_BASE_URL"},
		{"TICKETFLOW_EXPORT_MAX_ROWS", "muchas", "entero"},
		{"TICKETFLOW_EXPORT_MAX_ROWS", "0", "entre 1 y"},
		{"TICKETFLOW_EXPORT_MAX_ROWS", "-5", "entre 1 y"},
		{"TICKETFLOW_EXPORT_MAX_ROWS", "100001", "entre 1 y"},
		{"TICKETFLOW_AUDIT_MAX_EVENTS", "muchas", "entero"},
		{"TICKETFLOW_AUDIT_MAX_EVENTS", "0", "entre 1 y"},
		{"TICKETFLOW_AUDIT_MAX_EVENTS", "1000001", "entre 1 y"},
		{"TICKETFLOW_NOTIFICATIONS_MAX", "-1", "entre 1 y"},
		{"TICKETFLOW_NOTIFICATIONS_MAX", "x", "entero"},
		{"TICKETFLOW_LOG_FORMAT", "xml", "json o text"},
		{"TICKETFLOW_LOG_LEVEL", "verbose", "debug, info, warn o error"},
		{"TICKETFLOW_PASSWORD_HASH_ITERATIONS", "abc", "entero"},
		{"TICKETFLOW_PASSWORD_HASH_ITERATIONS", "100", "mínimo"},
		{"TICKETFLOW_LOAD_FIXTURES", "quizá", "booleano"},
		{"TICKETFLOW_COOKIE_SECURE", "si", "booleano"},
		{"TICKETFLOW_LOG_MAILS", "2", "booleano"},
	}
	for _, c := range cases {
		_, err := Load(env(map[string]string{c.key: c.value}))
		if err == nil {
			t.Errorf("%s=%q: se esperaba un error", c.key, c.value)
			continue
		}
		if !strings.Contains(err.Error(), c.contains) {
			t.Errorf("%s=%q: el error %q no contiene %q", c.key, c.value, err, c.contains)
		}
	}
}
