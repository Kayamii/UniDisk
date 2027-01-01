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
	// UploadChunkMB is the size of the chunks large files are sent in, and
	// UploadTTLHours how long such an upload may pause.
	UploadChunkMB  int `json:"upload_chunk_mb"`
	UploadTTLHours int `json:"upload_session_ttl_hours"`
	// How many uploads can be on their way at a time: one user's, and all.
	MaxUploadsPerUser int `json:"max_concurrent_uploads_per_user"`
	MaxUploads        int `json:"max_concurrent_uploads"`
	// The most a ZIP archive of a folder holds: files and folders, and their size.
	ZipMaxFiles int `json:"zip_max_files"`
	ZipMaxGB    int `json:"zip_max_gb"`
	// CompressionAuto compresses all uploaded files that get smaller, not just
	// those that somebody chose.
	CompressionAuto bool `json:"compression_auto"`
}

// GetSettings returns the instance routing settings.
func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	var out Settings
	err := s.db.QueryRowContext(ctx,
		`SELECT fill_threshold_pct, default_upload_visibility, trash_retention_days,
		        versions_keep, versions_max_age_days, upload_chunk_mb, upload_session_ttl_hours,
		        max_uploads_per_user, max_uploads, zip_max_files, zip_max_gb, compression_auto FROM settings WHERE id = 1`).
		Scan(&out.FillThresholdPct, &out.DefaultUploadVisibility, &out.TrashRetentionDays,
			&out.VersionsKeep, &out.VersionsMaxAgeDays, &out.UploadChunkMB, &out.UploadTTLHours,
			&out.MaxUploadsPerUser, &out.MaxUploads, &out.ZipMaxFiles, &out.ZipMaxGB, &out.CompressionAuto)
	return out, err
}

// SettingsChange has the settings to change; nil ones stay.
type SettingsChange struct {
	FillThresholdPct        *int    `json:"fill_threshold_pct"`
	DefaultUploadVisibility *string `json:"default_upload_visibility"`
	TrashRetentionDays      *int    `json:"trash_retention_days"`
	VersionsKeep            *int    `json:"versions_keep"`
	VersionsMaxAgeDays      *int    `json:"versions_max_age_days"`
	UploadChunkMB           *int    `json:"upload_chunk_mb"`
	UploadTTLHours          *int    `json:"upload_session_ttl_hours"`
	MaxUploadsPerUser       *int    `json:"max_concurrent_uploads_per_user"`
	MaxUploads              *int    `json:"max_concurrent_uploads"`
	ZipMaxFiles             *int    `json:"zip_max_files"`
	ZipMaxGB                *int    `json:"zip_max_gb"`
	CompressionAuto         *bool   `json:"compression_auto"`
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
		   versions_max_age_days = COALESCE(?, versions_max_age_days),
		   upload_chunk_mb = COALESCE(?, upload_chunk_mb),
		   upload_session_ttl_hours = COALESCE(?, upload_session_ttl_hours),
		   max_uploads_per_user = COALESCE(?, max_uploads_per_user),
		   max_uploads = COALESCE(?, max_uploads),
		   zip_max_files = COALESCE(?, zip_max_files),
		   zip_max_gb = COALESCE(?, zip_max_gb),
		   compression_auto = COALESCE(?, compression_auto)
		 WHERE id = 1`, c.FillThresholdPct, c.DefaultUploadVisibility, c.TrashRetentionDays, c.VersionsKeep, c.VersionsMaxAgeDays,
		c.UploadChunkMB, c.UploadTTLHours, c.MaxUploadsPerUser, c.MaxUploads,
		c.ZipMaxFiles, c.ZipMaxGB, c.CompressionAuto)
	return err
}
