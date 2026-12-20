package media

import (
	"context"
	"database/sql"
	"fmt"
)

// Segment marks a skippable span of an item: an intro, recap, credits or preview.
type Segment struct {
	ItemID  int64  `json:"itemId"`
	Type    string `json:"type"`
	StartMS int64  `json:"startMs"`
	EndMS   int64  `json:"endMs"`
	Source  string `json:"source"`
}

var segmentTypes = map[string]bool{"intro": true, "recap": true, "credits": true, "preview": true}

// sourceRank decides which provider wins when several cover the same type:
// hand-made entries beat local detection, which beats crowd-sourced data.
func sourceRank(source string) int {
	switch source {
	case "manual":
		return 0
	case "chapters":
		return 1
	case "introskipper":
		return 2
	default:
		return 3
	}
}

// ValidateSegment reports why a segment cannot be stored, or nil.
func ValidateSegment(s Segment) error {
	switch {
	case !segmentTypes[s.Type]:
		return fmt.Errorf("unknown segment type %q", s.Type)
	case s.Source == "" || len(s.Source) > 40:
		return fmt.Errorf("segment source must be 1-40 characters")
	case s.StartMS < 0 || s.EndMS <= s.StartMS:
		return fmt.Errorf("segment end must follow its start")
	}
	return nil
}

// Segments returns one segment per type for an item, preferring the best source.
func (s *Store) Segments(ctx context.Context, itemID int64) ([]Segment, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT item_id, type, start_ms, end_ms, source FROM media_segments
WHERE item_id = ? ORDER BY start_ms`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	best := map[string]Segment{}
	order := []string{}
	for rows.Next() {
		var seg Segment
		if err := rows.Scan(&seg.ItemID, &seg.Type, &seg.StartMS, &seg.EndMS, &seg.Source); err != nil {
			return nil, err
		}
		cur, ok := best[seg.Type]
		if !ok {
			order = append(order, seg.Type)
		}
		if !ok || sourceRank(seg.Source) < sourceRank(cur.Source) {
			best[seg.Type] = seg
		}
	}
	out := make([]Segment, 0, len(best))
	for _, typ := range order {
		out = append(out, best[typ])
	}
	return out, rows.Err()
}

// ReplaceSegments stores segments, replacing each (item, source) set it mentions.
// Items that no longer exist are skipped and counted.
func (s *Store) ReplaceSegments(ctx context.Context, segs []Segment) (stored, skipped int, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	cleared := map[[2]any]bool{}
	for _, seg := range segs {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM media_items WHERE id = ?`, seg.ItemID).Scan(&exists); err != nil {
			if err == sql.ErrNoRows {
				skipped++
				continue
			}
			return 0, 0, err
		}
		key := [2]any{seg.ItemID, seg.Source}
		if !cleared[key] {
			if _, err := tx.ExecContext(ctx, `DELETE FROM media_segments WHERE item_id = ? AND source = ?`, seg.ItemID, seg.Source); err != nil {
				return 0, 0, err
			}
			cleared[key] = true
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO media_segments(item_id, type, start_ms, end_ms, source) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(item_id, type, source) DO UPDATE SET start_ms = excluded.start_ms, end_ms = excluded.end_ms,
	updated_at = CURRENT_TIMESTAMP`, seg.ItemID, seg.Type, seg.StartMS, seg.EndMS, seg.Source); err != nil {
			return 0, 0, err
		}
		stored++
	}
	return stored, skipped, tx.Commit()
}
