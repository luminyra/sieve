package integration

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/luminyra/cask"
	"github.com/luminyra/sieve"
	_ "modernc.org/sqlite"
)

func TestSQLite(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	tg := &target{db: db, dialect: sieve.SQLite, cask: cask.SQLite, explain: "EXPLAIN QUERY PLAN ",
		list: func(s []string) any { return jsonOf(s) }}
	// The NOCASE columns check that the condition does not depend on the
	// collation.
	tg.exec(t, `CREATE TABLE books (id INTEGER PRIMARY KEY, name TEXT COLLATE NOCASE, note TEXT, age INTEGER, score REAL,
		active BOOLEAN, created INTEGER, took INTEGER, status TEXT COLLATE NOCASE, "value" TEXT, "key" TEXT, doc TEXT)`)
	run(t, tg)
}
