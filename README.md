# TicketFlow

Plataforma de gestión de incidencias de soporte técnico para varias organizaciones.
API REST JSON bajo `/api/v1` y panel web renderizado en servidor bajo `/app`.

## Estado de los módulos

| Módulo | Estado |
|---|---|
| 1. Autenticación y sesiones | Completo |

## Pila tecnológica y dependencias

- Go 1.27.5, `net/http` con el enrutado de Go 1.22+ (`"POST /ruta/{id}"`), `html/template`, `database/sql`, `log/slog` y `testing`.
- Base de datos SQLite **en memoria**, creada al arrancar y cargada desde `fixtures/*.json`. No se usa ningún servicio externo.

**Única dependencia directa: `modernc.org/sqlite`.** Es el driver de `database/sql` para SQLite en Go puro, por lo que no necesita CGO. La biblioteca estándar no incluye ningún driver. Las demás entradas de `go.mod` (`modernc.org/libc`, `golang.org/x/sys`, etc.) son dependencias indirectas del propio driver.

Decisiones para no añadir más dependencias:

| Necesidad | Solución con la biblioteca estándar |
|---|---|
| Hash de contraseñas | `crypto/pbkdf2` (Go 1.24+), PBKDF2-HMAC-SHA256, 600 000 iteraciones por defecto (recomendación de OWASP). Evita `golang.org/x/crypto/bcrypt`. |
| Protección CSRF del panel | `http.CrossOriginProtection` (Go 1.25+), más cookie `SameSite=Lax`. |
| Enrutado | `http.ServeMux` con métodos y comodines. |
| Logging | `log/slog`. |

## Arquitectura

```
cmd/ticketflow/            Punto de entrada: configuración, servidor y apagado ordenado
internal/
  config/                  Variables de entorno -> Config
  database/                Apertura de SQLite en memoria y migraciones (migrations/*.sql)
  models/                  Entidades: User, Role, Session, PasswordReset
  repositories/            Acceso a datos con database/sql
  services/                Lógica de negocio (AuthService)
  handlers/                API JSON (/api/v1), panel web (/app), middleware y router
  templates/               Plantillas html/template y CSS embebidos
  mailer/                  Interfaz Mailer y MemoryMailer
  security/                Hash de contraseñas, tokens y códigos
  seed/                    Carga de fixtures/*.json
  app/                     Ensamblado de todas las capas
fixtures/                  Datos de prueba en JSON
```

Dependencias entre capas: `handlers -> services -> repositories -> database`. Los servicios definen las interfaces que necesitan (`UserStore`, `SessionStore`, `ResetStore`, `PasswordHasher`, `mailer.Mailer`), y los handlers dependen de la interfaz `AuthService`.

## Ejecución

```sh
go run ./cmd/ticketflow            # escucha en :8080
go test ./...                      # todas las pruebas
go test -race ./...                # con el detector de carreras
```

### Variables de entorno

| Variable | Defecto | Descripción |
|---|---|---|
| `TICKETFLOW_ADDR` | `:8080` | Dirección de escucha. |
| `TICKETFLOW_TOKEN_TTL` | `24h` | Vigencia del token de acceso (formato de `time.ParseDuration`). |
| `TICKETFLOW_RESET_CODE_TTL` | `15m` | Vigencia del código de recuperación. |
| `TICKETFLOW_PASSWORD_HASH_ITERATIONS` | `600000` | Iteraciones de PBKDF2 (mínimo 10 000). |
| `TICKETFLOW_FIXTURES_DIR` | `fixtures` | Carpeta con los JSON de datos de prueba. |
| `TICKETFLOW_LOAD_FIXTURES` | `true` | Si es `false`, la base de datos arranca vacía. |
| `TICKETFLOW_COOKIE_SECURE` | `false` | Marca la cookie del panel como `Secure`. Actívalo detrás de HTTPS. |
| `TICKETFLOW_LOG_MAILS` | `false` | Escribe los correos (incluido el código de recuperación) en el log. Solo para desarrollo. |

La base de datos vive en la memoria del proceso: al reiniciar se pierden todos los datos y se vuelven a cargar los fixtures.

### Usuarios de prueba (`fixtures/users.json`)

| Correo | Contraseña | Rol |
|---|---|---|
| `admin@ticketflow.test` | `Admin-Global-2024` | `global_admin` |
| `orgadmin@ticketflow.test` | `Org-Admin-2024` | `org_admin` |
| `agente@ticketflow.test` | `Agente-Soporte-2024` | `agent` |
| `cliente@ticketflow.test` | `Cliente-Demo-2024` | `customer` |

Son datos de prueba públicos. Desactiva su carga (`TICKETFLOW_LOAD_FIXTURES=false`) en cualquier entorno expuesto.

## Módulo 1: autenticación y sesiones

### API REST

Todas las respuestas son JSON. Los errores tienen la forma:

```json
{"error": {"code": "validation_error", "message": "hay campos no válidos", "fields": {"email": "indica un correo electrónico válido"}}}
```

| Método y ruta | Auth | Éxito | Errores |
|---|---|---|---|
| `POST /api/v1/auth/register` | no | `201` + usuario | `400` JSON inválido o campo desconocido, `409 email_taken`, `422 validation_error` |
| `POST /api/v1/auth/login` | no | `200` + token | `401 invalid_credentials` |
| `POST /api/v1/auth/logout` | Bearer | `204` | `401` |
| `GET /api/v1/auth/me` | Bearer | `200` + usuario | `401` |
| `POST /api/v1/auth/password/forgot` | no | `202` | `422 validation_error` |
| `POST /api/v1/auth/password/reset` | no | `204` | `400 invalid_reset_code`, `422 validation_error` |

Cuerpos de petición:

```
register: {"email": "...", "name": "...", "password": "..."}
login:    {"email": "...", "password": "..."}
forgot:   {"email": "..."}
reset:    {"email": "...", "code": "ABCDE-FGHJK", "new_password": "..."}
```

Ejemplo:

```sh
curl -s -X POST localhost:8080/api/v1/auth/login \
  -d '{"email":"cliente@ticketflow.test","password":"Cliente-Demo-2024"}'
# {"access_token":"...","token_type":"Bearer","expires_at":"2025-...Z","user":{...}}

curl -s localhost:8080/api/v1/auth/me -H "Authorization: Bearer <access_token>"
```

Reglas de validación: correo con formato `usuario@dominio.tld` (máximo 254 caracteres, se guarda en minúsculas); nombre de 1 a 100 caracteres sin saltos de línea; contraseña de 8 a 128 caracteres. Los cuerpos JSON se limitan a 64 KiB y se rechazan los campos desconocidos.

### Panel web

| Ruta | Descripción |
|---|---|
| `GET /app` | Datos de la cuenta. Redirige a `/app/login` sin sesión. |
| `GET, POST /app/register` | Registro (con confirmación de contraseña). |
| `GET, POST /app/login` | Inicio de sesión. |
| `POST /app/logout` | Cierre de sesión. |
| `GET, POST /app/forgot-password` | Solicitud del código de recuperación. |
| `GET, POST /app/reset-password` | Cambio de contraseña con el código. |

El panel usa una cookie `ticketflow_session` (`HttpOnly`, `SameSite=Lax`, `Path=/app`) que contiene el mismo token de acceso. La API solo acepta el token en la cabecera `Authorization` e ignora la cookie.

### Decisiones de diseño y seguridad

- **Tokens.** Son 256 bits aleatorios (`crypto/rand`), codificados en base64url. En la base de datos solo se guarda su SHA-256, así que un volcado de la tabla `sessions` no permite usarlos. Cada token caduca a los `TICKETFLOW_TOKEN_TTL`, y el cierre de sesión lo borra. Al iniciar sesión se eliminan las sesiones caducadas.
- **Registro.** Siempre crea un usuario con rol `customer`. El cuerpo no admite un campo de rol. Los otros roles se crean desde los fixtures (y en módulos posteriores desde la administración).
- **Contraseñas.** PBKDF2-HMAC-SHA256 con sal aleatoria de 16 bytes. El formato guardado es `pbkdf2-sha256$iteraciones$sal$hash`, de modo que cambiar las iteraciones no invalida hashes antiguos. Se comparan en tiempo constante.
- **Inicio de sesión.** Un correo desconocido y una contraseña incorrecta devuelven la misma respuesta. Cuando el correo no existe se verifica igualmente un hash de referencia, para que el tiempo de respuesta no delate si la cuenta existe.
- **Recuperación de contraseña.**
  - El código tiene 10 símbolos de un alfabeto de 32 (50 bits), con formato `XXXXX-XXXXX`. Se acepta en minúsculas, con espacios o sin guion.
  - Se guarda solo su hash. Caduca a los `TICKETFLOW_RESET_CODE_TTL` y tiene un máximo de 5 intentos.
  - Cada intento se cuenta con un `UPDATE` atómico, también el correcto, así que peticiones simultáneas no superan el límite.
  - Un código nuevo invalida los anteriores del usuario.
  - El código se consume con una transacción que marca el código como usado, cambia la contraseña y borra todas las sesiones del usuario. Si dos peticiones usan el mismo código a la vez, solo una tiene éxito.
  - `forgot` responde igual exista o no la cuenta, y un fallo de envío de correo solo se registra en el log.
- **Correo.** La interfaz `mailer.Mailer` tiene una implementación `MemoryMailer`, que guarda los mensajes en memoria (`Sent()`, `SentTo(dirección)`), y la usan las pruebas para leer el código. El binario también usa `MemoryMailer`, por lo que no sale ningún correo real. Para probar a mano la recuperación, arranca con `TICKETFLOW_LOG_MAILS=true` y lee el código en el log.
- **CSRF.** Las rutas `POST` de `/app` pasan por `http.CrossOriginProtection`, que rechaza con `403` las peticiones de navegador entre orígenes. La API no usa cookies, así que no la necesita.
- **Cabeceras.** Todas las respuestas llevan `X-Content-Type-Options`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer` y una CSP restrictiva. Las respuestas dinámicas llevan `Cache-Control: no-store`.
- **Logs.** Se registran método, ruta, estado y duración. No se registran query string, cabeceras ni cuerpos. Los errores internos nunca se devuelven al cliente.
- **SQLite en memoria.** Cada conexión a `:memory:` tiene su propia base, así que el pool se limita a una conexión. Las claves foráneas se activan en el DSN.

### Limitaciones conocidas

- El registro responde `409` cuando el correo ya existe, por lo que permite saber qué correos tienen cuenta. Es el comportamiento habitual en las API de registro, y evitarlo exigiría confirmar el correo.
- No hay límite de peticiones por IP en el inicio de sesión. Solo se limitan los intentos del código de recuperación.
- Un `404` o un `405` de una ruta inexistente de la API devuelve el texto plano de `net/http`, no JSON.

## Pruebas

`go test ./...` ejecuta pruebas de todas las capas con bases de datos en memoria independientes:

- `security`, `config`, `mailer`, `database`, `models`: unitarias.
- `repositories`: contra SQLite real (unicidad, expiración, cascadas, atomicidad del cambio de contraseña, límite de intentos).
- `services`: flujos completos con un reloj simulado para comprobar la expiración de tokens y códigos, el uso único, el bloqueo por intentos y el uso concurrente del mismo código.
- `handlers` y `templates`: mapeo de errores, cabeceras, límites del cuerpo, escape de HTML.
- `app`: pruebas de extremo a extremo con un servidor HTTP real, los fixtures reales y el correo en memoria, tanto para la API como para el panel web (con cookies).
