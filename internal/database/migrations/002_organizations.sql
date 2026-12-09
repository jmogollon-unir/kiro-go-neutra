CREATE TABLE organizations (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    active     INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
    created_at INTEGER NOT NULL
);

-- El administrador global no pertenece a ninguna organización; el administrador
-- de organización y el agente siempre pertenecen a una; el cliente puede no
-- tener organización (cuenta autorregistrada).
ALTER TABLE users ADD COLUMN organization_id INTEGER REFERENCES organizations (id)
    CHECK (
        (role = 'global_admin' AND organization_id IS NULL)
        OR (role IN ('org_admin', 'agent') AND organization_id IS NOT NULL)
        OR role = 'customer'
    );

ALTER TABLE users ADD COLUMN active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1));

CREATE INDEX idx_users_organization_id ON users (organization_id);

CREATE TABLE invitations (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    organization_id INTEGER NOT NULL REFERENCES organizations (id),
    email           TEXT    NOT NULL,
    role            TEXT    NOT NULL CHECK (role IN ('org_admin', 'agent', 'customer')),
    token_hash      TEXT    NOT NULL UNIQUE,
    invited_by      INTEGER NOT NULL REFERENCES users (id),
    created_at      INTEGER NOT NULL,
    expires_at      INTEGER NOT NULL,
    accepted_at     INTEGER
);

CREATE INDEX idx_invitations_org_email ON invitations (organization_id, email);
