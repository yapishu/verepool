package main

import (
	"context"
	"database/sql"
	"math/rand/v2"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var adjectives = strings.Fields("amber bashful brisk bronze calm careful clever coral curious dapper daring dusky eager emerald fleet friendly gentle golden hardy hazel keen lively lunar mellow nimble patient peppery quiet russet silver sleepy snowy solar spry steady swift tawny watchful wild witty")
var animals = strings.Fields("auk badger bat bear beaver bison bobcat capybara caracal chamois chipmunk civet condor crane crow deer dolphin dormouse dove egret falcon finch fox gecko heron ibis iguana kestrel kiwi koala lark lemur leopard lynx magpie marmot mink moth newt ocelot orca otter owl panda pangolin puffin quail raven robin seal shrew skink squid stoat swan tapir tern turtle vole walrus weasel wren yak")

type NicknameInput struct {
	Nickname string `json:"nickname" jsonschema:"Public display name chosen by the owner."`
}

// Names are checked while holding the same write transaction as registration or rename.
func claimNickname(tx *sql.Tx, raw, ownID string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return "", invalid("choose a public nickname of 1 to 64 printable characters")
	}
	var taken bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM users WHERE name=? COLLATE NOCASE AND id!=?)", name, ownID).Scan(&taken); err != nil {
		return "", err
	}
	if taken {
		return "", conflict("nickname is taken")
	}
	return name, nil
}

// The enclosing immediate transaction reserves a free name until the user row is written.
func availableBotName(tx *sql.Tx) (string, error) {
	pairs := len(adjectives) * len(animals)
	start := rand.IntN(pairs)
	for i := 0; ; i++ {
		index := (start + i) % pairs
		name := adjectives[index/len(animals)] + "-" + animals[index%len(animals)]
		if i >= pairs {
			name += "-" + strconv.Itoa(1+i/pairs)
		}
		var taken bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM users WHERE name=? COLLATE NOCASE)", name).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			return name, nil
		}
	}
}

func (s *Store) enrollContributor(ctx context.Context, token, nickname string) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	hash := digest([]byte(token))
	var u User
	var revoked bool
	err = tx.QueryRow(`SELECT u.id,u.name,u.role,c.revoked FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.hash=?`, hash).Scan(&u.ID, &u.Name, &u.Role, &revoked)
	if err == nil {
		if revoked {
			return User{}, forbidden()
		}
		return u, nil
	}
	if err != sql.ErrNoRows {
		return User{}, err
	}
	var name string
	if nickname == "" {
		name, err = availableBotName(tx)
	} else {
		name, err = claimNickname(tx, nickname, "")
	}
	if err != nil {
		return User{}, err
	}
	u = User{ID: id("u_"), Name: name, Role: "contributor"}
	if _, err = tx.Exec("INSERT INTO users(id,name,role) VALUES (?,?,?)", u.ID, u.Name, u.Role); err != nil {
		return User{}, err
	}
	if _, err = tx.Exec("INSERT INTO credentials(hash,user_id) VALUES (?,?)", hash, u.ID); err != nil {
		return User{}, err
	}
	return u, tx.Commit()
}

// The generated name in schema version 2 matches the prefix of the enrollment
// credential hash. This distinguishes it from an operator-chosen display name.
func migrateBotNames(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version >= 3 {
		return err
	}
	rows, err := tx.Query(`SELECT DISTINCT u.id FROM users u JOIN credentials c ON c.user_id=u.id
		WHERE u.role='contributor' AND u.name='bot-'||substr(c.hash,1,20)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		name, err := availableBotName(tx)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE users SET name=? WHERE id=?", name, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("PRAGMA user_version=3"); err != nil {
		return err
	}
	return tx.Commit()
}
