package database

import (
	"context"
	"testing"
)

func TestOpenMemoryCreatesSchema(t *testing.T) {
	ctx := context.Background()
	db, err := OpenMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, table := range []string{"users", "sessions", "password_resets", "organizations", "invitations"} {
		var name string
		err := db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
		if err != nil {
			t.Errorf("falta la tabla %s: %v", table, err)
		}
	}
}

func TestOpenMemoryEnablesForeignKeys(t *testing.T) {
	ctx := context.Background()
	db, err := OpenMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var on int
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&on); err != nil || on != 1 {
		t.Fatalf("foreign_keys = %d, err = %v", on, err)
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, user_id, created_at, expires_at) VALUES ('h', 999, 0, 1)`)
	if err == nil {
		t.Error("se aceptó una sesión con un usuario inexistente")
	}
}

func TestOpenMemoryDatabasesAreIndependent(t *testing.T) {
	ctx := context.Background()
	a, err := OpenMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := OpenMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	if _, err := a.ExecContext(ctx,
		`INSERT INTO users (email, name, password_hash, role, created_at) VALUES ('a@x.test', 'A', 'h', 'customer', 0)`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := b.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil || n != 0 {
		t.Errorf("la segunda base de datos no está vacía: n=%d err=%v", n, err)
	}
}

func TestOpenMemoryRejectsInvalidRole(t *testing.T) {
	ctx := context.Background()
	db, err := OpenMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.ExecContext(ctx,
		`INSERT INTO users (email, name, password_hash, role, created_at) VALUES ('a@x.test', 'A', 'h', 'root', 0)`)
	if err == nil {
		t.Error("la restricción CHECK de roles no se aplicó")
	}
}

func TestConnectionSurvivesConcurrentUse(t *testing.T) {
	ctx := context.Background()
	db, err := OpenMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	done := make(chan error, 20)
	for range 20 {
		go func() {
			var n int
			done <- db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
		}()
	}
	for range 20 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
