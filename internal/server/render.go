package server

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"time"

	"forum/internal/database"
	"forum/web"
)

const internalErrorMessage = "Something went wrong on our side. Please try again in a moment."

type pages map[string]*template.Template

// view is what every template receives.
type view struct {
	Title string
	User  *database.User
	Data  any
}

// parsePages compiles each page together with the shared layout.
func parsePages() (pages, error) {
	parsed := pages{}
	for _, name := range []string{"home", "post", "new_post", "login", "register", "error"} {
		t, err := template.New("layout.html").
			Funcs(template.FuncMap{"ago": ago, "count": count}).
			ParseFS(web.Files, "templates/layout.html", "templates/"+name+".html")
		if err != nil {
			return nil, fmt.Errorf("parse %s page: %w", name, err)
		}
		parsed[name] = t
	}
	return parsed, nil
}

// render writes a page. It renders to a buffer first so that a template error
// cannot leave the visitor with half a page.
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name, title string, data any) {
	var buf bytes.Buffer
	if err := s.pages[name].Execute(&buf, view{Title: title, User: currentUser(r), Data: data}); err != nil {
		log.Printf("render %s: %v", name, err)
		http.Error(w, internalErrorMessage, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store") // pages differ per user
	w.WriteHeader(status)
	if _, err := buf.WriteTo(w); err != nil {
		log.Printf("write response: %v", err)
	}
}

// fail shows the error page.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, status int, message string) {
	s.render(w, r, status, "error", http.StatusText(status), struct {
		Status  int
		Message string
	}{status, message})
}

// internalError logs err and shows a 500 page that does not reveal it.
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
	s.fail(w, r, http.StatusInternalServerError, internalErrorMessage)
}

// storeError shows a 404 page for database.ErrNotFound and a 500 otherwise.
func (s *Server) storeError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, database.ErrNotFound) {
		s.fail(w, r, http.StatusNotFound, "This post or comment does not exist.")
		return
	}
	s.internalError(w, r, err)
}

// parseForm reads the submitted form, reporting whether it succeeded. On
// failure it has already written the response.
func (s *Server) parseForm(w http.ResponseWriter, r *http.Request) bool {
	err := r.ParseForm()
	if err == nil {
		return true
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		s.fail(w, r, http.StatusRequestEntityTooLarge, "That is too much text to send at once.")
	} else {
		s.fail(w, r, http.StatusBadRequest, "The form could not be read.")
	}
	return false
}

// ago describes how long ago t was.
func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	default:
		return t.Format("2 Jan 2006")
	}
}

// count formats n with the right form of a noun: "1 comment", "2 comments".
func count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}
