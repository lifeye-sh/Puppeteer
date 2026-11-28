-- M19 project configuration. Composite foreign keys prohibit cross-project links.
CREATE TABLE release_components (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 slug text NOT NULL CHECK (slug ~ '^[a-z][a-z0-9-]{1,62}$'),
 name text NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
 description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 2000),
 kind text NOT NULL CHECK (kind IN ('web','service','worker','console','desktop','static')),
 runtime text NOT NULL CHECK (runtime IN ('nodejs','python','go','dotnet','java','static','custom')),
 version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
 updated_at timestamptz NOT NULL DEFAULT now(),
 CHECK ((kind='static')=(runtime='static')),
 UNIQUE(project_id,slug), UNIQUE(id,project_id)
);
CREATE TABLE release_environments (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 slug text NOT NULL CHECK (slug ~ '^[a-z][a-z0-9-]{1,62}$'),
 name text NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
 description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 2000),
 tier text NOT NULL CHECK (tier IN ('development','test','staging','production')),
 version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(project_id,slug), UNIQUE(id,project_id)
);
CREATE TABLE release_units (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 project_id uuid NOT NULL REFERENCES release_projects(id),
 slug text NOT NULL CHECK (slug ~ '^[a-z][a-z0-9-]{1,62}$'),
 name text NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
 description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 2000),
 component_id uuid NOT NULL,
 environment_id uuid NOT NULL,
 target_os text NOT NULL CHECK (target_os IN ('linux','windows')),
 target_arch text NOT NULL CHECK (target_arch IN ('amd64','arm64')),
 mode text NOT NULL CHECK (mode IN ('files','systemd','windows-service','iis-static','iis-aspnet','iis-proxy','task','desktop','docker-compose')),
 version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(project_id,slug),
 FOREIGN KEY(component_id,project_id) REFERENCES release_components(id,project_id),
 FOREIGN KEY(environment_id,project_id) REFERENCES release_environments(id,project_id)
);
CREATE INDEX release_units_component ON release_units(component_id,project_id);
CREATE INDEX release_units_environment ON release_units(environment_id,project_id);
UPDATE instance_state SET schema_version=112;
