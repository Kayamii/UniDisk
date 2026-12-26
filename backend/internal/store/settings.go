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
	// VersionsKeep is how many older versions of a file are kept, and
	// VersionsMaxAgeDays for how long after they were replaced; 0: no limit.
	VersionsKeep       int `json:"versions_keep"`
	VersionsMaxAgeDays int `json:"versions_max_age_days"`
}

// GetSettings returns the instance routing settings.
func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	var out Settings
	err := s.db.QueryRowContext(ctx,
		`SELECT fill_threshold_pct, default_upload_visibility, trash_retention_days,
		        versions_keep, versions_max_age_days FROM settings WHERE id = 1`).
		Scan(&out.FillThresholdPct, &out.DefaultUploadVisibility, &out.TrashRetentionDays,
			&out.VersionsKeep, &out.VersionsMaxAgeDays)
	return out, err
}

// SettingsChange has the settings to change; nil ones stay.
type SettingsChange struct {
	FillThresholdPct        *int    `json:"fill_threshold_pct"`
	DefaultUploadVisibility *string `json:"default_upload_visibility"`
	TrashRetentionDays      *int    `json:"trash_retention_days"`
	VersionsKeep            *int    `json:"versions_keep"`
	VersionsMaxAgeDays      *int    `json:"versions_max_age_days"`
}

// ChangeSettings changes only the given fields, in one statement, so two
// admins saving different fields don't overwrite each other.
func (s *Store) ChangeSettings(ctx context.Context, c SettingsChange) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE settings SET
		   fill_threshold_pct = COALESCE(?, fill_threshold_pct),
		   default_upload_visibility = COALESCE(?, default_upload_visibility),
		   trash_retention_days = COALESCE(?, trash_retention_days),
		   versions_keep = COALESCE(?, versions_keep),
		   versions_max_age_days = COALESCE(?, versions_max_age_days)
		 WHERE id = 1`, c.FillThresholdPct, c.DefaultUploadVisibility, c.TrashRetentionDays, c.VersionsKeep, c.VersionsMaxAgeDays)
	return err
}
