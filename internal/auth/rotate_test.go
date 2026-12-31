package auth

import (
	"context"
	"testing"
	"time"
)

func testRotation(s *Store, token string, grace time.Duration) (*User, bool, RefreshOutcome, error) {
	r, err := s.RotateRefreshToken(context.Background(), RefreshRequest{Token: token, Grace: grace}, NewTokenManager(make([]byte, 32), time.Minute))
	return r.Pair.User, r.Remember, r.Outcome, err
}

func TestRotateRefreshToken_Rotated(t *testing.T) {
	s := newTestStore(t)
	uid, _ := s.CreateUser(context.Background(), "bob", "pass", RoleUser)
	tok, _ := s.CreateRefreshToken(context.Background(), uid, SessionOptions{TTL: time.Hour, UserAgent: "ua", IP: "ip"})

	u, _, outcome, err := testRotation(s, tok, 30*time.Second)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if outcome != RefreshRotated {
		t.Fatalf("outcome = %d, want RefreshRotated", outcome)
	}
	if u == nil || u.ID != uid {
		t.Error("should return the owning user")
	}
}

func TestRotateRefreshToken_GraceReissueOnConcurrent(t *testing.T) {
	s := newTestStore(t)
	uid, err := s.CreateUser(t.Context(), "bob", "pass", RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := s.CreateRefreshToken(t.Context(), uid, SessionOptions{Remember: true})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan Rotation, 2)
	tm := NewTokenManager(make([]byte, 32), time.Minute)
	for range 2 {
		go func() {
			<-start
			r, err := s.RotateRefreshToken(t.Context(), RefreshRequest{Token: tok, Grace: 30 * time.Second}, tm)
			if err != nil {
				t.Error(err)
			}
			results <- r
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.Outcome == RefreshGraceReissue {
		first, second = second, first
	}
	if first.Outcome != RefreshRotated || second.Outcome != RefreshGraceReissue || first.Pair.Refresh == second.Pair.Refresh {
		t.Fatalf("concurrent outcomes: %v, %v", first.Outcome, second.Outcome)
	}
	sessions, err := s.ListSessions(t.Context(), uid, tok)
	if err != nil || len(sessions) != 2 || !sessions[0].Remember || !sessions[1].Remember {
		t.Fatal("both tabs must stay signed in")
	}
}

func TestRotateRefreshToken_ReuseAfterGrace(t *testing.T) {
	s := newTestStore(t)
	uid, _ := s.CreateUser(context.Background(), "bob", "pass", RoleUser)
	tok, _ := s.CreateRefreshToken(context.Background(), uid, SessionOptions{TTL: time.Hour, UserAgent: "ua", IP: "ip"})

	if _, _, o1, _ := testRotation(s, tok, 30*time.Second); o1 != RefreshRotated {
		t.Fatalf("first = %d", o1)
	}
	// grace=0 → any prior consume is "after the window" → reuse (theft).
	_, _, o2, _ := testRotation(s, tok, 0)
	if o2 != RefreshReuse {
		t.Errorf("replay past grace = %d, want RefreshReuse", o2)
	}
}

func TestRotateRefreshToken_Invalid(t *testing.T) {
	s := newTestStore(t)
	if _, _, o, _ := testRotation(s, "nope", 30*time.Second); o != RefreshInvalid {
		t.Errorf("unknown token = %d, want RefreshInvalid", o)
	}
	// Expired token → invalid.
	uid, _ := s.CreateUser(context.Background(), "bob", "pass", RoleUser)
	expired, _ := s.CreateRefreshToken(context.Background(), uid, SessionOptions{TTL: -time.Hour, UserAgent: "ua", IP: "ip"})
	if _, _, o, _ := testRotation(s, expired, 30*time.Second); o != RefreshInvalid {
		t.Errorf("expired token = %d, want RefreshInvalid", o)
	}
}

func TestConsumedTokenHiddenFromSessions(t *testing.T) {
	s := newTestStore(t)
	uid, _ := s.CreateUser(context.Background(), "bob", "pass", RoleUser)
	tok, _ := s.CreateRefreshToken(context.Background(), uid, SessionOptions{TTL: time.Hour, UserAgent: "ua", IP: "ip"})

	sessions, _ := s.ListSessions(context.Background(), uid, "")
	if len(sessions) != 1 {
		t.Fatalf("active sessions = %d, want 1", len(sessions))
	}
	// Rotating consumes the token → it must drop out of the active-sessions list.
	if _, _, _, err := testRotation(s, tok, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	sessions, err := s.ListSessions(t.Context(), uid, tok)
	if err != nil || len(sessions) != 1 || sessions[0].Current {
		t.Error("only the replacement should remain active")
	}
}
