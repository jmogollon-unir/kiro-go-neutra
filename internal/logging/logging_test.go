package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]slog.Level{
		"": slog.LevelInfo, "info": slog.LevelInfo, "INFO": slog.LevelInfo, " debug ": slog.LevelDebug,
		"warn": slog.LevelWarn, "warning": slog.LevelWarn, "Error": slog.LevelError,
	} {
		if got, err := ParseLevel(in); err != nil || got != want {
			t.Errorf("ParseLevel(%q) = (%v, %v)", in, got, err)
		}
	}
	for _, in := range []string{"verbose", "trace", "1", "info,debug"} {
		if _, err := ParseLevel(in); err == nil {
			t.Errorf("ParseLevel(%q) debe fallar", in)
		}
	}
}

func TestJSONLoggerWritesOneObjectPerLine(t *testing.T) {
	var buf bytes.Buffer
	log, err := New(&buf, "json", slog.LevelInfo)
	if err != nil {
		t.Fatal(err)
	}
	log.Info("petición", "method", "GET", "status", 200, "duration_ms", 1.5)
	log.Error("fallo", "error", "algo \"raro\"\ncon salto de línea")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("debe haber una línea por registro (los saltos de línea del texto se escapan): %q", buf.String())
	}
	var first, second map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("la línea no es JSON: %v: %s", err, lines[0])
	}
	if first["msg"] != "petición" || first["level"] != "INFO" || first["method"] != "GET" || first["status"] != float64(200) || first["time"] == nil {
		t.Errorf("campos: %v", first)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil || second["level"] != "ERROR" || second["error"] != "algo \"raro\"\ncon salto de línea" {
		t.Errorf("segunda línea: (%v, %v)", second, err)
	}
}

func TestDefaultFormatIsJSONAndTextIsAvailable(t *testing.T) {
	for _, f := range []string{"", "json", "JSON", " json "} {
		var buf bytes.Buffer
		log, err := New(&buf, f, slog.LevelInfo)
		if err != nil {
			t.Fatalf("formato %q: %v", f, err)
		}
		log.Info("hola")
		if !strings.HasPrefix(buf.String(), "{") {
			t.Errorf("formato %q: se esperaba JSON, got %q", f, buf.String())
		}
	}
	var buf bytes.Buffer
	log, err := New(&buf, "text", slog.LevelInfo)
	if err != nil {
		t.Fatal(err)
	}
	log.Info("hola", "clave", "valor")
	if !strings.Contains(buf.String(), "msg=hola") || !strings.Contains(buf.String(), "clave=valor") || strings.HasPrefix(buf.String(), "{") {
		t.Errorf("formato texto: %q", buf.String())
	}
	if _, err := New(&buf, "xml", slog.LevelInfo); err == nil {
		t.Error("un formato desconocido debe fallar")
	}
}

func TestLevelFiltersRecords(t *testing.T) {
	var buf bytes.Buffer
	log, _ := New(&buf, "json", slog.LevelWarn)
	log.Debug("d")
	log.Info("i")
	log.Warn("w")
	log.Error("e")
	out := buf.String()
	if strings.Contains(out, `"msg":"d"`) || strings.Contains(out, `"msg":"i"`) || !strings.Contains(out, `"msg":"w"`) || !strings.Contains(out, `"msg":"e"`) {
		t.Errorf("con nivel warn solo salen warn y error: %s", out)
	}
}
