package store

import "time"

// User is an account holder on this UniDisk instance. Roles govern what the
// user may do; the resolved Role/Privileges are attached when loaded.
type User struct {
	ID                 int64       `json:"id"`
	Email              string      `json:"email"`
	PasswordHash       string      `json:"-"` // never serialized
	RoleID             *int64      `json:"role_id"`
	RoleName           string      `json:"role_name"`
	MustChangePassword bool        `json:"must_change_password"`
	Privileges         []Privilege `json:"privileges"`
	CreatedAt          time.Time   `json:"created_at"`
}

// Has reports whether the user's role grants the privilege.
func (u *User) Has(p Privilege) bool {
	for _, up := range u.Privileges {
		if up == p {
			return true
		}
	}
	return false
}

// Account is a connected storage provider login (e.g. one Google Drive
// account). CredentialsJSON holds provider tokens/keys, encrypted at rest;
// it is never exposed through the API.
//
// UsedBytes is what the provider last reported. For providers that can't
// report usage (provider.FileCountedUsage, i.e. S3) it stays 0 in the
// database and the API fills it in from the account's files; routing never
// reads it for them, since they have no quota.
type Account struct {
	ID              int64      `json:"id"`
	UserID          int64      `json:"-"`
	Provider        string     `json:"provider"`
	DisplayName     string     `json:"display_name"`
	CredentialsJSON string     `json:"-"`
	Status          string     `json:"status"`
	QuotaBytes      int64      `json:"quota_bytes"`
	UsedBytes       int64      `json:"used_bytes"`
	Priority        int        `json:"priority"`
	CreatedAt       time.Time  `json:"created_at"`
	LastCheckedAt   *time.Time `json:"last_checked_at,omitempty"`
	// SyncIntervalMinutes is how often the account is scanned again by
	// itself; nil = only by hand.
	SyncIntervalMinutes *int `json:"sync_interval_minutes,omitempty"`
}

// Origin values for File.Origin.
const (
	// OriginManaged marks nodes created through UniDisk (uploads, folders).
	OriginManaged = "managed"
	// OriginDiscovered marks nodes found in a provider account by a scan.
	// They mirror the provider and are read-only in UniDisk.
	OriginDiscovered = "discovered"
)

// File is a node in the unified pool — either a folder (IsDir) or a file
// whose bytes live on AccountID under the provider's RemoteID.
type File struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"-"`
	ParentID  *int64    `json:"parent_id"`
	Name      string    `json:"name"`
	IsDir     bool      `json:"is_dir"`
	SizeBytes int64     `json:"size_bytes"`
	MimeType  string    `json:"mime_type"`
	AccountID *int64    `json:"account_id,omitempty"`
	RemoteID  *string   `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	Origin string `json:"origin"`
	// Downloadable is false for provider objects that have no byte content
	// to stream (e.g. native Google Docs).
	Downloadable       bool       `json:"downloadable"`
	RemoteParentID     *string    `json:"-"`
	ProviderCreatedAt  *time.Time `json:"provider_created_at,omitempty"`
	ProviderModifiedAt *time.Time `json:"provider_modified_at,omitempty"`
	DiscoveredAt       *time.Time `json:"discovered_at,omitempty"`
	LastSyncedAt       *time.Time `json:"last_synced_at,omitempty"`

	// SHA256 of the content in hex, if UniDisk knows it.
	SHA256 string `json:"sha256,omitempty"`
}

// Discovered reports whether the node was found in a provider by a scan
// (and is therefore read-only in UniDisk).
func (f *File) Discovered() bool { return f.Origin == OriginDiscovered }

// Scan statuses.
const (
	ScanQueued    = "queued"
	ScanRunning   = "running"
	ScanCompleted = "completed"
	ScanFailed    = "failed"
	ScanCancelled = "cancelled"
)

// Scan is one discovery pass over a provider account.
type Scan struct {
	ID          int64  `json:"id"`
	AccountID   int64  `json:"account_id"`
	RequestedBy *int64 `json:"-"`
	Status      string `json:"status"`
	ItemsSeen   int64  `json:"items_seen"`
	// What changed in the index: files and folders that are new, different
	// (for a folder: renamed or moved) or gone from the provider.
	ItemsAdded   int64      `json:"items_added"`
	ItemsUpdated int64      `json:"items_updated"`
	ItemsRemoved int64      `json:"items_removed"`
	FoldersDone  int64      `json:"folders_done"`
	FoldersTotal int64      `json:"folders_total"`
	Error        *string    `json:"error,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
}
