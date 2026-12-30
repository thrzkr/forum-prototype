package server

import (
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"forum/internal/database"
)

const (
	sessionCookie   = "session"
	sessionLifetime = 24 * time.Hour

	minPassword = 8
	maxPassword = 72 // bcrypt cannot hash more bytes than this
)

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,20}$`)

// authForm holds the register and login forms, for redisplay after an error.
type authForm struct {
	Email    string
	Username string
	Next     string
	Error    string            // about the form as a whole
	Errors   map[string]string // by field name
}

func (s *Server) registerForm(w http.ResponseWriter, r *http.Request) {
	s.showAuthForm(w, r, "register", "Create an account")
}

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	s.showAuthForm(w, r, "login", "Log in")
}

func (s *Server) showAuthForm(w http.ResponseWriter, r *http.Request, page, title string) {
	next := localPath(r.FormValue("next"))
	if currentUser(r) != nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, page, title, authForm{Next: next})
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	password := r.PostFormValue("password")
	form := authForm{
		Email:    strings.TrimSpace(r.PostFormValue("email")),
		Username: strings.TrimSpace(r.PostFormValue("username")),
		Next:     localPath(r.PostFormValue("next")),
		Errors:   map[string]string{},
	}
	if !validEmail(form.Email) {
		form.Errors["email"] = "Enter a valid email address, like name@example.com."
	}
	if !usernamePattern.MatchString(form.Username) {
		form.Errors["username"] = "Use 3 to 20 letters, digits, hyphens or underscores."
	}
	switch {
	case len(password) < minPassword:
		form.Errors["password"] = "Use at least 8 characters."
	case len(password) > maxPassword:
		form.Errors["password"] = "That password is too long. Use at most 72 characters."
	}
	status := http.StatusBadRequest
	if len(form.Errors) == 0 {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		userID, err := s.store.CreateUser(form.Email, form.Username, string(hash))
		switch {
		case err == nil:
			s.startSession(w, r, userID, form.Next)
			return
		case errors.Is(err, database.ErrEmailTaken):
			form.Errors["email"] = "This email is already registered. Try logging in instead."
		case errors.Is(err, database.ErrUsernameTaken):
			form.Errors["username"] = "This username is taken. Pick another one."
		default:
			s.internalError(w, r, err)
			return
		}
		status = http.StatusConflict
	}
	s.render(w, r, status, "register", "Create an account", form)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	form := authForm{
		Email: strings.TrimSpace(r.PostFormValue("email")),
		Next:  localPath(r.PostFormValue("next")),
	}
	password := r.PostFormValue("password")
	if form.Email == "" || password == "" {
		form.Error = "Enter both your email and your password."
		s.render(w, r, http.StatusBadRequest, "login", "Log in", form)
		return
	}
	user, err := s.store.UserByEmail(form.Email)
	if err != nil && !errors.Is(err, database.ErrNotFound) {
		s.internalError(w, r, err)
		return
	}
	// The same message for both cases avoids revealing who has an account.
	if err != nil || bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		form.Error = "That email and password do not match an account."
		s.render(w, r, http.StatusUnauthorized, "login", "Log in", form)
		return
	}
	s.startSession(w, r, user.ID, form.Next)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		if err := s.store.DeleteSession(cookie.Value); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	clearSessionCookie(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// startSession logs the user in, ending their session in any other browser.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, userID int64, next string) {
	expires := time.Now().Add(sessionLifetime)
	id, err := s.store.CreateSession(userID, expires)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    id,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true})
}

func validEmail(email string) bool {
	addr, err := mail.ParseAddress(email)
	return err == nil && addr.Address == email && len(email) <= 254
}

// localPath returns next if it is a path on this site and "/" otherwise, so
// that a crafted login link cannot send people to another website.
func localPath(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n\t") {
		return "/"
	}
	return next
}
