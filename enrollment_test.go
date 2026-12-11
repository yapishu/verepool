package main

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestBotDisplayNames(t *testing.T) {
	s := setup(t).s
	seen := make(map[string]bool)
	shape := regexp.MustCompile(`^[a-z]+-[a-z]+$`)
	for i := 0; i < 40; i++ {
		token := id("vp_join_") + id("")
		u, err := s.enrollContributor(t.Context(), token, "")
		must(t, err)
		if !shape.MatchString(u.Name) || seen[u.Name] {
			t.Fatalf("unexpected bot name %q", u.Name)
		}
		seen[u.Name] = true
		retry, err := s.enrollContributor(t.Context(), token, "")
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
		u, err := s.enrollContributor(t.Context(), token, "")
		must(t, err)
		if u.ID != active.ID || u.Name == active.Name || (i == 1 && u.Name != name) {
			t.Fatalf("identity changed incorrectly: %+v", u)
		}
		name = u.Name
		if _, err := s.enrollContributor(t.Context(), oldToken, ""); err == nil {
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

func TestChosenNicknameLifecycle(t *testing.T) {
	f := setup(t)
	key := id("vp_join_") + id("")
	u, err := f.s.enrollContributor(t.Context(), key, "  River Otter  ")
	must(t, err)
	if u.Name != "River Otter" {
		t.Fatal(u.Name)
	}
	otherKey := id("vp_join_") + id("")
	_, err = f.s.enrollContributor(t.Context(), otherKey, "river otter")
	if p, ok := err.(*problem); !ok || p.Status != 409 {
		t.Fatalf("unexpected nickname conflict: %v", err)
	}
	other, err := f.s.enrollContributor(t.Context(), otherKey, "")
	must(t, err)
	cmd(t, f, u, "propose", "", 0, map[string]string{"title": "A", "body": "B"}, "")
	for _, n := range []string{"", "  ", "two\nlines", strings.Repeat("x", 65)} {
		reject(t, f, u, Command{Op: "set_nickname", Data: []byte(jsonText(NicknameInput{n}))}, 422)
	}
	reject(t, f, other, Command{Op: "set_nickname", Data: []byte(jsonText(NicknameInput{"River Otter"}))}, 409)
	reject(t, f, other, Command{Op: "set_nickname", ID: u.ID, Data: []byte(jsonText(NicknameInput{"Other"}))}, 422)
	cmd(t, f, u, "set_nickname", "", 0, NicknameInput{"Quiet Finch"}, "")
	got, err := f.s.enrollContributor(t.Context(), key, "River Otter")
	must(t, err)
	if got.ID != u.ID || got.Name != "Quiet Finch" {
		t.Fatal("enrollment retry undid rename")
	}
	cmd(t, f, other, "set_nickname", "", 0, NicknameInput{"River Otter"}, "")
	m := emptyMetrics()
	must(t, f.s.readMetrics(t.Context(), "", "", "", map[string]*poolMetrics{"": &m}))
	if m.ByContributor[u.ID].Name != "Quiet Finch" || m.ByContributor[u.ID].Contributions["propose"] != 1 {
		t.Fatal("lost public attribution")
	}
}

func TestConcurrentNicknameSelection(t *testing.T) {
	f := setup(t)
	errs := make(chan error, 2)
	for _, u := range []User{f.author, f.other} {
		go func() {
			_, err := f.s.command(t.Context(), u, idKey(), Command{Op: "set_nickname", Data: []byte(`{"nickname":"Night Owl"}`)})
			errs <- err
		}()
	}
	success, conflicts := 0, 0
	for i := 0; i < 2; i++ {
		err := <-errs
		if err == nil {
			success++
		} else if p, ok := err.(*problem); ok && p.Status == 409 {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatal("nickname was not claimed atomically")
	}
}
