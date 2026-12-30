package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"forum/internal/database"
)

const (
	postsPerPage = 20

	maxTitle   = 120
	maxBody    = 10000
	maxComment = 2000
)

// homeData is the post list and the filters that produced it.
type homeData struct {
	Posts      []database.Post
	Categories []database.Category
	Category   *database.Category // nil when showing all categories
	Filter     string             // "", "created" or "liked"
	Page       int
	HasNext    bool
}

// URL links to the first page of a filtered list.
func (homeData) URL(category, filter string) string { return homeURL(category, filter, 1) }

// PageURL links to another page of the current list.
func (d homeData) PageURL(offset int) string {
	return homeURL(d.Slug(), d.Filter, d.Page+offset)
}

// Slug returns the selected category's slug, or "".
func (d homeData) Slug() string {
	if d.Category == nil {
		return ""
	}
	return d.Category.Slug
}

func homeURL(category, filter string, page int) string {
	q := url.Values{}
	if category != "" {
		q.Set("category", category)
	}
	if filter != "" {
		q.Set("filter", filter)
	}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	if len(q) == 0 {
		return "/"
	}
	return "/?" + q.Encode()
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	data := homeData{Filter: query.Get("filter"), Page: 1}

	switch data.Filter {
	case "":
	case "created", "liked":
		if currentUser(r) == nil {
			redirectToLogin(w, r)
			return
		}
	default:
		s.fail(w, r, http.StatusBadRequest, "Posts can only be filtered by category, created or liked.")
		return
	}
	if p := query.Get("page"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 1_000_000 {
			s.fail(w, r, http.StatusBadRequest, "That page number is not valid.")
			return
		}
		data.Page = n
	}

	var err error
	if data.Categories, err = s.store.Categories(); err != nil {
		s.internalError(w, r, err)
		return
	}
	title := "All posts"
	if slug := query.Get("category"); slug != "" {
		i := slices.IndexFunc(data.Categories, func(c database.Category) bool { return c.Slug == slug })
		if i < 0 {
			s.fail(w, r, http.StatusNotFound, "There is no such category.")
			return
		}
		data.Category = &data.Categories[i]
		title = data.Category.Name
	}

	// Ask for one extra post to learn whether there is a next page.
	data.Posts, err = s.store.ListPosts(viewerID(r), database.PostFilter{
		Category: data.Slug(),
		Created:  data.Filter == "created",
		Liked:    data.Filter == "liked",
		Limit:    postsPerPage + 1,
		Offset:   (data.Page - 1) * postsPerPage,
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if len(data.Posts) > postsPerPage {
		data.Posts, data.HasNext = data.Posts[:postsPerPage], true
	}
	s.render(w, r, http.StatusOK, "home", title, data)
}

// postForm holds the new post form, for redisplay after an error.
type postForm struct {
	Title      string
	Body       string
	Selected   []string
	Categories []database.Category
	Errors     map[string]string
}

// Has reports whether a category is ticked.
func (f postForm) Has(slug string) bool { return slices.Contains(f.Selected, slug) }

func (s *Server) newPostForm(w http.ResponseWriter, r *http.Request) {
	s.showPostForm(w, r, http.StatusOK, postForm{Selected: r.URL.Query()["category"]})
}

func (s *Server) showPostForm(w http.ResponseWriter, r *http.Request, status int, form postForm) {
	var err error
	if form.Categories, err = s.store.Categories(); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.render(w, r, status, "new_post", "New post", form)
}

func (s *Server) createPost(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	form := postForm{
		Title:    cleanText(r.PostForm.Get("title")),
		Body:     cleanText(r.PostForm.Get("body")),
		Selected: slices.Compact(slices.Sorted(slices.Values(r.PostForm["category"]))),
		Errors:   map[string]string{},
	}
	if msg := checkLength(form.Title, maxTitle, "a title"); msg != "" {
		form.Errors["title"] = msg
	}
	if msg := checkLength(form.Body, maxBody, "some text"); msg != "" {
		form.Errors["body"] = msg
	}
	if len(form.Selected) == 0 {
		form.Errors["category"] = "Pick at least one category."
	}
	if len(form.Errors) > 0 {
		s.showPostForm(w, r, http.StatusBadRequest, form)
		return
	}
	id, err := s.store.CreatePost(viewerID(r), form.Title, form.Body, form.Selected)
	if errors.Is(err, database.ErrUnknownCategory) {
		form.Errors["category"] = "Pick from the categories listed here."
		s.showPostForm(w, r, http.StatusBadRequest, form)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	http.Redirect(w, r, postURL(id), http.StatusSeeOther)
}

// postData is a post's page, including an unsent comment after an error.
type postData struct {
	Post         database.Post
	Comments     []database.Comment
	Comment      string
	CommentError string
}

func (s *Server) showPost(w http.ResponseWriter, r *http.Request) {
	if id, ok := s.pathID(w, r); ok {
		s.renderPost(w, r, http.StatusOK, id, postData{})
	}
}

func (s *Server) renderPost(w http.ResponseWriter, r *http.Request, status int, id int64, data postData) {
	var err error
	if data.Post, err = s.store.Post(id, viewerID(r)); err != nil {
		s.storeError(w, r, err)
		return
	}
	if data.Comments, err = s.store.Comments(id, viewerID(r)); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.render(w, r, status, "post", data.Post.Title, data)
}

func (s *Server) createComment(w http.ResponseWriter, r *http.Request) {
	postID, ok := s.pathID(w, r)
	if !ok || !s.parseForm(w, r) {
		return
	}
	body := cleanText(r.PostForm.Get("body"))
	if msg := checkLength(body, maxComment, "a comment"); msg != "" {
		s.renderPost(w, r, http.StatusBadRequest, postID, postData{Comment: body, CommentError: msg})
		return
	}
	id, err := s.store.CreateComment(postID, viewerID(r), body)
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	http.Redirect(w, r, commentURL(postID, id), http.StatusSeeOther)
}

func (s *Server) reactToPost(w http.ResponseWriter, r *http.Request) {
	id, value, ok := s.readReaction(w, r)
	if !ok {
		return
	}
	if err := s.store.ReactToPost(id, viewerID(r), value); err != nil {
		s.storeError(w, r, err)
		return
	}
	http.Redirect(w, r, postURL(id), http.StatusSeeOther)
}

func (s *Server) reactToComment(w http.ResponseWriter, r *http.Request) {
	id, value, ok := s.readReaction(w, r)
	if !ok {
		return
	}
	postID, err := s.store.CommentPostID(id)
	if err == nil {
		err = s.store.ReactToComment(id, viewerID(r), value)
	}
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	http.Redirect(w, r, commentURL(postID, id), http.StatusSeeOther)
}

// readReaction reads the target and value of a like or dislike. If ok is
// false it has already written the response.
func (s *Server) readReaction(w http.ResponseWriter, r *http.Request) (id int64, value int, ok bool) {
	if id, ok = s.pathID(w, r); !ok || !s.parseForm(w, r) {
		return 0, 0, false
	}
	switch r.PostForm.Get("reaction") {
	case "like":
		return id, database.Like, true
	case "dislike":
		return id, database.Dislike, true
	}
	s.fail(w, r, http.StatusBadRequest, "A reaction must be either like or dislike.")
	return 0, 0, false
}

// pathID reads the {id} part of the address, showing a 404 if it is not one.
func (s *Server) pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		s.storeError(w, r, database.ErrNotFound)
		return 0, false
	}
	return id, true
}

func postURL(id int64) string { return fmt.Sprintf("/posts/%d", id) }

func commentURL(postID, id int64) string { return fmt.Sprintf("/posts/%d#comment-%d", postID, id) }

// cleanText trims text and undoes the CRLF line endings browsers submit.
func cleanText(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\r\n", "\n"))
}

// checkLength returns a message for the user if text is empty or too long.
func checkLength(text string, limit int, what string) string {
	if text == "" {
		return "Write " + what + " first."
	}
	if n := utf8.RuneCountInString(text); n > limit {
		return fmt.Sprintf("This is %d characters long. The limit is %d.", n, limit)
	}
	return ""
}
