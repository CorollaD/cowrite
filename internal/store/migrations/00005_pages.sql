-- +goose Up
ALTER TABLE posts ADD COLUMN icon TEXT NOT NULL DEFAULT '';
ALTER TABLE posts ADD COLUMN cover TEXT NOT NULL DEFAULT '';
ALTER TABLE posts ADD COLUMN props TEXT NOT NULL DEFAULT '{}';

-- Links between pages, by path: that is what the files say, and it keeps
-- working when the page a link leads to is created later.
CREATE TABLE links (
    source_id   TEXT NOT NULL,
    target_path TEXT NOT NULL,
    PRIMARY KEY (source_id, target_path)
);
CREATE INDEX idx_links_target ON links(target_path);

-- +goose Down
DROP TABLE links;
ALTER TABLE posts DROP COLUMN props;
ALTER TABLE posts DROP COLUMN cover;
ALTER TABLE posts DROP COLUMN icon;
