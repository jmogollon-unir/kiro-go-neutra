CREATE TABLE tickets (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    organization_id INTEGER NOT NULL REFERENCES organizations (id),
    title           TEXT    NOT NULL,
    description     TEXT    NOT NULL,
    -- Título y descripción en minúsculas (según Unicode) para buscar sin
    -- distinguir mayúsculas también con letras no ASCII. Lo mantiene el repositorio.
    search_text     TEXT    NOT NULL,
    priority        TEXT    NOT NULL CHECK (priority IN ('low', 'medium', 'high', 'urgent')),
    status          TEXT    NOT NULL CHECK (status IN ('open', 'in_progress', 'on_hold', 'resolved', 'closed')),
    category        TEXT    NOT NULL COLLATE NOCASE,
    creator_id      INTEGER NOT NULL REFERENCES users (id),
    assignee_id     INTEGER REFERENCES users (id),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);

CREATE INDEX idx_tickets_org_status ON tickets (organization_id, status);
CREATE INDEX idx_tickets_org_created ON tickets (organization_id, created_at);
CREATE INDEX idx_tickets_creator ON tickets (creator_id);
CREATE INDEX idx_tickets_assignee ON tickets (assignee_id);

CREATE TABLE ticket_tags (
    ticket_id INTEGER NOT NULL REFERENCES tickets (id) ON DELETE CASCADE,
    tag       TEXT    NOT NULL,
    PRIMARY KEY (ticket_id, tag)
);

CREATE INDEX idx_ticket_tags_tag ON ticket_tags (tag, ticket_id);
