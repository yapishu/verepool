package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOperatorTokenRetry(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "pool.db")
	s, err := openStore(db)
	must(t, err)
	defer s.db.Close()
	must(t, s.init())
	issue := func(name, role, path string) error {
		return run([]string{"token", "-db", db, "-name", name, "-role", role, "-out", path})
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		must(t, err)
		return strings.TrimSpace(string(data))
	}

	curatorFile := filepath.Join(dir, "curator.token")
	must(t, issue("curator", "admin", curatorFile))
	curatorToken := read(curatorFile)
	if err := issue("sarlev", "admin", curatorFile); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected file collision, got %v", err)
	}
	var count int
	must(t, s.db.QueryRow("SELECT count(*) FROM users WHERE name='sarlev'").Scan(&count))
	if count != 0 || read(curatorFile) != curatorToken {
		t.Fatal("file collision changed the identities or the existing file")
	}

	// An identity can exist even when the operator does not have its credential.
	sarlev, firstToken, err := s.addUser("sarlev", "admin")
	must(t, err)
	sarlevFile := filepath.Join(dir, "sarlev.token")
	if err := issue("sarlev", "contributor", sarlevFile); err == nil {
		t.Fatal("existing role mismatch accepted")
	}
	if _, err := os.Stat(sarlevFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed issuance left an output file")
	}
	must(t, issue("sarlev", "admin", sarlevFile))
	nextToken := read(sarlevFile)
	if nextToken == firstToken {
		t.Fatal("expected a fresh token")
	}
	for _, token := range []string{firstToken, nextToken} {
		u, err := s.authenticate(token)
		must(t, err)
		if u != sarlev {
			t.Fatal("token belongs to the wrong identity")
		}
	}
	if u, err := s.authenticate(curatorToken); err != nil || u.Name != "curator" {
		t.Fatal("curator credential is invalid")
	}
	if _, _, err := s.addUser("sarlev", "admin"); err == nil {
		t.Fatal("agent provisioning reused an existing identity")
	}
}
