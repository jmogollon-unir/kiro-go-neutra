# TicketFlow

Plataforma de gestión de incidencias de soporte técnico para varias organizaciones.
API REST JSON bajo `/api/v1` y panel web renderizado en servidor bajo `/app`.

## Estado de los módulos

| Módulo | Estado |
|---|---|
| 1. Autenticación y sesiones | Completo |
| 2. Organizaciones, usuarios y roles | Completo |
| 3. Gestión de tickets | Completo |
| 4. Reportes y exportación | Completo |

## Pila tecnológica y dependencias

- Go 1.27.5, `net/http` con el enrutado de Go 1.22+ (`"POST /ruta/{id}"`), `html/template`, `database/sql`, `log/slog` y `testing`.
- Base de datos SQLite **en memoria**, creada al arrancar y cargada desde `fixtures/*.json`. No se usa ningún servicio externo.

**Dependencias directas (2):**

| Dependencia | Para qué | Por qué esta |
|---|---|---|
| `modernc.org/sqlite` | Driver de `database/sql` para SQLite. | Es Go puro, sin CGO. La biblioteca estándar no incluye ningún driver. |
| `github.com/go-pdf/fpdf` | Generar los PDF de las exportaciones. | Go puro, sin CGO ni binarios externos, licencia MIT, y es la continuación mantenida de `gofpdf` (archivado). Genera PDF con las fuentes estándar, sin servicios externos. Se descartaron `unidoc` (licencia comercial/AGPL) y las soluciones que lanzan un navegador o `wkhtmltopdf`, que exigen un binario externo. |

Las demás entradas de `go.mod` (`modernc.org/libc`, `golang.org/x/sys`, etc.) son dependencias indirectas del driver SQLite. `fpdf` no añade ninguna.

Decisiones para no añadir más dependencias:

| Necesidad | Solución con la biblioteca estándar |
|---|---|
| Hash de contraseñas | `crypto/pbkdf2` (Go 1.24+), PBKDF2-HMAC-SHA256, 600 000 iteraciones por defecto (recomendación de OWASP). Evita `golang.org/x/crypto/bcrypt`. |
| Protección CSRF del panel | `http.CrossOriginProtection` (Go 1.25+), más cookie `SameSite=Lax`. |
| Enrutado | `http.ServeMux` con métodos y comodines. |
| Logging | `log/slog`. |
| Listados paginados | Tipo genérico `models.Page[T]`. |
| Búsqueda de texto | `LIKE` parametrizado sobre una columna en minúsculas (sin FTS ni dependencias). |
| CSV | `encoding/csv`. |
| ZIP | `archive/zip`. |

## Arquitectura

```
cmd/ticketflow/            Punto de entrada: configuración, servidor y apagado ordenado
internal/
  config/                  Variables de entorno -> Config
  database/                Apertura de SQLite en memoria y migraciones (migrations/*.sql)
  models/                  Entidades: User, Role, Organization, Invitation, Ticket, Session, PasswordReset
  repositories/            Acceso a datos con database/sql
  services/                Lógica de negocio y autorización (AuthService, OrganizationService, MembershipService, TicketService, ReportService)
  handlers/                API JSON (/api/v1), panel web (/app), middleware y router
  templates/               Plantillas html/template y CSS embebidos
  mailer/                  Interfaz Mailer y MemoryMailer
  security/                Hash de contraseñas, tokens y códigos
  export/                  Generación de CSV, PDF y ZIP, y validación del nombre de archivo
  seed/                    Carga de fixtures/*.json
  testutil/                Utilidades solo para pruebas (extracción de texto de PDF)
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
| `TICKETFLOW_EXPORT_MAX_ROWS` | `5000` | Máximo de tickets por exportación (de 1 a 100 000). Una exportación se genera en memoria. |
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

`tickets.json` define 12 tickets (8 de Acme y 4 de Globex) con distintos estados, prioridades, categorías, etiquetas, agentes y fechas de creación, para probar filtros y orden. Cada ticket indica la organización por nombre y el creador y el agente por correo. Los acentos y las mayúsculas están ahí a propósito (por ejemplo «Óscar Núñez» o «facturación»).

Son datos de prueba públicos. Desactiva su carga (`TICKETFLOW_LOAD_FIXTURES=false`) en cualquier entorno expuesto.

## Roles y permisos

| Rol | Valor | Pertenece a una organización | Puede |
|---|---|---|---|
| Administrador global | `global_admin` | No | Crear, consultar y desactivar organizaciones. Gestionar los usuarios de **todas** las organizaciones. |
| Administrador de organización | `org_admin` | Sí (obligatorio) | Gestionar los usuarios de **su** organización. |
| Agente de soporte | `agent` | Sí (obligatorio) | Sin gestión de usuarios. Ve y gestiona todos los tickets de su organización, salvo eliminarlos. |
| Cliente | `customer` | Opcional | Sin gestión de usuarios. Ve solo los tickets que creó. Los clientes autorregistrados no tienen organización y no pueden crear tickets. |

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

## Tickets (módulo 3)

Cada ticket pertenece a una organización y tiene `title`, `description`, `priority` (`low`, `medium`, `high`, `urgent`), `status` (`open`, `in_progress`, `on_hold`, `resolved`, `closed`), `category`, `tags`, creador, agente asignado y fechas de creación y actualización.

```json
{"id": 4, "organization_id": 1, "organization_name": "Acme Soporte", "title": "...", "description": "...",
 "priority": "urgent", "status": "in_progress", "category": "software", "tags": ["facturación", "producción"],
 "creator_id": 4, "creator_name": "Carlos Cliente", "assignee_id": 2, "assignee_name": "Oscar ...",
 "created_at": "2025-02-01T14:45:00Z", "updated_at": "2025-02-01T14:45:00Z"}
```

### Endpoints

| Método y ruta | Éxito | Errores |
|---|---|---|
| `POST /api/v1/tickets` | `201` + ticket | `403 organization_required`, `404`, `409 organization_inactive`, `422` |
| `GET /api/v1/tickets` | `200` + página | `400 invalid_query`, `404` |
| `GET /api/v1/tickets/stats` | `200` + recuento por estado | `400 invalid_query`, `404` |
| `GET /api/v1/tickets/{id}` | `200` + ticket | `404` |
| `PATCH /api/v1/tickets/{id}` | `200` + ticket | `403`, `404`, `422` |
| `PUT /api/v1/tickets/{id}/status` `{"status"}` | `200` + ticket | `403`, `404`, `422` |
| `PUT /api/v1/tickets/{id}/assignee` `{"assignee_id"}` | `200` + ticket | `403`, `404`, `422` |
| `DELETE /api/v1/tickets/{id}/assignee` | `200` + ticket | `403`, `404` |
| `DELETE /api/v1/tickets/{id}` | `204` | `403`, `404` |

**Crear.** Cuerpo `{"title", "description", "priority"?, "category"?, "tags"?, "organization_id"?}`. La prioridad por defecto es `medium` y la categoría `general`. El ticket nace `open`, sin agente y con el usuario como creador. `organization_id` es obligatorio solo para el administrador global; los demás crean siempre en su organización (indicar otra devuelve `404`). Estado, creador, agente y fechas no se pueden enviar (`400`).

**Actualizar.** `PATCH` es parcial: solo cambian los campos presentes (`title`, `description`, `priority`, `category`, `tags`). Una lista `tags` vacía borra las etiquetas. Hace falta al menos un campo. El cambio es todo o nada.

**Asignar.** El agente debe ser un agente o administrador de organización, activo y de la **organización del ticket**. Para quitarlo se usa `DELETE`, no `{"assignee_id": null}`, de modo que un cuerpo incompleto no desasigna por accidente.

### Listado: búsqueda, filtros, orden y paginación

Todos los parámetros son opcionales y se combinan con AND. Se rechazan (`400 invalid_query`, con el parámetro en `error.fields`) los parámetros desconocidos, los valores mal formados y los parámetros repetidos que no admiten repetirse.

| Parámetro | Descripción |
|---|---|
| `q` | Texto libre. Cada palabra debe aparecer en el título o la descripción, sin distinguir mayúsculas (también con letras no ASCII: `ÓSCAR` encuentra «Óscar»). Los acentos sí cuentan. Máximo 10 palabras. |
| `status`, `priority` | Uno o varios valores, repitiendo el parámetro o separados por comas. El ticket debe tener alguno de ellos. |
| `category` | Categoría exacta, sin distinguir mayúsculas. |
| `tag` | Una o varias etiquetas (repetido o separado por comas). El ticket debe tenerlas **todas**. Se normalizan a minúsculas. |
| `assignee_id` | Identificador del agente, o `none` para los tickets sin asignar. |
| `created_from`, `created_to`, `updated_from`, `updated_to` | Rango de fechas **inclusivo**. Admiten `AAAA-MM-DD` (los límites `*_to` incluyen todo el día, en UTC) o un instante RFC 3339. |
| `organization_id` | Solo el administrador global puede elegir; el resto solo puede indicar la suya (otra devuelve `404`). |
| `sort` | Campo de ordenación: `id`, `title`, `description`, `priority`, `status`, `category`, `organization_id`, `creator_id`, `assignee_id`, `created_at` o `updated_at`. Por defecto `created_at`. |
| `dir` | `asc` o `desc`. Por defecto `desc` si no se indica `sort` y `asc` si se indica. |
| `limit`, `offset` | Paginación. `limit` vale 50 por defecto y 200 como máximo. |

La prioridad y el estado se ordenan por gravedad y por flujo de trabajo, no alfabéticamente (`low < medium < high < urgent`; `open < in_progress < on_hold < resolved < closed`). El orden es estable: los empates se resuelven por `id` en el mismo sentido, así que las páginas no repiten ni saltan tickets.

La respuesta es `{"items": [...], "total": n, "limit": n, "offset": n}`; `total` cuenta los tickets que cumplen los filtros, no solo los de la página.

```sh
curl -s "localhost:8080/api/v1/tickets?q=vpn&status=open,in_progress&priority=high,urgent&created_from=2025-01-01&sort=priority&dir=desc&limit=20" \
  -H "Authorization: Bearer $TOKEN"
```

### Recuento por estado

`GET /api/v1/tickets/stats` devuelve `{"total": n, "by_status": {"open": n, "in_progress": n, "on_hold": n, "resolved": n, "closed": n}}`, con los cinco estados aunque valgan 0. Respeta el ámbito del usuario y acepta los mismos filtros que el listado, salvo `status`, `sort`, `dir`, `limit` y `offset`, que ignora. Así se puede pedir, por ejemplo, el recuento de los tickets urgentes o de un agente.

### Quién puede hacer qué

| Operación | Administrador global | Administrador de organización | Agente | Cliente |
|---|---|---|---|---|
| Ver y listar | Todos | Los de su organización | Los de su organización | **Solo los que creó** |
| Crear | En la organización que elija | En la suya | En la suya | En la suya (si tiene) |
| Editar título, descripción, prioridad, categoría y etiquetas | Sí | Sí | Sí | Solo los suyos |
| Cambiar estado | A cualquiera | A cualquiera | A cualquiera | Solo `open` y `closed`, en los suyos |
| Asignar y quitar agente | Sí | Sí | Sí | No (`403`) |
| Eliminar | Sí | Sí | No (`403`) | No (`403`) |

Un ticket que existe pero queda fuera del ámbito del usuario devuelve `404`, igual que uno inexistente. El `403` se reserva para quien ve el ticket pero no puede hacer esa operación.

## Exportación e informes (módulo 4)

Todo lo que se exporta respeta la visibilidad de cada rol: un usuario obtiene en sus archivos lo mismo que ve en el listado y nada más (ver la tabla de «Quién puede hacer qué» de los tickets). Los clientes exportan solo los tickets que crearon; el personal, los de su organización; el administrador global, todos.

### Endpoints

| Método y ruta | Descripción |
|---|---|
| `GET /api/v1/tickets/export` | Exporta los tickets que cumplan la búsqueda. |
| `GET /api/v1/reports/monthly` | Informe mensual en JSON. |
| `GET /api/v1/reports/monthly/export` | Exporta el informe mensual. |

Las tres rutas requieren un token Bearer. Las exportaciones responden con un archivo adjunto (`Content-Disposition: attachment`); si algo falla, responden con un error JSON normal y nunca con un archivo.

**Parámetros de las exportaciones.** Los de búsqueda de `GET /api/v1/tickets` (con las mismas reglas: `q`, `status`, `priority`, `category`, `tag`, `assignee_id`, fechas, `organization_id`, `sort` y `dir`) más:

| Parámetro | Descripción |
|---|---|
| `format` | `csv` (por defecto), `pdf` o `zip`. |
| `filename` | Nombre del archivo de salida, **sin extensión** (la pone el servidor). Por defecto `tickets-AAAA-MM-DD` o `informe-mensual-AAAA-MM`. |

`limit` y `offset` se **rechazan** (`400`) en las exportaciones: se exportan todos los tickets que cumplan la búsqueda, ordenados como en el listado. Cualquier parámetro desconocido o mal formado devuelve `400 invalid_query` con el parámetro en `error.fields`, igual que el listado.

```sh
# Los tickets urgentes o altos de este año, en CSV, con un nombre elegido
curl -s -OJ "localhost:8080/api/v1/tickets/export?priority=urgent,high&created_from=2025-01-01&filename=urgentes-2025" \
  -H "Authorization: Bearer $TOKEN"

# El mismo resumen en PDF, y los dos formatos juntos en un ZIP
curl -s -o resumen.pdf "localhost:8080/api/v1/tickets/export?format=pdf&priority=urgent" -H "Authorization: Bearer $TOKEN"
curl -s -o paquete.zip "localhost:8080/api/v1/tickets/export?format=zip&filename=paquete" -H "Authorization: Bearer $TOKEN"
```

### Formatos

**CSV.** Una fila por ticket con las columnas `id, organization, title, description, status, priority, category, tags, creator, assignee, created_at, updated_at`. Los nombres coinciden con los de la API; `status` y `priority` van como código (`in_progress`, `urgent`), las etiquetas separadas por `;` y las fechas en RFC 3339 UTC. Empieza por un BOM UTF-8 (para que Excel muestre bien los acentos) y usa saltos de línea CRLF; los campos con comas, comillas o saltos de línea van entrecomillados.

**PDF.** Un resumen con **título, estado, prioridad y fecha de creación** de cada ticket (más el número), con el título del documento, quién lo generó y cuándo, el número de tickets y «Página X de Y» en el pie. La cabecera de la tabla se repite en cada página. Es un resumen: no lleva descripciones.

**ZIP.** Contiene `<nombre>.csv` y `<nombre>.pdf`, con el mismo contenido que las descargas sueltas.

### Nombre del archivo de salida

El usuario elige el nombre (`filename`) y el servidor añade la extensión del formato. Se aceptan letras (también con acentos), números, espacios, guiones, guiones bajos y puntos, de 1 a 100 caracteres. Si el usuario escribe la extensión del formato elegido (`informe.csv` con `format=csv`), se quita para no duplicarla.

Se rechazan (`400`) los nombres con separadores de ruta (`/`, `\`), `:`, comillas, `;`, caracteres de control (incluidos saltos de línea) o de formato (por ejemplo el que invierte el sentido del texto), emoji, los que empiezan o terminan en punto o contienen `..`, y los nombres reservados de Windows (`CON`, `NUL`, `COM1`...). El mismo nombre se usa para las entradas del ZIP.

### Informe mensual

`GET /api/v1/reports/monthly?month=AAAA-MM[&organization_id=N]` cuenta, **por agente asignado y estado**, los tickets **creados durante el mes** (en UTC, del primer segundo del día 1 al último del último día). Sin `month` se usa el mes actual.

```json
{"month": "2025-02", "from": "2025-02-01T00:00:00Z", "to": "2025-02-28T23:59:59Z",
 "agents": [
   {"agent_id": 3, "agent_name": "Alicia Agente de Soporte", "open": 0, "in_progress": 0, "on_hold": 0, "resolved": 1, "closed": 1, "total": 2},
   {"agent_id": null, "agent_name": "", "open": 1, "in_progress": 0, "on_hold": 0, "resolved": 0, "closed": 0, "total": 1}],
 "totals": {"agent_id": null, "agent_name": "", "open": 1, "in_progress": 0, "on_hold": 0, "resolved": 1, "closed": 1, "total": 3}}
```

- **Qué significa «abiertos» y «cerrados».** Son los estados `open` y `closed` **actuales** de los tickets creados ese mes. Junto a ellos se muestran los otros tres estados (`in_progress`, `on_hold`, `resolved`) para que la suma cuadre con el total; quien quiera «sin cerrar» suma todos menos `closed`.
- **Filas.** Una por agente, ordenadas por nombre sin distinguir mayúsculas, y al final la de los tickets **sin agente** (`agent_id: null`) si los hay. Un agente solo aparece si tiene tickets ese mes. `totals` suma todas las filas.
- **Ámbito.** Se calcula con los tickets que el usuario puede ver. Un cliente obtiene el desglose de **sus** tickets. El administrador global suma todas las organizaciones, o una si indica `organization_id`; los demás solo pueden indicar la suya (otra devuelve `404`).
- **Exportación.** `GET /api/v1/reports/monthly/export` acepta `month`, `organization_id`, `format` y `filename`. El CSV lleva las columnas `month, agent_id, agent_name, open, in_progress, on_hold, resolved, closed, total`, con la fila «Sin asignar» y una última fila «Total». El PDF es la tabla del informe con el mes en español («febrero de 2025»).

### Panel web

| Ruta | Descripción |
|---|---|
| `GET /app/export` | **Página de exportación.** Formulario de tickets (con los mismos filtros que el listado, **formato** y **nombre del archivo**) y formulario del informe mensual (mes, formato y nombre). |
| `GET /app/export/tickets`, `GET /app/export/monthly` | Descargan el archivo. Si hay un error (formato, nombre, filtro, demasiados tickets), vuelven a mostrar la página con el mensaje junto al campo y conservando lo escrito. |

La lista de tickets tiene un enlace «Exportar estos resultados» que abre la página de exportación con la búsqueda actual ya rellenada. Las descargas son de lectura y usan `GET`, así que no necesitan protección contra peticiones entre orígenes: un sitio ajeno no puede leer la respuesta.

### Decisiones de diseño y seguridad

- **Protección contra la inyección de fórmulas en el CSV.** Un título o una descripción como `=HYPERLINK("http://sitio-malicioso","pulsa")` se ejecutaría como fórmula cuando un agente abriera el CSV en Excel o LibreOffice. Toda celda de texto escrita por un usuario que empiece por `=`, `+`, `-`, `@`, tabulador o retorno de carro se exporta con una comilla simple delante (recomendación de OWASP). La API sigue devolviendo el texto original. La comilla es visible en la hoja de cálculo; a cambio, el CSV es seguro. Las columnas que genera el sistema (identificador, estado, prioridad, fechas) no se tocan.
- **Nombre de archivo y cabecera.** Además de validar el nombre, `Content-Disposition` lo vuelve a sanear y lo envía en dos formas: un nombre ASCII de respaldo y el nombre completo codificado según RFC 5987. Así un nombre con acentos funciona y ninguna entrada puede inyectar cabeceras ni proponer una ruta. En el ZIP, las entradas no pueden llevar rutas (no hay «zip slip»).
- **Límite de tamaño.** Una exportación se genera en memoria, así que se limita a `TICKETFLOW_EXPORT_MAX_ROWS` tickets (5000 por defecto). Si la búsqueda tiene más, se responde `422 export_too_large` pidiendo que se acote, en lugar de truncar el resultado en silencio. El límite cuenta lo que ve cada usuario.
- **Mismo código de búsqueda.** La exportación llama a la misma construcción de filtros y de ámbito que el listado, así que no puede devolver más de lo que el listado devolvería. Hay pruebas que comparan, para una treintena de búsquedas, que el CSV contiene los mismos tickets y en el mismo orden que el listado.
- **Registro.** Cada exportación deja una línea (`usuario`, tipo, formato, número de filas y bytes). No se registran la búsqueda, el nombre elegido ni el contenido.
- **Respuestas.** Las descargas llevan `Content-Length`, `X-Content-Type-Options: nosniff` y `Cache-Control: no-store`, como el resto de respuestas.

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
| `GET /app/tickets` | sesión | **Lista de tickets** con formulario de búsqueda y filtros (texto, estados, prioridades, categoría, etiquetas, agente, fechas, orden y sentido), recuento por estado y cabeceras de columna que ordenan. |
| `GET /app/tickets/new`, `POST /app/tickets` | sesión | **Creación de tickets.** El administrador global elige la organización. |
| `GET /app/tickets/{id}`, `POST /app/tickets/{id}` | sesión | **Edición**, con los formularios de estado, agente y eliminación según el rol. |
| `POST /app/tickets/{id}/status`, `/assignee`, `/delete` | sesión | Cambiar estado, asignar o quitar agente, y eliminar. |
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

### Tickets (módulo 3)

- **El criterio de ordenación nunca llega al SQL.** El texto de `sort` se usa solo como clave de una lista cerrada (`ticketSortSQL`) que contiene las expresiones SQL. Un valor que no esté en ella devuelve `400` y no se ejecuta ninguna consulta. `dir` solo puede ser `asc` o `desc`.
- **Todos los valores van como parámetros.** Texto, categoría, etiquetas, fechas e identificadores no se concatenan en el SQL; solo se construyen fragmentos fijos (`AND`, `IN (?, ?)`). En la búsqueda se escapan además `%`, `_` y `\`, para que se busquen literalmente.
- **Búsqueda sin distinguir mayúsculas, también con letras no ASCII.** El `LIKE` de SQLite solo ignora mayúsculas ASCII, así que título y descripción se guardan además en una columna `search_text` en minúsculas (según Unicode) que mantiene el repositorio. La consulta se pasa a minúsculas igual. No ignora los acentos (`sesion` no encuentra «sesión»).
- **Actualizaciones que no se pisan.** `Update` lee y escribe en una transacción, de modo que dos peticiones que cambian campos distintos (una el título y otra la descripción) se aplican las dos.
- **El ámbito se aplica en el servicio, antes de filtrar.** Primero se calcula qué puede ver el usuario (organización y, para clientes, creador) y los filtros del cliente solo reducen ese conjunto, nunca lo amplían.
- **Etiquetas.** Hasta 10 por ticket, de 1 a 30 caracteres: letras (también con acentos), números, `-`, `_` y `.`. Se guardan en minúsculas y sin duplicados.
- **Eliminar es definitivo.** Borra el ticket y sus etiquetas; no hay papelera.
- **El panel reutiliza el servicio de la API.** La lista, los filtros y los permisos son los mismos. Lo que escribe el usuario se escapa en las plantillas (título, descripción, etiquetas, nombres) y los avisos de las redirecciones salen de listas fijas.

## Limitaciones conocidas

- Solo se puede invitar a correos **sin cuenta**. Un cliente que se autorregistró no puede ser invitado después a una organización (responde `409 email_taken`); hacerlo exigiría confirmar su identidad al unir la cuenta existente.
- Las organizaciones se pueden desactivar pero no reactivar, tal y como se pidió. Sus usuarios quedan bloqueados mientras tanto.
- No se puede eliminar a un usuario ni cambiar su correo. No hay listado ni revocación de invitaciones pendientes: para anular un enlace se invita de nuevo al mismo correo.
- No se impide dejar una organización sin administradores (por ejemplo, si el único `org_admin` es degradado por el administrador global). Lo puede corregir el administrador global.
- El registro responde `409` cuando el correo ya existe, y la invitación hace lo mismo, por lo que ambos permiten saber qué correos tienen cuenta. En la invitación solo lo ve un administrador autenticado.
- No hay límite de peticiones por IP en el inicio de sesión. Solo se limitan los intentos del código de recuperación.
- Un `404` o un `405` de una ruta inexistente de la API devuelve el texto plano de `net/http`, no JSON.
- No hay comentarios, historial de cambios ni adjuntos en los tickets, ni notificaciones por correo al asignarlos o cambiar su estado. Tampoco hay reglas de transición entre estados: el personal puede pasar de cualquier estado a cualquier otro.
- Al desactivar a un agente o degradarlo, sus tickets asignados siguen a su nombre hasta que alguien los reasigne; ya no se le podrán asignar nuevos.
- **Fuentes del PDF.** Usa las fuentes estándar de PDF (Helvetica), que cubren el español y el alfabeto occidental (Windows-1252). Los caracteres que no existen en esa codificación (japonés, árabe, emoji...) aparecen como un punto en el PDF; el CSV conserva el texto original. Para cubrirlos habría que incrustar una fuente TrueType.
- **Títulos largos en el PDF.** El resumen muestra cada título en una línea y lo acorta con «...» si no cabe en la columna. El texto completo está en el CSV.
- **«Mensual» es por fecha de creación.** El informe cuenta los tickets creados en el mes con su estado de hoy. No dice cuántos se cerraron durante el mes, porque la aplicación no guarda la fecha de cierre ni el historial de estados. Eso exigiría registrar cada cambio de estado.
- **Un agente sin tickets ese mes no aparece** en el informe, aunque exista.
- **El CSV lleva BOM UTF-8**, que Excel necesita para los acentos. Algunos lectores programáticos lo muestran como un carácter extra al inicio de la primera cabecera; hay que quitarlo.
- **Las exportaciones no son en streaming**: se construyen enteras en memoria (de ahí el máximo de filas). Los bytes de un PDF no son idénticos entre dos ejecuciones aunque el contenido sí lo sea, porque `fpdf` no ordena todas sus estructuras internas.
- La búsqueda de texto recorre la tabla (`LIKE '%...%'`). Es suficiente para el volumen de esta aplicación en memoria, pero no escalaría a millones de tickets sin un índice de texto completo.
- Las categorías son texto libre, no una lista administrada: «Red» y «red» se tratan como la misma al filtrar, pero «Redes» es otra.
- El binario usa `MemoryMailer`: no sale ningún correo real. Para probar a mano las invitaciones y la recuperación, arranca con `TICKETFLOW_LOG_MAILS=true` y copia el enlace o el código del log.

## Pruebas

`go test ./...` ejecuta pruebas de todas las capas con bases de datos en memoria independientes:

- `security`, `config`, `mailer`, `database`, `models`: unitarias.
- `repositories`: contra SQLite real (unicidad, expiración, cascadas, restricciones de rol y organización, paginación, atomicidad de los cambios de contraseña y de la aceptación de invitaciones). Para los tickets: cada filtro por separado y combinados, comodines `%` y `_` literales, búsqueda con mayúsculas no ASCII, rangos de fechas inclusivos, cada campo de orden en ambos sentidos, orden estable al paginar, intentos de inyección SQL en `sort`, texto, categoría y etiquetas, e integridad del índice de búsqueda al editar.
- `services`: matriz de permisos de los tickets por rol, organización y propiedad (ver, listar, crear, editar, cambiar estado, asignar, eliminar), validación de campos y consultas, y recuentos por estado. Además, matrices de permisos por rol y organización, flujos completos de invitación, cambio de rol y desactivación con un reloj simulado para comprobar la caducidad, y uso concurrente de códigos e invitaciones.
- `handlers` y `templates`: traducción de errores a HTTP, rutas protegidas, parámetros de paginación, escape de HTML y navegación según el rol.
- `export`: el CSV (formato, BOM, CRLF, comas, comillas y saltos de línea, Unicode, **neutralización de fórmulas** en cada columna de texto), el PDF (estructura válida, texto extraído de las páginas, acentos y caracteres especiales, caracteres fuera de la fuente, títulos largos, paginación con cabecera repetida y «Página X de Y», metadatos, documento vacío), el ZIP (entradas, método de compresión, fecha, contenido igual al de los archivos sueltos) y el nombre de archivo (unos 70 nombres válidos y hostiles: rutas, saltos de línea, comillas, nombres reservados, Unicode, longitud, y que `Content-Disposition` no se pueda romper).
- `repositories` y `services` (informes): el recuento por agente y estado, los límites del mes (primer y último segundo, enero/febrero/marzo, año bisiesto, mes por defecto), el ámbito de cada rol, el orden de las filas, la coherencia de los totales y el máximo de filas (justo en el límite y uno por encima).
- `app`: pruebas de extremo a extremo con un servidor HTTP real, los fixtures reales y el correo en memoria, tanto para la API como para el panel web (con cookies y peticiones entre orígenes). Para las exportaciones comprueban, con los fixtures, que cada rol obtiene solo lo suyo en CSV, PDF y ZIP (incluido que ningún título ajeno aparece en ningún formato), que la exportación coincide con el listado para una treintena de búsquedas, los valores exactos del informe mensual de enero, febrero y marzo, el límite de filas, el nombre elegido, las entradas hostiles y la exportación desde el panel. Para los tickets comprueban, con los 12 tickets de los fixtures, qué ve cada rol, cada filtro y el orden resultante de cada campo, la paginación, el recuento por estado, cada operación y sus permisos, los errores de consulta y el escape de contenido guardado en el panel.
