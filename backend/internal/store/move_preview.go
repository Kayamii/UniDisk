package store

import (
	"context"
	"database/sql"
	"sort"
)

// MoveEffects says what a move changes for people. The names of who else is
// concerned are only for callers with full access to all the items and to the
// folder they go to; others learn just that the audience changes.
type MoveEffects struct {
	// OwnerChanges: some items will belong to someone else, namely NewOwner.
	OwnerChanges bool   `json:"owner_changes"`
	NewOwner     string `json:"new_owner,omitempty"`
	// AudienceChanges: someone will be able to do more or less with the items.
	AudienceChanges bool           `json:"audience_changes"`
	Changes         []AccessChange `json:"changes"`
}

// AccessChange is what a user, role or everyone could do and will be able to
// do with some of the items: "none", "view", "edit" or, for owners, "full".
type AccessChange struct {
	PrincipalKind string `json:"principal_kind"`
	PrincipalID   int64  `json:"principal_id"`
	Name          string `json:"name"`
	From          string `json:"from"`
	To            string `json:"to"`
}

type principal struct {
	kind string
	id   int64
}

var everyone = principal{kind: PrincipalEveryone}

// audience is what each principal can do.
type audience map[principal]AccessLevel

func (a audience) add(entries []folderEntry) {
	for _, e := range entries {
		a[e.principal] = max(a[e.principal], e.level)
	}
}

// of includes what everyone can do.
func (a audience) of(p principal) AccessLevel { return max(a[p], a[everyone]) }

type folderEntry struct {
	principal
	fileID int64
	name   string
	level  AccessLevel
}

// movePreview collects the effects item by item.
type movePreview struct {
	MoveEffects
	managesFolder bool // full access to the destination, or it's the top level
	folder        []folderEntry
	seen          map[AccessChange]bool
	hidden        bool // the caller may not see who's concerned
}

func (p *movePreview) add(ctx context.Context, tx *sql.Tx, c Caller, id int64, level AccessLevel, from, to int64, toTop bool) error {
	if (!p.managesFolder && !toTop) || level < AccessFull {
		p.hidden = true
		p.NewOwner, p.Changes = "", []AccessChange{}
	}
	names := map[principal]string{}
	if from != to {
		p.OwnerChanges = true
		for _, u := range []int64{from, to} {
			var email string
			if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, u).Scan(&email); err != nil {
				return err
			}
			names[principal{PrincipalUser, u}] = email
		}
		if !p.hidden {
			p.NewOwner = names[principal{PrincipalUser, to}]
		}
	}

	// What's shared on the item itself moves along with it.
	entries, err := entriesAbove(ctx, tx, id)
	if err != nil {
		return err
	}
	before, after := audience{}, audience{}
	before.add(entries)
	after.add(p.folder)
	for _, e := range entries {
		if e.fileID == id {
			after.add([]folderEntry{e})
		}
	}
	before[principal{PrincipalUser, from}] = AccessFull
	after[principal{PrincipalUser, to}] = AccessFull

	for _, e := range append(entries, p.folder...) {
		names[e.principal] = e.name
	}
	for who, name := range names {
		was, will := before.of(who), after.of(who)
		switch {
		case was == will,
			will == AccessFull, // the new owner, told apart
			c.All && who == (principal{PrincipalUser, c.UserID}),                  // reaches everything anyway
			who != everyone && was == before[everyone] && will == after[everyone]: // said for everyone
			continue
		}
		p.AudienceChanges = true
		change := AccessChange{PrincipalKind: who.kind, PrincipalID: who.id, Name: name, From: was.String(), To: will.String()}
		if !p.hidden && !p.seen[change] {
			p.seen[change] = true
			p.Changes = append(p.Changes, change)
		}
	}
	sort.Slice(p.Changes, func(i, j int) bool {
		a, b := p.Changes[i], p.Changes[j]
		if a.PrincipalKind != b.PrincipalKind {
			return a.PrincipalKind < b.PrincipalKind // everyone, roles, users
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.From+a.To < b.From+b.To
	})
	return nil
}

// entriesAbove lists the shares on an item and on the folders above it.
func entriesAbove(ctx context.Context, tx *sql.Tx, id int64) ([]folderEntry, error) {
	rows, err := tx.QueryContext(ctx, ancestorsCTE+shareEntrySelect+` JOIN anc ON anc.id = a.file_id`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []folderEntry
	for rows.Next() {
		var e folderEntry
		var permission, at string
		if err := rows.Scan(&e.fileID, &e.kind, &e.id, &e.name, &permission, &at); err != nil {
			return nil, err
		}
		e.level = AccessView
		if permission == PermissionEdit {
			e.level = AccessEdit
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
