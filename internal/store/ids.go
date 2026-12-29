package store

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// NewID is a post that goes by another ID now that it is at another path.
type NewID struct{ Old, New, Path string }

// ChangeIDs moves posts, with their versions, publish records, links and
// search text, to new IDs and paths.
//
// A row may be left at the new ID or path from a file that used to be there.
// Its history is another article's, so it is put aside rather than merged.
func (db *DB) ChangeIDs(changes []NewID) error {
	if len(changes) == 0 {
		return nil
	}
	tx, err := db.Beginx()
	if err != nil {
		return fmt.Errorf("change post ids: %w", err)
	}
	defer tx.Rollback()
	for _, c := range changes {
		var there []string
		if err := tx.Select(&there, `SELECT id FROM posts WHERE (id = ? OR path = ?) AND id != ?`, c.New, c.Path, c.Old); err != nil {
			return fmt.Errorf("change post ids: %w", err)
		}
		for _, id := range there {
			aside := id
			if id == c.New {
				aside = uuid.NewString()
			}
			if err := changeID(tx, id, aside, "（已移除）"+aside); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE posts SET deleted_at = COALESCE(deleted_at, ?) WHERE id = ?`, time.Now().Unix(), aside); err != nil {
				return fmt.Errorf("change post ids: %w", err)
			}
		}
		if err := changeID(tx, c.Old, c.New, c.Path); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func changeID(tx *sqlx.Tx, from, to, path string) error {
	if _, err := tx.Exec(`UPDATE posts SET id = ?, path = ? WHERE id = ?`, to, path, from); err != nil {
		return fmt.Errorf("change id of post %s: %w", from, err)
	}
	for _, q := range []string{
		`UPDATE versions SET post_id = ? WHERE post_id = ?`,
		`UPDATE publish_records SET post_id = ? WHERE post_id = ?`,
		`UPDATE OR REPLACE post_search SET post_id = ? WHERE post_id = ?`,
		`UPDATE OR REPLACE links SET source_id = ? WHERE source_id = ?`,
	} {
		if _, err := tx.Exec(q, to, from); err != nil {
			return fmt.Errorf("change id of post %s: %w", from, err)
		}
	}
	return nil
}
