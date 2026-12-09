package handlers

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"ticketflow/internal/reqctx"
)

// statusRecorder guarda el código de estado para el log de peticiones.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap permite a http.ResponseController acceder al ResponseWriter original.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// withRecover convierte un pánico en una respuesta 500 y lo registra.
func withRecover(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				log.Error("pánico en el handler", append([]any{"panic", v, "method", r.Method, "path", r.URL.Path}, reqctx.Attrs(r.Context())...)...)
				http.Error(w, "error interno del servidor", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// withSecurityHeaders añade las cabeceras de seguridad. Las respuestas dinámicas
// no se almacenan en caché porque contienen datos de sesión.
func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; form-action 'self'")
		if !strings.HasPrefix(r.URL.Path, "/app/static/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// withRequestInfo crea los datos de la petición (identificador e IP), los guarda
// en el contexto y devuelve el identificador en la cabecera X-Request-ID.
func withRequestInfo(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := reqctx.FromRequest(r)
		w.Header().Set("X-Request-ID", info.ID)
		next.ServeHTTP(w, r.WithContext(reqctx.With(r.Context(), info)))
	})
}

// withLogging escribe una línea de log estructurada por petición: método, ruta,
// estado, duración, identificador de la petición, IP y usuario (si se
// identificó). Los errores de cliente salen como aviso y los del servidor como
// error. No registra la query, las cabeceras ni el cuerpo, para no filtrar datos sensibles.
func withLogging(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		level := slog.LevelInfo
		switch {
		case rec.status >= 500:
			level = slog.LevelError
		case rec.status >= 400:
			level = slog.LevelWarn
		}
		attrs := []slog.Attr{
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", rec.status),
			slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
		}
		if info := reqctx.From(r.Context()); info != nil {
			attrs = append(attrs, slog.String("request_id", info.ID), slog.String("remote_ip", info.IP))
			if info.UserID != 0 {
				attrs = append(attrs, slog.Int64("user_id", info.UserID))
			}
		}
		log.LogAttrs(r.Context(), level, "petición", attrs...)
	})
}
