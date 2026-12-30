package server

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"forum/internal/database"
)

// browser is an HTTP client with its own cookies that does not follow redirects.
type browser struct {
	t      *testing.T
	base   string
	client *http.Client
}

type reply struct {
	status   int
	body     string
	location string
}

func newForum(t *testing.T) (*httptest.Server, *database.Store) {
	t.Helper()
	store, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	handler, err := New(store)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv, store
}

func newBrowser(t *testing.T, srv *httptest.Server) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &browser{t: t, base: srv.URL, client: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (b *browser) do(req *http.Request) reply {
	b.t.Helper()
	res, err := b.client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		b.t.Fatal(err)
	}
	return reply{res.StatusCode, string(body), res.Header.Get("Location")}
}

func (b *browser) request(method, path string, form url.Values) *http.Request {
	b.t.Helper()
	req, err := http.NewRequest(method, b.base+path, strings.NewReader(form.Encode()))
	if err != nil {
		b.t.Fatal(err)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return req
}

func (b *browser) get(path string) reply {
	b.t.Helper()
	return b.do(b.request(http.MethodGet, path, nil))
}

func (b *browser) post(path string, form url.Values) reply {
	b.t.Helper()
	return b.do(b.request(http.MethodPost, path, form))
}

func (b *browser) register(name string) {
	b.t.Helper()
	got := b.post("/register", account(name))
	if got.status != http.StatusSeeOther {
		b.t.Fatalf("register %s: status %d", name, got.status)
	}
}

func account(name string) url.Values {
	return url.Values{"email": {name + "@example.com"}, "username": {name}, "password": {"correct horse"}}
}

func (r reply) check(t *testing.T, what string, status int, contains string) {
	t.Helper()
	if r.status != status {
		t.Errorf("%s: status %d, want %d", what, r.status, status)
	}
	if !strings.Contains(r.body, contains) {
		t.Errorf("%s: page does not contain %q", what, contains)
	}
}

func TestRegisterValidation(t *testing.T) {
	t.Parallel()
	srv, _ := newForum(t)
	newBrowser(t, srv).register("ann")

	tests := []struct {
		name, field, value string
		status             int
		message            string
	}{
		{"email taken", "email", "Ann@example.com", http.StatusConflict, "already registered"},
		{"username taken", "username", "ANN", http.StatusConflict, "username is taken"},
		{"bad email", "email", "not-an-email", http.StatusBadRequest, "valid email"},
		{"email with name", "email", "Bob <bob@example.com>", http.StatusBadRequest, "valid email"},
		{"empty username", "username", "", http.StatusBadRequest, "3 to 20"},
		{"short password", "password", "short", http.StatusBadRequest, "at least 8"},
		{"long password", "password", strings.Repeat("a", 73), http.StatusBadRequest, "too long"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			form := account("bob")
			form.Set(tt.field, tt.value)
			newBrowser(t, srv).post("/register", form).check(t, tt.name, tt.status, tt.message)
		})
	}
}

func TestPasswordIsHashed(t *testing.T) {
	t.Parallel()
	srv, store := newForum(t)
	newBrowser(t, srv).register("ann")
	u, err := store.UserByEmail("ann@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u.PasswordHash, "$2a$") {
		t.Errorf("stored password is not a bcrypt hash")
	}
}

func TestLogin(t *testing.T) {
	t.Parallel()
	srv, _ := newForum(t)
	first := newBrowser(t, srv)
	first.register("ann")

	second := newBrowser(t, srv)
	form := account("ann")
	form.Set("password", "wrong password")
	second.post("/login", form).check(t, "wrong password", http.StatusUnauthorized, "do not match")
	second.post("/login", account("nobody")).check(t, "unknown email", http.StatusUnauthorized, "do not match")
	second.post("/login", nil).check(t, "empty form", http.StatusBadRequest, "Enter both")

	first.get("/").check(t, "before second login", http.StatusOK, "Log out")
	if got := second.post("/login", account("ann")); got.status != http.StatusSeeOther {
		t.Fatalf("login: status %d", got.status)
	}
	second.get("/").check(t, "second browser", http.StatusOK, "Log out")
	first.get("/").check(t, "first browser is logged out", http.StatusOK, "Log in")

	second.post("/logout", nil)
	second.get("/").check(t, "after logout", http.StatusOK, "Log in")
}

func TestLoginRedirectStaysOnSite(t *testing.T) {
	t.Parallel()
	for next, want := range map[string]string{
		"/posts/3?a=b":        "/posts/3?a=b",
		"":                    "/",
		"https://example.org": "/",
		"//example.org":       "/",
		"/\\example.org":      "/",
		"/\t/example.org":     "/",
	} {
		if got := localPath(next); got != want {
			t.Errorf("localPath(%q) = %q, want %q", next, got, want)
		}
	}
}

func TestGuestsCanOnlyRead(t *testing.T) {
	t.Parallel()
	srv, _ := newForum(t)
	ann := newBrowser(t, srv)
	ann.register("ann")
	ann.post("/posts", url.Values{"title": {"Hello"}, "body": {"World"}, "category": {"music"}})
	ann.post("/posts/1/comments", url.Values{"body": {"First comment"}})
	ann.post("/posts/1/react", url.Values{"reaction": {"like"}})

	guest := newBrowser(t, srv)
	guest.get("/").check(t, "home", http.StatusOK, "Hello")
	guest.get("/posts/1").check(t, "comment", http.StatusOK, "First comment")
	guest.get("/posts/1").check(t, "likes", http.StatusOK, "1 like<")

	for path, form := range map[string]url.Values{
		"/posts":            {"title": {"x"}, "body": {"x"}, "category": {"music"}},
		"/posts/1/comments": {"body": {"x"}},
		"/posts/1/react":    {"reaction": {"like"}},
		"/comments/1/react": {"reaction": {"like"}},
	} {
		guest.post(path, form).check(t, "POST "+path, http.StatusUnauthorized, "need to log in")
	}
	for _, path := range []string{"/posts/new", "/?filter=created", "/?filter=liked"} {
		got := guest.get(path)
		if want := "/login?next=" + url.QueryEscape(path); got.status != http.StatusSeeOther || got.location != want {
			t.Errorf("GET %s: got %d to %q, want redirect to %q", path, got.status, got.location, want)
		}
	}
}

func TestPostingAndFiltering(t *testing.T) {
	t.Parallel()
	srv, _ := newForum(t)
	ann, bob := newBrowser(t, srv), newBrowser(t, srv)
	ann.register("ann")
	bob.register("bob")

	got := ann.post("/posts", url.Values{
		"title": {"<script>alert(1)</script>"}, "body": {"Ann's post"}, "category": {"music", "books", "music"}})
	if got.status != http.StatusSeeOther || got.location != "/posts/1" {
		t.Fatalf("create post: got %d to %q", got.status, got.location)
	}
	bob.post("/posts", url.Values{"title": {"Bob writes"}, "body": {"text"}, "category": {"help"}})
	ann.post("/posts/2/react", url.Values{"reaction": {"like"}})

	if strings.Contains(ann.get("/posts/1").body, "<script>") {
		t.Error("post title is not escaped")
	}
	for path, want := range map[string]struct{ anns, bobs bool }{
		"/":                               {true, true},
		"/?category=books":                {true, false},
		"/?category=help":                 {false, true},
		"/?filter=created":                {true, false},
		"/?filter=liked":                  {false, true},
		"/?category=music&filter=created": {true, false},
		"/?page=2":                        {false, false},
	} {
		page := ann.get(path)
		page.check(t, path, http.StatusOK, "")
		if got := strings.Contains(page.body, "/posts/1\""); got != want.anns {
			t.Errorf("%s: shows Ann's post = %t, want %t", path, got, want.anns)
		}
		if got := strings.Contains(page.body, "/posts/2\""); got != want.bobs {
			t.Errorf("%s: shows Bob's post = %t, want %t", path, got, want.bobs)
		}
	}
}

func TestRejectedInputIsKept(t *testing.T) {
	t.Parallel()
	srv, _ := newForum(t)
	ann := newBrowser(t, srv)
	ann.register("ann")
	ann.post("/posts", url.Values{"title": {"Hello"}, "body": {"World"}, "category": {"music"}})

	ann.post("/posts", url.Values{"title": {"Kept title"}, "body": {"  \r\n "}, "category": {"music"}}).
		check(t, "blank body", http.StatusBadRequest, "Kept title")
	ann.post("/posts", url.Values{"title": {"x"}, "body": {"x"}}).
		check(t, "no category", http.StatusBadRequest, "at least one category")
	ann.post("/posts", url.Values{"title": {"x"}, "body": {"x"}, "category": {"nope"}}).
		check(t, "unknown category", http.StatusBadRequest, "categories listed here")
	ann.post("/posts/1/comments", url.Values{"body": {" "}}).
		check(t, "blank comment", http.StatusBadRequest, "Write a comment first")
	ann.post("/posts/1/comments", url.Values{"body": {strings.Repeat("é", maxComment+1)}}).
		check(t, "long comment", http.StatusBadRequest, "The limit is 2000")
	ann.post("/posts", url.Values{"body": {strings.Repeat("x", maxFormBytes)}}).
		check(t, "huge form", http.StatusRequestEntityTooLarge, "too much text")
}

func TestErrorPages(t *testing.T) {
	t.Parallel()
	srv, store := newForum(t)
	ann := newBrowser(t, srv)
	ann.register("ann")

	for path, status := range map[string]int{
		"/nope":            http.StatusNotFound,
		"/posts/99":        http.StatusNotFound,
		"/posts/abc":       http.StatusNotFound,
		"/?category=nope":  http.StatusNotFound,
		"/?filter=nope":    http.StatusBadRequest,
		"/?page=0":         http.StatusBadRequest,
		"/posts/1/react":   http.StatusMethodNotAllowed,
		"/static/nope.css": http.StatusNotFound,
	} {
		ann.get(path).check(t, "GET "+path, status, "")
	}
	ann.get("/nope").check(t, "404 page", http.StatusNotFound, "Go to all posts")
	ann.post("/posts/99/react", url.Values{"reaction": {"like"}}).check(t, "react to nothing", http.StatusNotFound, "does not exist")
	ann.post("/posts/99/comments", url.Values{"body": {"x"}}).check(t, "comment on nothing", http.StatusNotFound, "does not exist")
	ann.post("/posts/99/react", url.Values{"reaction": {"love"}}).check(t, "bad reaction", http.StatusBadRequest, "like or dislike")

	req := ann.request(http.MethodPost, "/logout", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	ann.do(req).check(t, "form from another site", http.StatusForbidden, "another website")

	store.Close()
	ann.get("/").check(t, "database down", http.StatusInternalServerError, "went wrong on our side")
}
