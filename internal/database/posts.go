package database

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// Category is a subforum.
type Category struct {
	Slug        string
	Name        string
	Description string
}

// Reactions holds the like and dislike counts of a post or comment.
type Reactions struct {
	Likes    int
	Dislikes int
	Mine     int // the viewer's own reaction: Like, Dislike or 0
}

// Reaction values.
const (
	Like    = 1
	Dislike = -1
)

// Post is a post as seen by one viewer.
type Post struct {
	ID         int64
	Author     string
	Title      string
	Body       string
	CreatedAt  time.Time
	Categories []Category
	Comments   int
	Reactions
}

// Comment is a comment as seen by one viewer.
type Comment struct {
	ID        int64
	Author    string
	Body      string
	CreatedAt time.Time
	Reactions
}

// PostFilter narrows down ListPosts. Zero values mean "do not filter".
type PostFilter struct {
	Category string // category slug
	Created  bool   // only posts written by the viewer
	Liked    bool   // only posts liked by the viewer
	Limit    int
	Offset   int
}

// Categories returns every category.
func (s *Store) Categories() ([]Category, error) {
	rows, err := s.db.Query(`SELECT slug, name, description FROM categories ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var categories []Category
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.Slug, &c.Name, &c.Description); err != nil {
			return nil, err
		}
		categories = append(categories, c)
	}
	return categories, rows.Err()
}

// CreatePost adds a post in the given categories (slugs, without duplicates).
func (s *Store) CreatePost(userID int64, title, body string, categories []string) (int64, error) {
	var postID int64
	err := s.inTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO posts (user_id, title, body, created_at) VALUES (?, ?, ?, ?)`,
			userID, title, body, time.Now().Unix())
		if err != nil {
			return translate(err)
		}
		if postID, err = res.LastInsertId(); err != nil {
			return err
		}
		for _, slug := range categories {
			res, err := tx.Exec(`
				INSERT INTO post_categories (post_id, category_id)
				SELECT ?, id FROM categories WHERE slug = ?`, postID, slug)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil {
				return err
			} else if n == 0 {
				return fmt.Errorf("%w: %q", ErrUnknownCategory, slug)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return postID, nil
}

// selectPosts is completed by a WHERE clause. :viewer is a user ID, 0 for guests.
const selectPosts = `
	SELECT p.id, u.username, p.title, p.body, p.created_at,
		(SELECT json_group_array(json_object('Slug', c.slug, 'Name', c.name))
			FROM post_categories pc JOIN categories c ON c.id = pc.category_id
			WHERE pc.post_id = p.id),
		(SELECT COUNT(*) FROM comments WHERE post_id = p.id),
		(SELECT COUNT(*) FROM post_reactions WHERE post_id = p.id AND value = 1),
		(SELECT COUNT(*) FROM post_reactions WHERE post_id = p.id AND value = -1),
		COALESCE((SELECT value FROM post_reactions WHERE post_id = p.id AND user_id = :viewer), 0)
	FROM posts p JOIN users u ON u.id = p.user_id `

func scanPost(row interface{ Scan(...any) error }) (Post, error) {
	var (
		p          Post
		created    int64
		categories string
	)
	err := row.Scan(&p.ID, &p.Author, &p.Title, &p.Body, &created, &categories,
		&p.Comments, &p.Likes, &p.Dislikes, &p.Mine)
	if err != nil {
		return p, translate(err)
	}
	p.CreatedAt = time.Unix(created, 0).UTC()
	return p, json.Unmarshal([]byte(categories), &p.Categories)
}

// ListPosts returns the posts matching the filter, newest first.
func (s *Store) ListPosts(viewerID int64, f PostFilter) ([]Post, error) {
	rows, err := s.db.Query(selectPosts+`
		WHERE (:category = '' OR EXISTS (
				SELECT 1 FROM post_categories pc JOIN categories c ON c.id = pc.category_id
				WHERE pc.post_id = p.id AND c.slug = :category))
			AND (NOT :created OR p.user_id = :viewer)
			AND (NOT :liked OR EXISTS (
				SELECT 1 FROM post_reactions
				WHERE post_id = p.id AND user_id = :viewer AND value = 1))
		ORDER BY p.id DESC LIMIT :limit OFFSET :offset`,
		sql.Named("viewer", viewerID), sql.Named("category", f.Category),
		sql.Named("created", f.Created), sql.Named("liked", f.Liked),
		sql.Named("limit", f.Limit), sql.Named("offset", f.Offset))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var posts []Post
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			return nil, err
		}
		posts = append(posts, p)
	}
	return posts, rows.Err()
}

// Post returns one post, or ErrNotFound.
func (s *Store) Post(id, viewerID int64) (Post, error) {
	return scanPost(s.db.QueryRow(selectPosts+`WHERE p.id = :id`,
		sql.Named("viewer", viewerID), sql.Named("id", id)))
}

// CreateComment adds a comment. It returns ErrNotFound if the post is missing.
func (s *Store) CreateComment(postID, userID int64, body string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO comments (post_id, user_id, body, created_at) VALUES (?, ?, ?, ?)`,
		postID, userID, body, time.Now().Unix())
	if err != nil {
		return 0, translate(err)
	}
	return res.LastInsertId()
}

// Comments returns a post's comments, oldest first.
func (s *Store) Comments(postID, viewerID int64) ([]Comment, error) {
	rows, err := s.db.Query(`
		SELECT c.id, u.username, c.body, c.created_at,
			(SELECT COUNT(*) FROM comment_reactions WHERE comment_id = c.id AND value = 1),
			(SELECT COUNT(*) FROM comment_reactions WHERE comment_id = c.id AND value = -1),
			COALESCE((SELECT value FROM comment_reactions WHERE comment_id = c.id AND user_id = ?), 0)
		FROM comments c JOIN users u ON u.id = c.user_id
		WHERE c.post_id = ? ORDER BY c.id`, viewerID, postID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var comments []Comment
	for rows.Next() {
		var (
			c       Comment
			created int64
		)
		if err := rows.Scan(&c.ID, &c.Author, &c.Body, &created, &c.Likes, &c.Dislikes, &c.Mine); err != nil {
			return nil, err
		}
		c.CreatedAt = time.Unix(created, 0).UTC()
		comments = append(comments, c)
	}
	return comments, rows.Err()
}

// CommentPostID returns the post a comment belongs to, or ErrNotFound.
func (s *Store) CommentPostID(commentID int64) (int64, error) {
	var postID int64
	err := s.db.QueryRow(`SELECT post_id FROM comments WHERE id = ?`, commentID).Scan(&postID)
	return postID, translate(err)
}

// ReactToPost records Like or Dislike. Repeating a reaction removes it, and
// the opposite reaction replaces it.
func (s *Store) ReactToPost(postID, userID int64, value int) error {
	return s.react("post_reactions", "post_id", postID, userID, value)
}

// ReactToComment works like ReactToPost.
func (s *Store) ReactToComment(commentID, userID int64, value int) error {
	return s.react("comment_reactions", "comment_id", commentID, userID, value)
}

// react takes table and column names from the two callers above only, never
// from user input.
func (s *Store) react(table, column string, targetID, userID int64, value int) error {
	return s.inTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM `+table+` WHERE `+column+` = ? AND user_id = ? AND value = ?`,
			targetID, userID, value)
		if err != nil {
			return err
		}
		if removed, err := res.RowsAffected(); err != nil || removed > 0 {
			return err
		}
		_, err = tx.Exec(`INSERT INTO `+table+` (`+column+`, user_id, value) VALUES (?, ?, ?)
			ON CONFLICT (`+column+`, user_id) DO UPDATE SET value = excluded.value`,
			targetID, userID, value)
		return translate(err)
	})
}
