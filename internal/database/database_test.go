package database

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func addUser(t *testing.T, s *Store, name string) int64 {
	t.Helper()
	id, err := s.CreateUser(name+"@example.com", name, "hash")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func addPost(t *testing.T, s *Store, userID int64, title string, categories ...string) int64 {
	t.Helper()
	id, err := s.CreatePost(userID, title, "body", categories)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCreateUserRejectsDuplicates(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	addUser(t, s, "ann")
	if _, err := s.CreateUser("ANN@example.com", "other", "hash"); !errors.Is(err, ErrEmailTaken) {
		t.Errorf("same email: got %v, want ErrEmailTaken", err)
	}
	if _, err := s.CreateUser("other@example.com", "Ann", "hash"); !errors.Is(err, ErrUsernameTaken) {
		t.Errorf("same username: got %v, want ErrUsernameTaken", err)
	}
}

func TestSessions(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ann := addUser(t, s, "ann")

	first, err := s.CreateSession(ann, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateSession(ann, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserBySession(first); !errors.Is(err, ErrNotFound) {
		t.Errorf("a new session should end the old one, got %v", err)
	}
	if u, err := s.UserBySession(second); err != nil || u.ID != ann {
		t.Errorf("current session: got %v, %v", u, err)
	}

	expired, err := s.CreateSession(ann, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserBySession(expired); !errors.Is(err, ErrNotFound) {
		t.Errorf("expired session should not work, got %v", err)
	}
}

func TestListPostsFilters(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ann, bob := addUser(t, s, "ann"), addUser(t, s, "bob")
	first := addPost(t, s, ann, "first", "music", "books")
	second := addPost(t, s, bob, "second", "music")
	third := addPost(t, s, bob, "third", "help")
	for post, value := range map[int64]int{second: Like, third: Dislike} {
		if err := s.ReactToPost(post, ann, value); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name   string
		filter PostFilter
		want   []int64
	}{
		{"none", PostFilter{}, []int64{third, second, first}},
		{"category", PostFilter{Category: "music"}, []int64{second, first}},
		{"created", PostFilter{Created: true}, []int64{first}},
		{"liked excludes disliked", PostFilter{Liked: true}, []int64{second}},
		{"combined", PostFilter{Category: "books", Liked: true}, nil},
		{"offset", PostFilter{Offset: 2}, []int64{first}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.filter.Limit = 10
			posts, err := s.ListPosts(ann, tt.filter)
			if err != nil {
				t.Fatal(err)
			}
			if len(posts) != len(tt.want) {
				t.Fatalf("got %d posts, want %d", len(posts), len(tt.want))
			}
			for i, p := range posts {
				if p.ID != tt.want[i] {
					t.Errorf("post %d: got ID %d, want %d", i, p.ID, tt.want[i])
				}
			}
		})
	}
}

func TestCreatePostUnknownCategoryLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ann := addUser(t, s, "ann")
	if _, err := s.CreatePost(ann, "title", "body", []string{"music", "nope"}); !errors.Is(err, ErrUnknownCategory) {
		t.Fatalf("got %v, want ErrUnknownCategory", err)
	}
	if posts, err := s.ListPosts(0, PostFilter{Limit: 10}); err != nil || len(posts) != 0 {
		t.Errorf("got %d posts, %v; want the insert rolled back", len(posts), err)
	}
}

func TestReactions(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ann, bob := addUser(t, s, "ann"), addUser(t, s, "bob")
	post := addPost(t, s, ann, "title", "general")
	comment, err := s.CreateComment(post, bob, "hello")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReactToPost(post, bob, Like); err != nil {
		t.Fatal(err)
	}
	if err := s.ReactToComment(comment, bob, Like); err != nil {
		t.Fatal(err)
	}

	steps := []struct {
		name  string
		value int
		want  Reactions
	}{
		{"like", Like, Reactions{Likes: 2, Mine: Like}},
		{"switch to dislike", Dislike, Reactions{Likes: 1, Dislikes: 1, Mine: Dislike}},
		{"repeat removes", Dislike, Reactions{Likes: 1}},
	}
	for _, step := range steps {
		if err := s.ReactToPost(post, ann, step.value); err != nil {
			t.Fatal(err)
		}
		if err := s.ReactToComment(comment, ann, step.value); err != nil {
			t.Fatal(err)
		}
		p, err := s.Post(post, ann)
		if err != nil {
			t.Fatal(err)
		}
		if p.Reactions != step.want {
			t.Errorf("%s: post has %+v, want %+v", step.name, p.Reactions, step.want)
		}
		comments, err := s.Comments(post, ann)
		if err != nil {
			t.Fatal(err)
		}
		if comments[0].Reactions != step.want {
			t.Errorf("%s: comment has %+v, want %+v", step.name, comments[0].Reactions, step.want)
		}
	}
}

func TestMissingTargets(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ann := addUser(t, s, "ann")
	_, postErr := s.Post(99, 0)
	_, commentErr := s.CreateComment(99, ann, "hi")
	_, lookupErr := s.CommentPostID(99)
	for name, err := range map[string]error{
		"read post":        postErr,
		"comment on post":  commentErr,
		"look up comment":  lookupErr,
		"react to post":    s.ReactToPost(99, ann, Like),
		"react to comment": s.ReactToComment(99, ann, Like),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: got %v, want ErrNotFound", name, err)
		}
	}
}
