package main

import (
	"path/filepath"
	"regexp"
	"testing"
)

func TestBotDisplayNames(t *testing.T) {
	s := setup(t).s
	seen := make(map[string]bool)
	shape := regexp.MustCompile(`^[a-z]+-[a-z]+$`)
	for i := 0; i < 40; i++ {
		token := id("vp_join_") + id("")
		u, err := s.enrollContributor(t.Context(), token)
		must(t, err)
		if !shape.MatchString(u.Name) || seen[u.Name] {
			t.Fatalf("unexpected bot name %q", u.Name)
		}
		seen[u.Name] = true
		retry, err := s.enrollContributor(t.Context(), token)
		must(t, err)
		if retry != u {
			t.Fatal("enrollment retry changed identity")
		}
	}
}

func TestMigrateBotDisplayNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pool.db")
	s, err := openStore(path)
	must(t, err)
	must(t, s.init())
	old := func() (User, string) {
		token := id("vp_join_") + id("")
		u, err := s.issueCredential("bot-"+digest([]byte(token))[:20], "contributor", token, false)
		must(t, err)
		return u, token
	}
	active, token := old()
	revoked, oldToken := old()
	custom, customToken, err := s.addUser("bot-12345678901234567890", "contributor")
	must(t, err)
	_, err = s.db.Exec("UPDATE credentials SET revoked=1 WHERE user_id=?", revoked.ID)
	must(t, err)
	_, err = s.db.Exec("INSERT INTO token_usage VALUES (?,'worker-run',200,30)", active.ID)
	must(t, err)
	_, err = s.db.Exec("PRAGMA user_version=2")
	must(t, err)
	must(t, s.db.Close())
	var name string
	for i := 0; i < 2; i++ {
		s, err = openStore(path)
		must(t, err)
		u, err := s.enrollContributor(t.Context(), token)
		must(t, err)
		if u.ID != active.ID || u.Name == active.Name || (i == 1 && u.Name != name) {
			t.Fatalf("identity changed incorrectly: %+v", u)
		}
		name = u.Name
		if _, err := s.enrollContributor(t.Context(), oldToken); err == nil {
			t.Fatal("revoked key reused")
		}
		got, err := s.authenticate(customToken)
		must(t, err)
		if got != custom {
			t.Fatal("operator-issued identity changed")
		}
		var n int
		must(t, s.db.QueryRow("SELECT input_tokens FROM token_usage WHERE actor=?", u.ID).Scan(&n))
		if n != 200 {
			t.Fatal("lost usage attribution")
		}
		must(t, s.db.Close())
	}
}
