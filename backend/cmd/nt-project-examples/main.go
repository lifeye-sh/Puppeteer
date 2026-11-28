//go:build linux

// Command nt-project-examples installs four optional teaching projects into a development instance.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"puppeteer/backend/internal/modules/identity"
	rel "puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/deployment"
	"puppeteer/backend/internal/platform/postgres"
	"puppeteer/backend/migrations"
)

const (
	bookshopSlug  = "demo-city-bookshop"
	bookshopTitle = "样例 · 城市书店"
	iisSlug       = "demo-windows-site"
	iisTitle      = "样例 · 展讯网站（Windows IIS）"
	reviewSlug    = "demo-production-review"
	reviewTitle   = "样例 · 门户站点生产晋级"
	staticSlug    = "demo-static-release"
	staticTitle   = "样例 · 静态站点发布复盘"
)

type projectResult struct {
	Slug    string `json:"slug"`
	ID      string `json:"id"`
	Created bool   `json:"created"`
}

func (f fixture) install(slug, title string, create func() string) projectResult {
	var id, name string
	err := f.db.Row(f.ctx, "SELECT id,name FROM release_projects WHERE owner_id=$1 AND slug=$2", f.owner, slug).Scan(&id, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return projectResult{slug, create(), true}
	}
	check(err)
	if name != title {
		panic(fmt.Errorf("project slug %q belongs to an existing project with a different name", slug))
	}
	return projectResult{slug, id, false}
}

func seed(ctx context.Context, pool *pgxpool.Pool, instance, operator string, vault []byte) (result []projectResult, err error) {
	// Fixture construction aborts on the first failing statement. Within rolls back
	// the entire set, including the example-only requester and both local receipts.
	defer func() {
		if failure := recover(); failure != nil {
			if cause, ok := failure.(error); ok {
				err = cause
			} else {
				err = fmt.Errorf("%v", failure)
			}
			result = nil
		}
	}()
	db := postgres.New(pool)
	version, err := migrations.CurrentVersion()
	if err != nil {
		return nil, err
	}
	err = db.Within(ctx, func(tx context.Context) error {
		f := fixture{ctx: tx, db: db, svc: rel.New(db)}
		f.exec("SELECT pg_advisory_xact_lock(hashtext('nt-project-examples'))")
		var valid bool
		check(db.Row(tx, `SELECT EXISTS(SELECT 1 FROM instance_state
          WHERE singleton=1 AND instance_id=$1 AND schema_version=$2 AND vault_key_fingerprint=$3)`,
			instance, version, identity.Digest(string(vault))).Scan(&valid))
		if !valid {
			return errors.New("instance id, schema or vault key does not match this installation")
		}
		err := db.Row(tx, "SELECT id FROM users WHERE username=$1 AND status='enabled' AND type='admin'", operator).Scan(&f.owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return errors.New("an existing, enabled administrator is required")
		}
		if err != nil {
			return err
		}
		result = append(result, f.install(bookshopSlug, bookshopTitle, func() string {
			id := seedBookshop(tx, db, f.svc, f.owner, vault)
			check(verifyBookshop(tx, f.svc, f.owner, id))
			return id
		}))
		result = append(result, f.install(iisSlug, iisTitle, func() string { return take(seedIIS(tx, f.svc, f.owner)) }))
		result = append(result, f.install(reviewSlug, reviewTitle, f.createReview))
		result = append(result, f.install(staticSlug, staticTitle, f.createStatic))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func run(args []string) error {
	options := flag.NewFlagSet("nt-project-examples", flag.ContinueOnError)
	instance := options.String("instance", "", "target instance UUID")
	operator := options.String("owner", "", "existing development administrator username")
	if err := options.Parse(args); err != nil {
		return err
	}
	if _, err := uuid.Parse(*instance); err != nil || *operator == "" || options.NArg() != 0 {
		return errors.New("usage: nt-project-examples -instance <UUID> -owner <username>")
	}
	if err := deployment.LoadSecrets(); err != nil {
		return err
	}
	raw := os.Getenv("NT_DATABASE_URL")
	vault, err := hex.DecodeString(os.Getenv("NT_VAULT_KEY"))
	if raw == "" || err != nil || len(vault) != 32 {
		return errors.New("set NT_DATABASE_URL and the instance's 32-byte hex NT_VAULT_KEY, or their _FILE equivalents")
	}
	defer clear(vault)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, raw)
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer pool.Close()
	if err = pool.Ping(ctx); err != nil {
		return errors.New("could not connect to the target database")
	}
	result, err := seed(ctx, pool, *instance, *operator, vault)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
