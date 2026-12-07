package sqlerr

import (
	"database/sql"
	"errors"
	"testing"

	_ "modernc.org/sqlite"
)

func TestUniqueViolatedSQLite(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE items (
			id TEXT PRIMARY KEY,
			owner TEXT, name TEXT, slug TEXT UNIQUE,
			CONSTRAINT items_owner_name_key UNIQUE (owner, name)
		);
		INSERT INTO items VALUES ('1', 'alice', 'box', 'box-1')`)
	if err != nil {
		t.Fatal(err)
	}
	ownerName := Unique{Name: "items_owner_name_key", Table: "items", Columns: []string{"owner", "name"}}
	insert := func(values ...any) error {
		_, err := db.Exec(`INSERT INTO items VALUES ($1, $2, $3, $4)`, values...)
		if err == nil {
			t.Fatal("expected a constraint error")
		}
		return err
	}

	if !ownerName.Violated(insert("2", "alice", "box", "box-2")) {
		t.Fatal("did not match its own constraint")
	}
	if ownerName.Violated(insert("3", "bob", "crate", "box-1")) {
		t.Fatal("matched a different unique constraint")
	}
	if ownerName.Violated(insert("1", "carol", "bag", "bag-1")) {
		t.Fatal("matched a primary key violation")
	}
	if (Unique{Table: "items", Columns: []string{"owner"}}).Violated(insert("4", "alice", "box", "box-4")) {
		t.Fatal("matched a column prefix of the failing constraint")
	}
	if ownerName.Violated(nil) || ownerName.Violated(errors.New("UNIQUE constraint failed: items.owner, items.name")) {
		t.Fatal("matched an error that did not come from the driver")
	}
}
