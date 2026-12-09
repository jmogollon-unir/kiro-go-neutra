-- Registro de auditoría: solo se añaden entradas. El usuario se guarda como
-- identificador y como copia del correo y el nombre en ese momento, sin clave
-- foránea, para que la entrada se conserve tal cual aunque la cuenta cambie.
CREATE TABLE audit_events (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at      INTEGER NOT NULL,
    actor_id        INTEGER,
    actor_email     TEXT    NOT NULL DEFAULT '',
    actor_name      TEXT    NOT NULL DEFAULT '',
    organization_id INTEGER,
    action          TEXT    NOT NULL,
    entity_type     TEXT    NOT NULL DEFAULT '',
    entity_id       INTEGER,
    details         TEXT    NOT NULL DEFAULT '{}',
    ip              TEXT    NOT NULL DEFAULT '',
    request_id      TEXT    NOT NULL DEFAULT ''
);

CREATE INDEX idx_audit_organization ON audit_events (organization_id, id);
CREATE INDEX idx_audit_actor ON audit_events (actor_id, id);
CREATE INDEX idx_audit_action ON audit_events (action, id);
CREATE INDEX idx_audit_entity ON audit_events (entity_type, entity_id);

-- Las entradas no se pueden modificar. Solo se borran las más antiguas cuando
-- se supera el máximo de entradas configurado.
CREATE TRIGGER audit_events_no_update BEFORE UPDATE ON audit_events
BEGIN
    SELECT RAISE(ABORT, 'las entradas de auditoría no se pueden modificar');
END;

CREATE TABLE notifications (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER REFERENCES users (id),
    email      TEXT    NOT NULL,
    kind       TEXT    NOT NULL CHECK (kind IN ('invitation', 'ticket_assigned', 'ticket_status_changed')),
    subject    TEXT    NOT NULL,
    body       TEXT    NOT NULL,
    ticket_id  INTEGER,
    status     TEXT    NOT NULL CHECK (status IN ('sent', 'failed')),
    created_at INTEGER NOT NULL
);

CREATE INDEX idx_notifications_user ON notifications (user_id, id);
CREATE INDEX idx_notifications_email ON notifications (email, id);
