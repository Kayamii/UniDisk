package auth

import "testing"

func TestSessionTokenRoundTrip(t *testing.T) {
	tm, err := NewTokenManager("test-secret")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := tm.Issue(42)
	if err != nil {
		t.Fatal(err)
	}
	id, err := tm.Validate(tok)
	if err != nil {
		t.Fatalf("Validate(session token): %v", err)
	}
	if id != 42 {
		t.Fatalf("Validate returned user %d, want 42", id)
	}
}

// An OAuth state token is signed with the same secret but must never be
// accepted as a session token: it travels through the provider's redirect URL
// and so is far more exposed than a session.
func TestStateTokenIsNotASession(t *testing.T) {
	tm, err := NewTokenManager("test-secret")
	if err != nil {
		t.Fatal(err)
	}
	state, err := tm.IssueState(42)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tm.Validate(state); err == nil {
		t.Fatal("Validate accepted an OAuth state token as a session")
	}
	// It must still work for its real purpose.
	if id, err := tm.ValidateState(state); err != nil || id != 42 {
		t.Fatalf("ValidateState = %d, %v; want 42, nil", id, err)
	}
}

func TestSessionTokenIsNotAState(t *testing.T) {
	tm, err := NewTokenManager("test-secret")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := tm.Issue(42)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tm.ValidateState(tok); err == nil {
		t.Fatal("ValidateState accepted a session token")
	}
}

func TestTokenFromOtherSecretRejected(t *testing.T) {
	a, _ := NewTokenManager("secret-a")
	b, _ := NewTokenManager("secret-b")
	tok, err := a.Issue(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Validate(tok); err == nil {
		t.Fatal("token signed with a different secret was accepted")
	}
}
