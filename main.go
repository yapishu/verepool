package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

const localAddress = "127.0.0.1:8060"

func run(args []string) error {
	action := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = args[0]
		args = args[1:]
	}
	f := flag.NewFlagSet(action, flag.ContinueOnError)
	dbPath := f.String("db", "data/vere.db", "SQLite file")
	addr := f.String("addr", "", "listen address (default :8060, loopback in development)")
	dev := f.Bool("dev", false, "loopback-only demo identities (never public)")
	name := f.String("name", "", "contributor display name")
	role := f.String("role", "contributor", "admin, contributor, reviewer, verifier, machine")
	out := f.String("out", "", "write generated credential to a private file")
	userID := f.String("user", "", "user ID to revoke")
	base := f.String("url", "http://"+localAddress, "server URL")
	file := f.String("file", "", "file to upload")
	attempt := f.String("attempt", "", "attempt ID for packet")
	key := f.String("key", "", "stable retry key for command")
	if err := f.Parse(args); err != nil {
		return err
	}
	if oneOf(action, "request", "state", "upload", "packet") {
		return client(action, *base, *file, *attempt, *key)
	}
	store, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer store.db.Close()
	if err = store.init(); err != nil {
		return err
	}
	switch action {
	case "token":
		return issueOperatorToken(store, *name, *role, *out)
	case "revoke":
		if *userID == "" {
			return fmt.Errorf("-user is required")
		}
		_, err = store.db.Exec(`UPDATE credentials SET revoked=1 WHERE user_id=?`, *userID)
		return err
	case "serve":
		if *addr == "" {
			*addr = ":8060"
			if *dev {
				*addr = localAddress
			}
		}
		if *dev && !localHost(*addr) {
			return fmt.Errorf("-dev requires a loopback listen address")
		}
		if *dev {
			if err = store.devUsers(); err != nil {
				return err
			}
		}
		var openEnrollment bool
		if value := os.Getenv("VEREPOOL_OPEN_ENROLLMENT"); value != "" {
			openEnrollment, err = strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("VEREPOOL_OPEN_ENROLLMENT must be true or false")
			}
		}
		server := &http.Server{Addr: *addr, Handler: (&Server{store: store, dev: *dev, openEnrollment: openEnrollment}).handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		go func() {
			<-ctx.Done()
			deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = server.Shutdown(deadline)
		}()
		log.Printf("verepool: http://%s (SQLite: %s; development identities: %v)", *addr, *dbPath, *dev)
		err = server.ListenAndServe()
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	default:
		return fmt.Errorf("unknown command %q; use serve, token, revoke, request, state, packet or upload", action)
	}
}
func issueOperatorToken(store *Store, name, role, path string) error {
	token := id("vp_")
	if path != "" {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		if _, err = file.WriteString(token + "\n"); err == nil {
			err = file.Sync()
		}
		closeErr := file.Close()
		if err = errors.Join(err, closeErr); err != nil {
			return errors.Join(err, os.Remove(path))
		}
	}
	u, err := store.issueCredential(name, role, token, true)
	if err != nil {
		if path != "" {
			return errors.Join(err, os.Remove(path))
		}
		return err
	}
	if path != "" {
		_, err = fmt.Printf("Credential for %s (%s) saved to %s\n", u.Name, u.ID, path)
	} else {
		_, err = fmt.Println(token)
	}
	return err
}

func client(action, base, file, attempt, key string) error {
	token := os.Getenv("VEREPOOL_TOKEN")
	if token == "" {
		return fmt.Errorf("set VEREPOOL_TOKEN to a scoped credential")
	}
	method := "GET"
	path := "/api/v1/state"
	var body []byte
	var err error
	switch action {
	case "request":
		method = "POST"
		path = "/api/v1/commands"
		body, err = io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
		if err != nil {
			return err
		}
		if !json.Valid(body) {
			return fmt.Errorf("stdin must contain a JSON command")
		}
		if key == "" {
			key = id("cmd_")
			fmt.Fprintln(os.Stderr, "Retry key:", key)
		}
	case "upload":
		method = "POST"
		path = "/api/v1/artifacts"
		body, err = os.ReadFile(file)
		if err != nil {
			return err
		}
		if len(body) > 4<<20 {
			return fmt.Errorf("artifact exceeds 4 MiB")
		}
	case "packet":
		if attempt == "" {
			return fmt.Errorf("-attempt required")
		}
		path = "/api/v1/attempts/" + attempt + "/packet"
	}
	req, err := http.NewRequest(method, strings.TrimRight(base, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if action == "upload" {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	c := http.Client{Timeout: 30 * time.Second}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, err = io.Copy(os.Stdout, res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode >= 400 {
		return fmt.Errorf("server returned %s", res.Status)
	}
	return nil
}
