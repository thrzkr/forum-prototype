// Package server is the forum's HTTP layer: routing, sessions and pages.
package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"runtime/debug"

	"forum/internal/database"
	"forum/web"
)

// maxFormBytes fits the longest allowed post even when every character is a
// percent-encoded emoji.
const maxFormBytes = 256 << 10

// Server handles every request to the forum.
type Server struct {
	store   *database.Store
	pages   pages
	mux     *http.ServeMux
	handler http.Handler
}

// New builds the forum's HTTP handler.
func New(store *database.Store) (*Server, error) {
	pages, err := parsePages()
	if err != nil {
		return nil, err
	}
	s := &Server{store: store, pages: pages, mux: http.NewServeMux()}

	s.mux.HandleFunc("GET /{$}", s.home)
	s.mux.HandleFunc("GET /register", s.registerForm)
	s.mux.HandleFunc("POST /register", s.register)
	s.mux.HandleFunc("GET /login", s.loginForm)
	s.mux.HandleFunc("POST /login", s.login)
	s.mux.HandleFunc("POST /logout", s.logout)
	s.mux.HandleFunc("GET /posts/new", s.requireUser(s.newPostForm))
	s.mux.HandleFunc("POST /posts", s.requireUser(s.createPost))
	s.mux.HandleFunc("GET /posts/{id}", s.showPost)
	s.mux.HandleFunc("POST /posts/{id}/comments", s.requireUser(s.createComment))
	s.mux.HandleFunc("POST /posts/{id}/react", s.requireUser(s.reactToPost))
	s.mux.HandleFunc("POST /comments/{id}/react", s.requireUser(s.reactToComment))
	s.mux.HandleFunc("GET /static/{file}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, web.Files, "static/"+r.PathValue("file"))
	})

	// Rejects form submissions coming from other websites (CSRF).
	csrf := http.NewCrossOriginProtection()
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, http.StatusForbidden, "That form was submitted from another website, so it was blocked.")
	}))

	s.handler = s.recoverPanics(secureHeaders(s.loadUser(csrf.Handler(http.HandlerFunc(s.route)))))
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// route dispatches to the mux, replacing its plain-text 404 and 405 replies
// with the forum's own error page.
func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	h, pattern := s.mux.Handler(r)
	if pattern != "" {
		s.mux.ServeHTTP(w, r)
		return
	}
	probe := &statusProbe{header: w.Header(), status: http.StatusOK}
	h.ServeHTTP(probe, r)
	switch {
	case probe.status == http.StatusMethodNotAllowed:
		s.fail(w, r, probe.status, "This page does not support that kind of request.")
	case probe.status >= 400:
		s.fail(w, r, probe.status, "There is nothing at this address.")
	default: // a redirect to the cleaned-up path
		w.WriteHeader(probe.status)
	}
}

// statusProbe records a handler's status and headers and drops its body.
type statusProbe struct {
	header http.Header
	status int
}

func (p *statusProbe) Header() http.Header         { return p.header }
func (p *statusProbe) Write(b []byte) (int, error) { return len(b), nil }
func (p *statusProbe) WriteHeader(status int)      { p.status = status }

func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				log.Printf("panic: %s %s: %v\n%s", r.Method, r.URL.Path, v, debug.Stack())
				s.fail(w, r, http.StatusInternalServerError, internalErrorMessage)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

type userKey struct{}

// currentUser returns the logged-in user, or nil for guests.
func currentUser(r *http.Request) *database.User {
	u, _ := r.Context().Value(userKey{}).(*database.User)
	return u
}

// viewerID returns the logged-in user's ID, or 0 for guests.
func viewerID(r *http.Request) int64 {
	if u := currentUser(r); u != nil {
		return u.ID
	}
	return 0
}

// loadUser looks up the session cookie and remembers its user for the request.
func (s *Server) loadUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		user, err := s.store.UserBySession(cookie.Value)
		switch {
		case err == nil:
			r = r.WithContext(context.WithValue(r.Context(), userKey{}, user))
		case errors.Is(err, database.ErrNotFound): // expired, or replaced by a newer login
			clearSessionCookie(w)
		default:
			s.internalError(w, r, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireUser lets only logged-in users through to next.
func (s *Server) requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case currentUser(r) != nil:
			next(w, r)
		case r.Method == http.MethodGet || r.Method == http.MethodHead:
			redirectToLogin(w, r)
		default:
			s.fail(w, r, http.StatusUnauthorized, "You need to log in to do that. Your session may have ended.")
		}
	}
}

func redirectToLogin(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
}
