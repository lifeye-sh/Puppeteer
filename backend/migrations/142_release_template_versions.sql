CREATE TABLE release_template_versions (
 project_id uuid NOT NULL,
 unit_id uuid NOT NULL,
 revision integer NOT NULL CHECK (revision BETWEEN 1 AND 50),
 sha256 text NOT NULL CHECK (sha256 ~ '^[a-f0-9]{64}$'),
 preview jsonb NOT NULL CHECK (jsonb_typeof(preview)='object' AND octet_length(preview::text)<=65536),
 actor_id uuid NOT NULL REFERENCES users(id),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (project_id,unit_id,revision),
 UNIQUE (project_id,unit_id,sha256),
 FOREIGN KEY (unit_id,project_id) REFERENCES release_units(id,project_id) ON DELETE CASCADE
);
UPDATE instance_state SET schema_version=142;
