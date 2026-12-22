//go:build integration

package integration

import (
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/luminyra/cask"
	"github.com/luminyra/sieve"
)

func open(t *testing.T, driver, env string) *sql.DB {
	t.Helper()
	dsn := os.Getenv(env)
	if dsn == "" {
		t.Fatalf("%s is not set; run make integration", env)
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(2)
	db.SetConnMaxLifetime(time.Minute)
	return db
}

func TestPostgres(t *testing.T) {
	tg := &target{db: open(t, "pgx", "POSTGRES_DSN"), dialect: sieve.Postgres, cask: cask.Postgres, explain: "EXPLAIN ",
		list: func(s []string) any { return s }}
	var collation string
	if err := tg.db.QueryRowContext(t.Context(), "SELECT datcollate FROM pg_database WHERE datname = current_database()").Scan(&collation); err != nil {
		t.Fatal(err)
	}
	if collation == "C" {
		t.Error("the database uses the C collation, which hides a missing COLLATE")
	}
	tg.exec(t, "CREATE TYPE status AS ENUM ('OPEN', 'DONE', 'open')")
	tg.exec(t, `CREATE TABLE books (id INTEGER PRIMARY KEY, name TEXT, note VARCHAR(200), age BIGINT, score DOUBLE PRECISION,
		active BOOLEAN, created TIMESTAMPTZ, took BIGINT, status status, "value" TEXT[], "key" JSONB, doc TEXT)`)
	run(t, tg)

	t.Run("GIN index", func(t *testing.T) {
		tg.db.SetMaxOpenConns(1)
		tg.exec(t, `CREATE INDEX by_tag ON books USING gin ("value")`)
		tg.exec(t, "SET enable_seqscan = off")
		f, err := newSchema(t).Compile("tags:a")
		if err != nil {
			t.Fatal(err)
		}
		where, args, err := f.SQL(sieve.Postgres)
		if err != nil {
			t.Fatal(err)
		}
		if plan := tg.plan(t, "SELECT id FROM books WHERE "+where, args...); !strings.Contains(plan, "by_tag") {
			t.Errorf("%s cannot use the index:\n%s", where, plan)
		}
	})
}

func TestMySQL(t *testing.T) {
	for name, env := range map[string]string{"prepared": "MYSQL_DSN", "interpolated": "MYSQL_INTERPOLATE_DSN"} {
		t.Run(name, func(t *testing.T) {
			tg := &target{db: open(t, "mysql", env), dialect: sieve.MySQL, cask: cask.MySQL(nil), explain: "EXPLAIN ",
				list: func(s []string) any { return jsonOf(s) }}
			// The columns use the default collation, which ignores case and
			// accents.
			tg.exec(t, "DROP TABLE IF EXISTS books")
			tg.exec(t, "CREATE TABLE books (id INTEGER PRIMARY KEY, name TEXT, note VARCHAR(200) COLLATE utf8mb4_general_ci, age BIGINT,"+
				" score DOUBLE, active BOOLEAN, created DATETIME(6), took BIGINT, status ENUM('OPEN', 'DONE', 'open') COLLATE utf8mb4_bin,"+
				" `value` JSON, `key` JSON, doc TEXT)")
			run(t, tg)
		})
	}
}
