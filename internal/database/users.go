package database

import (
	"time"

	"github.com/google/uuid"
)

// User is a registered member.
type User struct {
	ID           int64
	Email        string
	Username     string
	PasswordHash string
}

// CreateUser adds a user. It returns ErrEmailTaken or ErrUsernameTaken when
// either is already in use, ignoring case.
func (s *Store) CreateUser(email, username, passwordHash string) (int64, error) {
	res, err := s.db.Exec(
		`INSERT INTO users (email, username, password_hash, created_at) VALUES (?, ?, ?, ?)`,
		email, username, passwordHash, time.Now().Unix())
	if err != nil {
		return 0, translate(err)
	}
	return res.LastInsertId()
}

// UserByEmail returns ErrNotFound when no user has that email.
func (s *Store) UserByEmail(email string) (*User, error) {
	return s.scanUser(`SELECT id, email, username, password_hash FROM users WHERE email = ?`, email)
}

// UserBySession returns the owner of an unexpired session, or ErrNotFound.
func (s *Store) UserBySession(sessionID string) (*User, error) {
	return s.scanUser(`
		SELECT u.id, u.email, u.username, u.password_hash
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = ? AND s.expires_at > ?`, sessionID, time.Now().Unix())
}

func (s *Store) scanUser(query string, args ...any) (*User, error) {
	var u User
	err := s.db.QueryRow(query, args...).Scan(&u.ID, &u.Email, &u.Username, &u.PasswordHash)
	if err != nil {
		return nil, translate(err)
	}
	return &u, nil
}

// CreateSession opens a session for the user, ending any they already had,
// and returns its ID.
func (s *Store) CreateSession(userID int64, expires time.Time) (string, error) {
	id, err := uuid.NewRandom()
	if err != nil {
		return "", err
	}
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, time.Now().Unix()); err != nil {
		return "", err
	}
	_, err = s.db.Exec(`
		INSERT INTO sessions (id, user_id, expires_at) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET id = excluded.id, expires_at = excluded.expires_at`,
		id.String(), userID, expires.Unix())
	if err != nil {
		return "", translate(err)
	}
	return id.String(), nil
}

// DeleteSession ends a session. Ending an unknown session is not an error.
func (s *Store) DeleteSession(id string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE id = ?`, id)
	return err
}
