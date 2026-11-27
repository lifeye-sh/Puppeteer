package backup

import (
	"bytes"
	"context"
	"github.com/jackc/pgx/v5"
	"os"
	"path/filepath"
	"testing"
)

func TestArtifactObjectBackupCompatibility(t *testing.T) {
	dsn := os.Getenv("NT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated database required")
	}
	ctx := context.Background()
	c, e := pgx.Connect(ctx, dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close(ctx)
	exec := func(sql string) {
		t.Helper()
		if _, e := c.Exec(ctx, sql); e != nil {
			t.Fatal(e)
		}
	}
	exec(`SET search_path=pg_temp;
 CREATE TEMP TABLE instance_state(singleton int,schema_version int); INSERT INTO instance_state VALUES(1,116);
 CREATE TEMP TABLE recording_chunks(session_id text,sequence int,payload bytea);
 CREATE TEMP TABLE storage_chunks(node_id text,chunk_index int,data bytea);
 CREATE TEMP TABLE upload_chunks(task_id text,offset_bytes int,payload bytea);
 CREATE TEMP TABLE storage_upload_parts(upload_id text,chunk_index int,data bytea);`)
	dir := t.TempDir()
	if e = os.Mkdir(filepath.Join(dir, "objects"), 0700); e != nil {
		t.Fatal(e)
	}
	manifest := filepath.Join(dir, "objects", "manifest.json")
	save := func() []byte {
		t.Helper()
		var b bytes.Buffer
		if e := objectManifest(ctx, c, &b, true); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(manifest, b.Bytes(), 0600); e != nil {
			t.Fatal(e)
		}
		return b.Bytes()
	}
	// Old archives retain their byte-for-byte inventory hash before migrations.
	old := save()
	if e = VerifyObjects(ctx, c, dir, "full"); e != nil {
		t.Fatal(e)
	}
	if e = VerifyPermanentObjects(ctx, c, dir, "full"); e != nil {
		t.Fatal(e)
	}
	if e = VerifyObjects(ctx, c, dir, "control-plane"); e != nil {
		t.Fatal(e)
	}
	exec(`CREATE TEMP TABLE release_artifact_chunks(artifact_id text,chunk_index int,payload bytea); UPDATE instance_state SET schema_version=117;`)
	if fresh := save(); !bytes.Equal(old, fresh) {
		t.Fatal("empty new table changes old manifest")
	}
	exec(`INSERT INTO release_artifact_chunks VALUES('artifact',0,'payload'); INSERT INTO upload_chunks VALUES('temporary',0,'buffer');`)
	inventory := save()
	if !bytes.Contains(inventory, []byte("release_artifact_chunks/artifact:0")) {
		t.Fatal("artifact missing from inventory")
	}
	if e = VerifyObjects(ctx, c, dir, "full"); e != nil {
		t.Fatal(e)
	}
	if e = VerifyObjects(ctx, c, dir, "control-plane"); e == nil {
		t.Fatal("payload accepted in control-plane restore")
	}
	exec(`DELETE FROM upload_chunks;`)
	if e = VerifyPermanentObjects(ctx, c, dir, "full"); e != nil {
		t.Fatal("quarantine lost permanent artifact", e)
	}
	exec(`UPDATE release_artifact_chunks SET payload='tamper!';`)
	if e = VerifyPermanentObjects(ctx, c, dir, "full"); e == nil {
		t.Fatal("corruption accepted")
	}
	if e = VerifyObjects(ctx, c, dir, "full"); e == nil {
		t.Fatal("corrupt full inventory accepted")
	}
	exec(`DELETE FROM release_artifact_chunks;`)
	if e = VerifyObjects(ctx, c, dir, "control-plane"); e != nil {
		t.Fatal(e)
	}
	exec(`DROP TABLE release_artifact_chunks;`)
	if e = VerifyObjects(ctx, c, dir, "control-plane"); e == nil {
		t.Fatal("117 missing table accepted")
	}
}
