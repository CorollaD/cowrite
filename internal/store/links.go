package store

import "fmt"

// SetLinks replaces what a page is recorded as linking to.
func (db *DB) SetLinks(sourceID string, targets []string) error {
	tx, err := db.Beginx()
	if err != nil {
		return fmt.Errorf("set links: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM links WHERE source_id = ?`, sourceID); err != nil {
		return fmt.Errorf("set links: %w", err)
	}
	for _, t := range targets {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO links (source_id, target_path) VALUES (?, ?)`, sourceID, t); err != nil {
			return fmt.Errorf("set links: %w", err)
		}
	}
	return tx.Commit()
}

// Backlinks lists the pages that link to a path, latest edit first.
func (db *DB) Backlinks(path string) ([]Post, error) {
	var posts []Post
	err := db.Select(&posts, `
		SELECT p.* FROM posts p JOIN links l ON l.source_id = p.id
		WHERE l.target_path = ? AND p.deleted_at IS NULL
		ORDER BY p.updated_at DESC`, path)
	if err != nil {
		return nil, fmt.Errorf("list backlinks: %w", err)
	}
	return posts, nil
}
