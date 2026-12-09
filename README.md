# TicketFlow

Plataforma de gestión de incidencias de soporte técnico para varias organizaciones.
API REST JSON bajo `/api/v1` y panel web renderizado en servidor bajo `/app`.

## Estado de los módulos

| Módulo | Estado |
|---|---|
| 1. Autenticación y sesiones | Completo |
| 2. Organizaciones, usuarios y roles | Completo |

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
| Listados paginados | Tipo genérico `models.Page[T]`. |

## Arquitectura

```
cmd/ticketflow/            Punto de entrada: configuración, servidor y apagado ordenado
internal/
  config/                  Variables de entorno -> Config
  database/                Apertura de SQLite en memoria y migraciones (migrations/*.sql)
  models/                  Entidades: User, Role, Organization, Invitation, Session, PasswordReset
  repositories/            Acceso a datos con database/sql
  services/                Lógica de negocio y autorización (AuthService, OrganizationService, MembershipService)
  handlers/                API JSON (/api/v1), panel web (/app), middleware y router
  templates/               Plantillas html/template y CSS embebidos
  mailer/                  Interfaz Mailer y MemoryMailer
  security/                Hash de contraseñas, tokens y códigos
  seed/                    Carga de fixtures/*.json
  app/                     Ensamblado de todas las capas
fixtures/                  Datos de prueba en JSON
```

Dependencias entre capas: `handlers -> services -> repositories -> database`. Los servicios definen las interfaces que necesitan (`UserStore`, `MemberStore`, `OrganizationStore`, `InvitationStore`, `PasswordHasher`, `mailer.Mailer`...), y los handlers dependen de las interfaces `AuthService`, `OrganizationService` y `MembershipService`.

**Los permisos se comprueban en los servicios, no en los handlers.** Cada operación de gestión recibe el usuario que actúa (`actor`) y decide si puede hacerla, así que la API y el panel comparten las mismas reglas y los módulos siguientes no pueden saltárselas por error.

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
| `TICKETFLOW_BASE_URL` | `http://localhost:8080` | URL pública de la aplicación. Se usa para los enlaces de invitación enviados por correo. Debe ser `http(s)://host[:puerto]` sin credenciales ni query. |
| `TICKETFLOW_TOKEN_TTL` | `24h` | Vigencia del token de acceso (formato de `time.ParseDuration`). |
| `TICKETFLOW_RESET_CODE_TTL` | `15m` | Vigencia del código de recuperación. |
| `TICKETFLOW_INVITATION_TTL` | `72h` | Vigencia del enlace de invitación. |
| `TICKETFLOW_PASSWORD_HASH_ITERATIONS` | `600000` | Iteraciones de PBKDF2 (mínimo 10 000). |
| `TICKETFLOW_FIXTURES_DIR` | `fixtures` | Carpeta con los JSON de datos de prueba. |
| `TICKETFLOW_LOAD_FIXTURES` | `true` | Si es `false`, la base de datos arranca vacía. |
| `TICKETFLOW_COOKIE_SECURE` | `false` | Marca la cookie del panel como `Secure`. Actívalo detrás de HTTPS. |
| `TICKETFLOW_LOG_MAILS` | `false` | Escribe los correos (incluidos los códigos y enlaces) en el log. Solo para desarrollo. |

La base de datos vive en la memoria del proceso: al reiniciar se pierden todos los datos y se vuelven a cargar los fixtures.

### Datos de prueba (`fixtures/`)

`organizations.json` define dos organizaciones, **Acme Soporte** (id 1) y **Globex Industrial** (id 2). `users.json` crea un administrador global y tres usuarios en cada organización. El campo `organization` de cada usuario es el nombre de una organización de `organizations.json`.

| Correo | Contraseña | Rol | Organización |
|---|---|---|---|
| `admin@ticketflow.test` | `Admin-Global-2024` | `global_admin` | ninguna |
| `orgadmin@ticketflow.test` | `Org-Admin-2024` | `org_admin` | Acme Soporte |
| `agente@ticketflow.test` | `Agente-Soporte-2024` | `agent` | Acme Soporte |
| `cliente@ticketflow.test` | `Cliente-Demo-2024` | `customer` | Acme Soporte |
| `orgadmin.globex@ticketflow.test` | `Globex-Admin-2024` | `org_admin` | Globex Industrial |
| `agente.globex@ticketflow.test` | `Globex-Agente-2024` | `agent` | Globex Industrial |
| `cliente.globex@ticketflow.test` | `Globex-Cliente-2024` | `customer` | Globex Industrial |

Son datos de prueba públicos. Desactiva su carga (`TICKETFLOW_LOAD_FIXTURES=false`) en cualquier entorno expuesto.

## Roles y permisos

| Rol | Valor | Pertenece a una organización | Puede |
|---|---|---|---|
| Administrador global | `global_admin` | No | Crear, consultar y desactivar organizaciones. Gestionar los usuarios de **todas** las organizaciones. |
| Administrador de organización | `org_admin` | Sí (obligatorio) | Gestionar los usuarios de **su** organización. |
| Agente de soporte | `agent` | Sí (obligatorio) | Sin permisos de gestión. Los módulos de incidencias le darán los suyos. |
| Cliente | `customer` | Opcional | Sin permisos de gestión. Los clientes autorregistrados no tienen organización. |

La coherencia entre rol y organización se exige en el servicio y también en la base de datos (restricción `CHECK` de la tabla `users`).

Códigos de error de autorización:

- `403 forbidden`: el rol no permite la operación (agente, cliente, o administrador de organización en endpoints de organizaciones).
- `404 not_found`: el recurso no existe **o queda fuera del ámbito del usuario**. Un administrador de organización que pide otra organización, o un usuario de otra, recibe lo mismo que si no existiera, para no revelar qué hay en otras organizaciones.

## API REST

Todas las respuestas son JSON. Los errores tienen la forma:

```json
{"error": {"code": "validation_error", "message": "hay campos no válidos", "fields": {"email": "indica un correo electrónico válido"}}}
```

Los cuerpos JSON se limitan a 64 KiB y se rechazan los campos desconocidos (`400 invalid_json`). Los identificadores de ruta no numéricos devuelven `404`.

### Autenticación (módulo 1)

| Método y ruta | Auth | Éxito | Errores |
|---|---|---|---|
| `POST /api/v1/auth/register` | no | `201` + usuario | `400`, `409 email_taken`, `422 validation_error` |
| `POST /api/v1/auth/login` | no | `200` + token | `401 invalid_credentials`, `403 account_disabled` |
| `POST /api/v1/auth/logout` | Bearer | `204` | `401` |
| `GET /api/v1/auth/me` | Bearer | `200` + usuario | `401` |
| `POST /api/v1/auth/password/forgot` | no | `202` | `422 validation_error` |
| `POST /api/v1/auth/password/reset` | no | `204` | `400 invalid_reset_code`, `422 validation_error` |

```
register: {"email": "...", "name": "...", "password": "..."}
login:    {"email": "...", "password": "..."}
forgot:   {"email": "..."}
reset:    {"email": "...", "code": "ABCDE-FGHJK", "new_password": "..."}
```

El usuario devuelto tiene la forma `{"id", "email", "name", "role", "organization_id" (o null), "active", "created_at"}`.

### Organizaciones (módulo 2, solo administrador global)

| Método y ruta | Éxito | Errores |
|---|---|---|
| `POST /api/v1/organizations` `{"name": "..."}` | `201` + organización | `403`, `409 organization_exists`, `422` |
| `GET /api/v1/organizations?limit=&offset=` | `200` + página | `400 invalid_query`, `403` |
| `GET /api/v1/organizations/{orgID}` | `200` + organización | `403`, `404` |
| `POST /api/v1/organizations/{orgID}/deactivate` | `200` + organización | `403`, `404` |

La organización tiene la forma `{"id", "name", "active", "created_at"}`. El nombre es único sin distinguir mayúsculas, de 1 a 100 caracteres.

Los listados devuelven `{"items": [...], "total": n, "limit": n, "offset": n}`. `limit` vale 50 por defecto y 200 como máximo.

### Usuarios de una organización (módulo 2)

Los puede usar el administrador global (cualquier organización) y el administrador de organización (solo la suya).

| Método y ruta | Éxito | Errores |
|---|---|---|
| `GET /api/v1/organizations/{orgID}/users?limit=&offset=` | `200` + página de usuarios | `400`, `403`, `404` |
| `POST /api/v1/organizations/{orgID}/invitations` `{"email", "role"}` | `201` + invitación | `403`, `404`, `409 email_taken`, `409 organization_inactive`, `422`, `502 mail_failed` |
| `PUT /api/v1/organizations/{orgID}/users/{userID}/role` `{"role"}` | `200` + usuario | `403`, `404`, `409 self_modification`, `422` |
| `POST /api/v1/organizations/{orgID}/users/{userID}/deactivate` | `200` + usuario | `403`, `404`, `409 self_modification` |
| `POST /api/v1/organizations/{orgID}/users/{userID}/reactivate` | `200` + usuario | `403`, `404`, `409 self_modification` |
| `POST /api/v1/invitations/accept` `{"token", "name", "password"}` (sin sesión) | `201` + usuario | `400 invalid_invitation`, `409 email_taken`, `422` |

Los roles que se pueden invitar o asignar son `org_admin`, `agent` y `customer`. El administrador global no se puede asignar ni invitar.

Ejemplo de invitación y aceptación:

```sh
TOKEN=$(curl -s -X POST localhost:8080/api/v1/auth/login \
  -d '{"email":"orgadmin@ticketflow.test","password":"Org-Admin-2024"}' | jq -r .access_token)

curl -s -X POST localhost:8080/api/v1/organizations/1/invitations \
  -H "Authorization: Bearer $TOKEN" -d '{"email":"nuevo@example.com","role":"agent"}'

# El enlace llega por correo: <BASE_URL>/app/invitations/accept?token=<TOKEN_DE_LA_INVITACION>
curl -s -X POST localhost:8080/api/v1/invitations/accept \
  -d '{"token":"<TOKEN_DE_LA_INVITACION>","name":"Nora Nueva","password":"una-clave-larga"}'
```

## Panel web

| Ruta | Quién | Descripción |
|---|---|---|
| `GET /app` | sesión | Datos de la cuenta. Redirige a `/app/login` sin sesión. |
| `GET, POST /app/register`, `/app/login`, `/app/forgot-password`, `/app/reset-password` | público | Registro, inicio de sesión y recuperación (módulo 1). |
| `POST /app/logout` | sesión | Cierre de sesión. |
| `GET /app/users` | administradores | Lleva al administrador de organización a la lista de su organización y al global a la lista de organizaciones. |
| `GET /app/organizations/{orgID}/users` | administradores | **Lista de usuarios** con cambio de rol, desactivar y reactivar. |
| `GET, POST /app/organizations/{orgID}/invite` | administradores | **Formulario de invitación** (correo y rol). |
| `POST /app/organizations/{orgID}/users/{userID}/role`, `/deactivate`, `/reactivate` | administradores | Acciones de la lista de usuarios. |
| `GET, POST /app/organizations` | administrador global | Lista de organizaciones y alta de una nueva. |
| `POST /app/organizations/{orgID}/deactivate` | administrador global | Desactiva la organización. |
| `GET, POST /app/invitations/accept?token=...` | público | Página a la que lleva el enlace del correo: muestra la organización y el rol y pide nombre y contraseña. |

El panel usa una cookie `ticketflow_session` (`HttpOnly`, `SameSite=Lax`, `Path=/app`) con el mismo token de acceso. La API solo acepta el token en la cabecera `Authorization` e ignora la cookie. Las acciones del panel redirigen a la lista con un aviso (`?notice=...`, `?error=...`); solo se aceptan claves de una lista fija, de modo que la URL no puede inyectar texto en la página.

## Decisiones de diseño y seguridad

### Autenticación y recuperación (módulo 1)

- **Tokens.** 256 bits aleatorios (`crypto/rand`) en base64url. En la base de datos solo se guarda su SHA-256. Caducan a los `TICKETFLOW_TOKEN_TTL` y el cierre de sesión los borra.
- **Registro.** Crea siempre un usuario `customer` sin organización. El cuerpo no admite un campo de rol.
- **Contraseñas.** PBKDF2-HMAC-SHA256 con sal aleatoria de 16 bytes y formato `pbkdf2-sha256$iteraciones$sal$hash`. Comparación en tiempo constante.
- **Inicio de sesión.** Un correo desconocido y una contraseña incorrecta devuelven la misma respuesta, y se verifica un hash de referencia para que el tiempo no delate si la cuenta existe.
- **Recuperación de contraseña.** Código de 10 símbolos (50 bits, `XXXXX-XXXXX`) guardado como hash, con caducidad y máximo de 5 intentos contados con un `UPDATE` atómico. Un código nuevo invalida los anteriores. El cambio de contraseña consume el código, guarda el hash nuevo y revoca todas las sesiones en una transacción. `forgot` responde igual exista o no la cuenta.
- **CSRF.** Las rutas `POST` de `/app` pasan por `http.CrossOriginProtection`. La API no usa cookies.
- **Cabeceras y logs.** Cabeceras de seguridad y CSP en todas las respuestas, `Cache-Control: no-store` en las dinámicas. Los logs registran método, ruta, estado y duración, sin query, cabeceras ni cuerpos.

### Organizaciones, usuarios e invitaciones (módulo 2)

- **Cuenta desactivada.** No puede iniciar sesión (`403 account_disabled`) y sus tokens dejan de valer en la misma petición. Desactivar borra sus sesiones en una transacción, y además la consulta de sesión descarta cuentas desactivadas (defensa doble). Reactivar no devuelve los tokens antiguos: hay que iniciar sesión de nuevo.
- **Qué revela el login.** `account_disabled` solo se devuelve **después** de verificar la contraseña. Con una contraseña incorrecta la respuesta es la de siempre (`invalid_credentials`), así que nadie puede averiguar el estado de una cuenta ajena.
- **Organización desactivada.** Sus usuarios no pueden iniciar sesión y se revocan sus sesiones. Sus invitaciones pendientes dejan de valer y no se puede invitar a nadie nuevo. El administrador global sigue pudiendo consultarla.
- **Rol y permisos en vigor.** El rol se lee de la base de datos en cada petición, no del token. Un ascenso o un descenso se aplican en la petición siguiente sin volver a iniciar sesión.
- **Nadie modifica su propia cuenta.** Cambiar el propio rol o desactivarse devuelve `409 self_modification`. Evita que un administrador se quite el acceso por error.
- **Invitaciones.** El token del enlace tiene 256 bits y solo se guarda su hash. La respuesta de la API **no** incluye el token: solo llega por correo. Caduca a los `TICKETFLOW_INVITATION_TTL`. Una invitación nueva al mismo correo y organización anula las pendientes anteriores. Aceptarla crea la cuenta y consume el enlace en una sola transacción, de modo que con peticiones simultáneas solo una tiene éxito. Si falla la validación de los datos (o el correo ya tiene cuenta) el enlace no se consume.
- **El token va en la URL del enlace.** Es inevitable para un enlace de correo. Se reduce el riesgo así: la página de aceptación se sirve con `Referrer-Policy: no-referrer`, los logs no registran la query, y la API recibe el token en el cuerpo y no en la ruta.
- **Autorización por alcance.** `authorizeOrgManager` es el único punto donde se decide quién gestiona una organización. Además, el usuario objetivo debe pertenecer a la organización de la ruta; si no, se trata como inexistente.
- **Fallo de envío al invitar.** Se responde `502 mail_failed` (a diferencia de la recuperación de contraseña, aquí quien invita es un administrador autenticado y no hay nada que ocultar). La invitación queda guardada; volver a invitar la reemplaza.
- **Esquema.** `002_organizations.sql` añade `organization_id` y `active` a `users`, y las tablas `organizations` e `invitations`. El nombre de la organización usa `COLLATE NOCASE`.

## Limitaciones conocidas

- Solo se puede invitar a correos **sin cuenta**. Un cliente que se autorregistró no puede ser invitado después a una organización (responde `409 email_taken`); hacerlo exigiría confirmar su identidad al unir la cuenta existente.
- Las organizaciones se pueden desactivar pero no reactivar, tal y como se pidió. Sus usuarios quedan bloqueados mientras tanto.
- No se puede eliminar a un usuario ni cambiar su correo. No hay listado ni revocación de invitaciones pendientes: para anular un enlace se invita de nuevo al mismo correo.
- No se impide dejar una organización sin administradores (por ejemplo, si el único `org_admin` es degradado por el administrador global). Lo puede corregir el administrador global.
- El registro responde `409` cuando el correo ya existe, y la invitación hace lo mismo, por lo que ambos permiten saber qué correos tienen cuenta. En la invitación solo lo ve un administrador autenticado.
- No hay límite de peticiones por IP en el inicio de sesión. Solo se limitan los intentos del código de recuperación.
- Un `404` o un `405` de una ruta inexistente de la API devuelve el texto plano de `net/http`, no JSON.
- El binario usa `MemoryMailer`: no sale ningún correo real. Para probar a mano las invitaciones y la recuperación, arranca con `TICKETFLOW_LOG_MAILS=true` y copia el enlace o el código del log.

## Pruebas

`go test ./...` ejecuta pruebas de todas las capas con bases de datos en memoria independientes:

- `security`, `config`, `mailer`, `database`, `models`: unitarias.
- `repositories`: contra SQLite real (unicidad, expiración, cascadas, restricciones de rol y organización, paginación, atomicidad de los cambios de contraseña y de la aceptación de invitaciones).
- `services`: matrices de permisos por rol y organización, flujos completos de invitación, cambio de rol y desactivación con un reloj simulado para comprobar la caducidad, y uso concurrente de códigos e invitaciones.
- `handlers` y `templates`: traducción de errores a HTTP, rutas protegidas, parámetros de paginación, escape de HTML y navegación según el rol.
- `app`: pruebas de extremo a extremo con un servidor HTTP real, los fixtures reales y el correo en memoria, tanto para la API como para el panel web (con cookies y peticiones entre orígenes).
