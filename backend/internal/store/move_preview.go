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
	// OwnerChanges is how many of the items will belong to NewOwner instead.
	OwnerChanges int    `json:"owner_changes"`
	NewOwner     string `json:"new_owner,omitempty"`
	// AudienceChanges: someone will be able to do more or less with the items.
	AudienceChanges bool           `json:"audience_changes"`
	Changes         []AccessChange `json:"changes"`
}

// AccessChange is what a user, role or everyone could do and will be able to
// do with a number of the items: "none", "view", "edit" or, for owners, "full".
// Whoever has files.all is left out: nothing changes for them.
type AccessChange struct {
	PrincipalKind string `json:"principal_kind"`
	PrincipalID   int64  `json:"principal_id"`
	Name          string `json:"name"`
	From          string `json:"from"`
	To            string `json:"to"`
	Items         int    `json:"items"`
}

type principal struct {
	kind string
	id   int64
}

var everyone = principal{kind: PrincipalEveryone}

type folderEntry struct {
	principal
	fileID int64
	name   string
	level  AccessLevel
}

// audience is what each principal is given.
type audience map[principal]AccessLevel

func (a audience) add(entries ...folderEntry) {
	for _, e := range entries {
		a[e.principal] = max(a[e.principal], e.level)
	}
}

// standing is what a principal has apart from the shares on an item.
type standing struct {
	role principal // a user's role
	all  bool      // files.all: reaches everything, whatever is shared
}

// movePreview collects the effects item by item.
type movePreview struct {
	ownerItems    int
	newOwner      string
	audience      bool
	counts        map[AccessChange]int
	managesFolder bool // full access to the destination
	folder        []folderEntry
	standings     map[principal]standing
	hidden        bool // the caller may not see who's concerned
}

func (p *movePreview) effects() *MoveEffects {
	e := &MoveEffects{OwnerChanges: p.ownerItems, AudienceChanges: p.audience, Changes: []AccessChange{}}
	if p.hidden {
		return e
	}
	e.NewOwner = p.newOwner
	for c, n := range p.counts {
		c.Items = n
		e.Changes = append(e.Changes, c)
	}
	sort.Slice(e.Changes, func(i, j int) bool {
		a, b := e.Changes[i], e.Changes[j]
		if a.PrincipalKind != b.PrincipalKind {
			return a.PrincipalKind < b.PrincipalKind // everyone, roles, users
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.From+a.To < b.From+b.To
	})
	return e
}

// add notes what moving one item changes. level is the caller's access to it,
// from and to are its owners before and after.
func (p *movePreview) add(ctx context.Context, tx *sql.Tx, id int64, level AccessLevel, from, to int64, toTop bool) error {
	if level < AccessFull || (!p.managesFolder && !toTop) {
		p.hidden = true
	}
	names := map[principal]string{}
	if from != to {
		p.ownerItems++
		if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, to).Scan(&p.newOwner); err != nil {
			return err
		}
		var before string
		if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, from).Scan(&before); err != nil {
			return err
		}
		names[principal{PrincipalUser, from}] = before
	}

	entries, err := entriesAbove(ctx, tx, id)
	if err != nil {
		return err
	}
	before, after := audience{}, audience{}
	before.add(entries...)
	after.add(p.folder...)
	for _, e := range entries {
		names[e.principal] = e.name
		if e.fileID == id { // what's shared on the item itself moves along
			after.add(e)
		}
	}
	for _, e := range p.folder {
		names[e.principal] = e.name
	}
	before[principal{PrincipalUser, from}] = AccessFull
	after[principal{PrincipalUser, to}] = AccessFull

	for who, name := range names {
		st, err := p.standingOf(ctx, tx, who)
		if err != nil {
			return err
		}
		// What everyone or the user's role is given counts for them too.
		was, will := max(before[who], before[st.role], before[everyone]), max(after[who], after[st.role], after[everyone])
		if st.all || was == will || will == AccessFull { // the new owner is told apart
			continue
		}
		p.audience = true
		if who != everyone && was == before[everyone] && will == after[everyone] {
			continue // said for everyone
		}
		if _, listed := names[st.role]; listed && was == max(before[st.role], before[everyone]) && will == max(after[st.role], after[everyone]) {
			continue // said for the role
		}
		p.counts[AccessChange{PrincipalKind: who.kind, PrincipalID: who.id, Name: name, From: was.String(), To: will.String()}]++
	}
	return nil
}

func (p *movePreview) standingOf(ctx context.Context, tx *sql.Tx, who principal) (standing, error) {
	if st, ok := p.standings[who]; ok || who == everyone {
		return st, nil
	}
	role := who.id
	var st standing
	if who.kind == PrincipalUser {
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(role_id, 0) FROM users WHERE id = ?`, who.id).Scan(&role); err != nil {
			return st, err
		}
		st.role = principal{PrincipalRole, role}
	}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM role_privileges WHERE role_id = ? AND privilege = ?)`,
		role, PrivFilesAll).Scan(&st.all); err != nil {
		return st, err
	}
	p.standings[who] = st
	return st, nil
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
