package application

import (
	"context"
	"github.com/jackc/pgx/v5/pgxpool"
	"testing"
)

// Vary the database clock in this isolated test schema only. Agents and the
// controller retain their real UTC clocks, including exact lease expiration.
func releaseClockSkewPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testPool(t)
	ctx := context.Background()
	if _, e := pool.Exec(ctx, `CREATE TABLE release_test_clock_offset(seconds integer NOT NULL);
 INSERT INTO release_test_clock_offset VALUES(2);
 CREATE FUNCTION clock_timestamp() RETURNS timestamptz LANGUAGE SQL VOLATILE AS $$ SELECT pg_catalog.clock_timestamp() + seconds * interval '1 second' FROM release_test_clock_offset $$;
 CREATE FUNCTION statement_timestamp() RETURNS timestamptz LANGUAGE SQL STABLE AS $$ SELECT pg_catalog.statement_timestamp() + seconds * interval '1 second' FROM release_test_clock_offset $$`); e != nil {
		t.Fatal(e)
	}
	config := pool.Config()
	config.ConnConfig.RuntimeParams["search_path"] += ",pg_catalog"
	skewed, e := pgxpool.NewWithConfig(ctx, config)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(skewed.Close)
	return skewed
}

func setReleaseDBClockOffset(t *testing.T, pool *pgxpool.Pool, seconds int) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), "UPDATE release_test_clock_offset SET seconds=$1", seconds); err != nil {
		t.Fatal(err)
	}
}
