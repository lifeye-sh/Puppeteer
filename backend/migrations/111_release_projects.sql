-- M19 owns project data. Access requires project.manage AND ownership.
CREATE TABLE release_projects (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id uuid NOT NULL REFERENCES users(id),
    slug text NOT NULL CHECK (slug ~ '^[a-z][a-z0-9-]{1,62}$'),
    name text NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
    description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 2000),
    archived boolean NOT NULL DEFAULT false,
    version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE(owner_id, slug)
);
CREATE INDEX release_projects_owner_history ON release_projects(owner_id, archived, updated_at DESC, id);
INSERT INTO permissions(action,menu_key,label) VALUES ('project.manage','projects','管理自己的项目');
UPDATE instance_state SET schema_version=111;
