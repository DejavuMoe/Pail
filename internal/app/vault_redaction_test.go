package app

import (
	"strings"
	"testing"
)

// The vault's master password is redacted while an operation handles it, and
// is no longer in the process-wide list once the vault is locked: it must not
// be kept for as long as the app runs.
func TestVaultMasterPasswordIsNotKeptByTheRedactor(t *testing.T) {
	const pw = "master-pw-for-the-redaction-test"
	s := newTestService(t, nil)
	if err := s.SetSecretBackend(testCtx(t), SecretBackendVault, pw); err != nil {
		t.Fatal(err)
	}
	s.LockVault()
	if err := s.UnlockVault(pw); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangeVaultPassword(pw, pw+"-new"); err != nil {
		t.Fatal(err)
	}
	s.LockVault()
	for _, v := range []string{pw, pw + "-new"} {
		if got := redact("password manager said " + v + " twice"); !strings.Contains(got, v) {
			t.Errorf("the locked vault's password is still redacted: %q", got)
		}
		lgSecretVals.RLock()
		held, listed := lgSecretVals.held[v], false
		for _, x := range lgSecretVals.list {
			listed = listed || x == v
		}
		lgSecretVals.RUnlock()
		if held != 0 || listed {
			t.Errorf("the redactor keeps the vault password: held %d, listed %t", held, listed)
		}
	}
	// A wrong password typed at the lock screen is not kept either.
	const wrong = "not-the-master-password"
	if err := s.UnlockVault(wrong); err == nil {
		t.Fatal("a wrong password unlocked the vault")
	}
	if got := redact("typed " + wrong); !strings.Contains(got, wrong) {
		t.Errorf("a wrong password is kept by the redactor: %q", got)
	}
}

func TestHoldSecretRedactsOnlyWhileHeld(t *testing.T) {
	const v = "held-secret-value"
	if got := redact("x " + v); got != "x "+v {
		t.Fatalf("redacted before it was held: %q", got)
	}
	r1, r2 := lgHoldSecret(v), lgHoldSecret(v)
	if got := redact("x " + v); got != "x "+redacted {
		t.Fatalf("not redacted while held: %q", got)
	}
	r1()
	r1() // a second release of the same hold counts for nothing
	if got := redact("x " + v); got != "x "+redacted {
		t.Fatalf("released by another hold's release: %q", got)
	}
	r2()
	if got := redact("x " + v); got != "x "+v {
		t.Fatalf("still redacted after every release: %q", got)
	}
	// A value registered for good stays so through a hold and its release.
	const kept = "registered-for-good"
	lgAddSecret(kept)
	lgHoldSecret(kept)()
	if got := redact(kept); got != redacted {
		t.Fatalf("a registered secret was released: %q", got)
	}
	if got := lgHoldSecret("short"); got == nil {
		t.Fatal("no release function")
	} else {
		got()
	}
}
