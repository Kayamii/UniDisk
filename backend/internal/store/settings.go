package store

import "context"

// Settings holds the instance-wide routing preferences (single row, id = 1).
type Settings struct {
	FillThresholdPct int `json:"fill_threshold_pct"`
	// DefaultUploadVisibility applies to items created at a user's root
	// without an explicit visibility: "private" or "everyone".
	DefaultUploadVisibility string `json:"default_upload_visibility"`
	// TrashRetentionDays is how long deleted items stay in the recycle bin;
	// 0 deletes them right away.
	TrashRetentionDays int `json:"trash_retention_days"`
}

// GetSettings returns the instance routing settings.
func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	var out Settings
	err := s.db.QueryRowContext(ctx,
		`SELECT fill_threshold_pct, default_upload_visibility, trash_retention_days FROM settings WHERE id = 1`).
		Scan(&out.FillThresholdPct, &out.DefaultUploadVisibility, &out.TrashRetentionDays)
	return out, err
}
