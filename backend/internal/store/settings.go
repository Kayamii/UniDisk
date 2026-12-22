package store

import "context"

// Settings holds the instance-wide routing preferences (single row, id = 1).
type Settings struct {
	FillThresholdPct int `json:"fill_threshold_pct"`
	// DefaultUploadVisibility applies to items created at a user's root
	// without an explicit visibility: "private" or "everyone".
	DefaultUploadVisibility string `json:"default_upload_visibility"`
}

// GetSettings returns the instance routing settings.
func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	var out Settings
	err := s.db.QueryRowContext(ctx,
		`SELECT fill_threshold_pct, default_upload_visibility FROM settings WHERE id = 1`).
		Scan(&out.FillThresholdPct, &out.DefaultUploadVisibility)
	return out, err
}

// UpdateSettings updates the instance routing settings.
func (s *Store) UpdateSettings(ctx context.Context, set Settings) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE settings SET fill_threshold_pct = ?, default_upload_visibility = ? WHERE id = 1`,
		set.FillThresholdPct, set.DefaultUploadVisibility)
	return err
}
