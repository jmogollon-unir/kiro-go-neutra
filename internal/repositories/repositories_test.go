package repositories

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"ticketflow/internal/database"
	"ticketflow/internal/models"
)

var t0 = time.Date(2025, 3, 10, 12, 0, 0, 0, time.UTC)

func newDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := database.OpenMemory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func createUser(t *testing.T, repo *UserRepository, email string, role models.Role) *models.User {
	t.Helper()
	u := &models.User{
		Email: email, Name: "Usuario " + email, PasswordHash: "hash-" + email, Role: role, CreatedAt: t0,
		Active: true, OrganizationActive: true,
	}
	if err := repo.Create(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestUserCreateAndFind(t *testing.T) {
	ctx := context.Background()
	repo := NewUserRepository(newDB(t))

	u := createUser(t, repo, "ana@x.test", models.RoleCustomer)
	if u.ID == 0 {
		t.Fatal("Create no rellenó el ID")
	}

	byEmail, err := repo.FindByEmail(ctx, "ana@x.test")
	if err != nil {
		t.Fatal(err)
	}
	if *byEmail != *u {
		t.Errorf("FindByEmail = %+v, want %+v", byEmail, u)
	}
	byID, err := repo.FindByID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if *byID != *u {
		t.Errorf("FindByID = %+v, want %+v", byID, u)
	}
	if !byID.CreatedAt.Equal(t0) || byID.Role != models.RoleCustomer || byID.PasswordHash != "hash-ana@x.test" {
		t.Errorf("campos no conservados: %+v", byID)
	}
}

func TestUserNotFound(t *testing.T) {
	ctx := context.Background()
	repo := NewUserRepository(newDB(t))
	if _, err := repo.FindByEmail(ctx, "nadie@x.test"); !errors.Is(err, ErrNotFound) {
		t.Errorf("FindByEmail: got %v, want ErrNotFound", err)
	}
	if _, err := repo.FindByID(ctx, 42); !errors.Is(err, ErrNotFound) {
		t.Errorf("FindByID: got %v, want ErrNotFound", err)
	}
}

func TestUserDuplicateEmail(t *testing.T) {
	ctx := context.Background()
	repo := NewUserRepository(newDB(t))
	createUser(t, repo, "ana@x.test", models.RoleCustomer)

	dup := &models.User{Email: "ana@x.test", Name: "Otra", PasswordHash: "h", Role: models.RoleCustomer, CreatedAt: t0, Active: true}
	if err := repo.Create(ctx, dup); !errors.Is(err, ErrEmailTaken) {
		t.Errorf("got %v, want ErrEmailTaken", err)
	}
}

func TestUserInvalidRoleIsRejectedByDatabase(t *testing.T) {
	repo := NewUserRepository(newDB(t))
	u := &models.User{Email: "a@x.test", Name: "A", PasswordHash: "h", Role: "superuser", CreatedAt: t0, Active: true}
	err := repo.Create(context.Background(), u)
	if err == nil || errors.Is(err, ErrEmailTaken) {
		t.Errorf("se esperaba un error de restricción de rol, got %v", err)
	}
}

func TestSessionLifecycle(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	users, sessions := NewUserRepository(db), NewSessionRepository(db)
	u := createUser(t, users, "ana@x.test", models.RoleCustomer)

	s := &models.Session{UserID: u.ID, TokenHash: "h1", CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}
	if err := sessions.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	if s.ID == 0 {
		t.Error("Create no rellenó el ID")
	}

	got, err := sessions.FindUserByTokenHash(ctx, "h1", t0.Add(30*time.Minute))
	if err != nil || got.ID != u.ID {
		t.Fatalf("sesión vigente: got (%+v, %v)", got, err)
	}

	// Expira exactamente en ExpiresAt.
	if _, err := sessions.FindUserByTokenHash(ctx, "h1", t0.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Errorf("en el instante de expiración: got %v, want ErrNotFound", err)
	}
	if _, err := sessions.FindUserByTokenHash(ctx, "desconocido", t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("token desconocido: got %v, want ErrNotFound", err)
	}

	if err := sessions.DeleteByTokenHash(ctx, "h1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.FindUserByTokenHash(ctx, "h1", t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("tras eliminar: got %v, want ErrNotFound", err)
	}
	if err := sessions.DeleteByTokenHash(ctx, "h1"); err != nil {
		t.Errorf("eliminar una sesión inexistente no debe fallar: %v", err)
	}
}

func TestSessionDuplicateTokenHashFails(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	users, sessions := NewUserRepository(db), NewSessionRepository(db)
	u := createUser(t, users, "ana@x.test", models.RoleCustomer)
	s := func() *models.Session {
		return &models.Session{UserID: u.ID, TokenHash: "igual", CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}
	}
	if err := sessions.Create(ctx, s()); err != nil {
		t.Fatal(err)
	}
	if err := sessions.Create(ctx, s()); err == nil {
		t.Error("se aceptó un hash de token repetido")
	}
}

func TestSessionDeleteExpired(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	users, sessions := NewUserRepository(db), NewSessionRepository(db)
	u := createUser(t, users, "ana@x.test", models.RoleCustomer)

	for i, exp := range []time.Duration{time.Minute, 2 * time.Minute, time.Hour} {
		err := sessions.Create(ctx, &models.Session{
			UserID: u.ID, TokenHash: string(rune('a' + i)), CreatedAt: t0, ExpiresAt: t0.Add(exp),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	n, err := sessions.DeleteExpired(ctx, t0.Add(2*time.Minute))
	if err != nil || n != 2 {
		t.Fatalf("DeleteExpired = (%d, %v), want (2, nil)", n, err)
	}
	if count, _ := sessions.CountByUser(ctx, u.ID); count != 1 {
		t.Errorf("quedan %d sesiones, se esperaba 1", count)
	}
}

func TestSessionsDeletedWithUser(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	users, sessions := NewUserRepository(db), NewSessionRepository(db)
	u := createUser(t, users, "ana@x.test", models.RoleCustomer)
	if err := sessions.Create(ctx, &models.Session{UserID: u.ID, TokenHash: "h", CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, u.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := sessions.CountByUser(ctx, u.ID); n != 0 {
		t.Errorf("las sesiones deben borrarse en cascada, quedan %d", n)
	}
}

func newReset(userID int64, hash string) *models.PasswordReset {
	return &models.PasswordReset{UserID: userID, CodeHash: hash, CreatedAt: t0, ExpiresAt: t0.Add(15 * time.Minute)}
}

func TestPasswordResetReplaceKeepsOnlyLatest(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	users, resets := NewUserRepository(db), NewPasswordResetRepository(db)
	u := createUser(t, users, "ana@x.test", models.RoleCustomer)
	other := createUser(t, users, "otro@x.test", models.RoleCustomer)

	first, second, otherReset := newReset(u.ID, "uno"), newReset(u.ID, "dos"), newReset(other.ID, "ajeno")
	for _, r := range []*models.PasswordReset{first, otherReset, second} {
		if err := resets.Replace(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	got, err := resets.FindActiveByUser(ctx, u.ID, t0)
	if err != nil {
		t.Fatal(err)
	}
	if got.CodeHash != "dos" || got.ID != second.ID || got.Attempts != 0 || got.UsedAt != nil {
		t.Errorf("código activo inesperado: %+v", got)
	}
	if !got.ExpiresAt.Equal(t0.Add(15 * time.Minute)) {
		t.Errorf("ExpiresAt = %v", got.ExpiresAt)
	}
	// El código del otro usuario no se tocó.
	if o, err := resets.FindActiveByUser(ctx, other.ID, t0); err != nil || o.CodeHash != "ajeno" {
		t.Errorf("código del otro usuario: (%+v, %v)", o, err)
	}
}

func TestPasswordResetExpiry(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	users, resets := NewUserRepository(db), NewPasswordResetRepository(db)
	u := createUser(t, users, "ana@x.test", models.RoleCustomer)
	if err := resets.Replace(ctx, newReset(u.ID, "h")); err != nil {
		t.Fatal(err)
	}
	if _, err := resets.FindActiveByUser(ctx, u.ID, t0.Add(14*time.Minute)); err != nil {
		t.Errorf("antes de expirar: %v", err)
	}
	if _, err := resets.FindActiveByUser(ctx, u.ID, t0.Add(15*time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Errorf("al expirar: got %v, want ErrNotFound", err)
	}
}

func TestPasswordResetConsumeAttemptLimit(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	users, resets := NewUserRepository(db), NewPasswordResetRepository(db)
	u := createUser(t, users, "ana@x.test", models.RoleCustomer)
	r := newReset(u.ID, "h")
	if err := resets.Replace(ctx, r); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 3; i++ {
		ok, err := resets.ConsumeAttempt(ctx, r.ID, 3)
		if err != nil || !ok {
			t.Fatalf("intento %d: (%v, %v), se esperaba (true, nil)", i, ok, err)
		}
	}
	if ok, err := resets.ConsumeAttempt(ctx, r.ID, 3); err != nil || ok {
		t.Errorf("intento 4: (%v, %v), se esperaba (false, nil)", ok, err)
	}
	got, _ := resets.FindActiveByUser(ctx, u.ID, t0)
	if got.Attempts != 3 {
		t.Errorf("Attempts = %d, want 3", got.Attempts)
	}
	if ok, _ := resets.ConsumeAttempt(ctx, 9999, 3); ok {
		t.Error("un código inexistente no admite intentos")
	}
}

func TestPasswordResetCompleteIsAtomicAndSingleUse(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	users, sessions, resets := NewUserRepository(db), NewSessionRepository(db), NewPasswordResetRepository(db)
	u := createUser(t, users, "ana@x.test", models.RoleCustomer)
	other := createUser(t, users, "otro@x.test", models.RoleCustomer)
	for i, uid := range []int64{u.ID, u.ID, other.ID} {
		err := sessions.Create(ctx, &models.Session{
			UserID: uid, TokenHash: string(rune('a' + i)), CreatedAt: t0, ExpiresAt: t0.Add(time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	r := newReset(u.ID, "h")
	if err := resets.Replace(ctx, r); err != nil {
		t.Fatal(err)
	}

	if err := resets.Complete(ctx, r.ID, u.ID, "nuevo-hash", t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	updated, _ := users.FindByID(ctx, u.ID)
	if updated.PasswordHash != "nuevo-hash" {
		t.Errorf("la contraseña no se actualizó: %q", updated.PasswordHash)
	}
	if n, _ := sessions.CountByUser(ctx, u.ID); n != 0 {
		t.Errorf("las sesiones del usuario deben revocarse, quedan %d", n)
	}
	if n, _ := sessions.CountByUser(ctx, other.ID); n != 1 {
		t.Errorf("las sesiones de otro usuario no deben tocarse, hay %d", n)
	}
	if _, err := resets.FindActiveByUser(ctx, u.ID, t0.Add(time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Errorf("el código usado no debe seguir activo: %v", err)
	}

	// Segundo uso: falla y no vuelve a cambiar nada.
	if err := resets.Complete(ctx, r.ID, u.ID, "otro-hash", t0.Add(2*time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Errorf("segundo uso: got %v, want ErrNotFound", err)
	}
	again, _ := users.FindByID(ctx, u.ID)
	if again.PasswordHash != "nuevo-hash" {
		t.Errorf("el segundo uso cambió la contraseña: %q", again.PasswordHash)
	}
}

func TestPasswordResetCompleteRejectsExpiredAndLeavesDataUntouched(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	users, sessions, resets := NewUserRepository(db), NewSessionRepository(db), NewPasswordResetRepository(db)
	u := createUser(t, users, "ana@x.test", models.RoleCustomer)
	if err := sessions.Create(ctx, &models.Session{UserID: u.ID, TokenHash: "s", CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	r := newReset(u.ID, "h")
	if err := resets.Replace(ctx, r); err != nil {
		t.Fatal(err)
	}

	if err := resets.Complete(ctx, r.ID, u.ID, "nuevo", t0.Add(16*time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
	same, _ := users.FindByID(ctx, u.ID)
	if same.PasswordHash != "hash-ana@x.test" {
		t.Error("un código expirado cambió la contraseña")
	}
	if n, _ := sessions.CountByUser(ctx, u.ID); n != 1 {
		t.Error("un código expirado revocó las sesiones")
	}
}

func TestPasswordResetCompleteRejectsWrongUser(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	users, resets := NewUserRepository(db), NewPasswordResetRepository(db)
	u := createUser(t, users, "ana@x.test", models.RoleCustomer)
	other := createUser(t, users, "otro@x.test", models.RoleCustomer)
	r := newReset(u.ID, "h")
	if err := resets.Replace(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := resets.Complete(ctx, r.ID, other.ID, "nuevo", t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}
