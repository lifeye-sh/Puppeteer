-- Owner identity remains release_projects.owner_id; it is not a mutable member role.
CREATE TABLE release_project_members (
 project_id uuid NOT NULL REFERENCES release_projects(id),
 user_id uuid NOT NULL REFERENCES users(id),
 role text NOT NULL CHECK(role IN ('maintainer','viewer')),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(project_id,user_id)
);
CREATE INDEX release_project_members_user ON release_project_members(user_id,project_id);
UPDATE instance_state SET schema_version=114;
