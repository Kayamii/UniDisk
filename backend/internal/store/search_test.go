package store

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func (f *accessFixture) search(t *testing.T, c Caller, q SearchQuery) string {
	t.Helper()
	if q.Limit == 0 {
		q.Limit = 100
	}
	files, next, err := f.st.Search(context.Background(), c, q)
	if err != nil {
		t.Fatalf("search %+v: %v", q, err)
	}
	if next != nil {
		t.Errorf("search %+v: more results promised", q)
	}
	var out []string
	for _, file := range files {
		out = append(out, file.Name)
	}
	return strings.Join(out, " ")
}

func TestSearchFilters(t *testing.T) {
	f := newAccessFixture(t)
	mustExec(t, f.st.db, `DELETE FROM files`)
	for i := 1; i <= 2; i++ {
		mustExec(t, f.st.db, `INSERT INTO accounts (id, user_id, provider, display_name, credentials_json) VALUES (?, ?, 's3', 'a', 'x')`, i, f.alice.UserID)
	}
	for _, row := range []struct {
		name, mime string
		dir        bool
		size       int64
		account    any
		updated    string
		provider   any // provider_modified_at
	}{
		{"Reports", "inode/directory", true, 0, nil, "2026-01-01 00:00:00", nil},
		{"Report 2025.pdf", "application/pdf", false, 5000, 1, "2026-02-01 00:00:00", nil},
		{"report_final.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", false, 900, 2, "2026-03-01 00:00:00", nil},
		// Changed in UniDisk's index recently, by its owner long ago; times in
		// other formats and zones.
		{"beach 100%.jpg", "image/jpeg", false, 70000, 1, "2026-06-01 00:00:00", "2020-05-05 23:30:00.123456789-02:00"},
		{"beach 100x.jpg", "image/jpeg", false, 80000, 2, "2026-04-01 10:00:00.5+00:00", nil},
	} {
		mustExec(t, f.st.db, `INSERT INTO files (user_id, name, mime_type, is_dir, size_bytes, account_id, updated_at, provider_modified_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, f.alice.UserID, row.name, row.mime, row.dir, row.size, row.account, row.updated, row.provider)
	}
	n := func(v int64) *int64 { return &v }
	at := func(v string) *time.Time {
		d, err := time.Parse(time.RFC3339, v)
		if err != nil {
			t.Fatal(err)
		}
		return &d
	}
	for what, c := range map[string]struct {
		q    SearchQuery
		want string
	}{
		"name, newest first":        {SearchQuery{Name: "report"}, "report_final.docx Report 2025.pdf Reports"},
		"every word, in any order":  {SearchQuery{Name: "2025  REPORT"}, "Report 2025.pdf"},
		"files":                     {SearchQuery{Name: "report", Type: TypeFile}, "report_final.docx Report 2025.pdf"},
		"folders":                   {SearchQuery{Type: TypeFolder}, "Reports"},
		"documents":                 {SearchQuery{Type: "document"}, "report_final.docx Report 2025.pdf"},
		"images":                    {SearchQuery{Type: "image"}, "beach 100x.jpg beach 100%.jpg"},
		"% is only a character":     {SearchQuery{Name: "100%"}, "beach 100%.jpg"},
		"so is _":                   {SearchQuery{Name: "t_f"}, "report_final.docx"},
		"account":                   {SearchQuery{AccountIDs: []int64{2}}, "beach 100x.jpg report_final.docx"},
		"accounts":                  {SearchQuery{AccountIDs: []int64{1, 2}, Type: "document"}, "report_final.docx Report 2025.pdf"},
		"at least":                  {SearchQuery{MinSize: n(5000), Sort: SortSize}, "beach 100x.jpg beach 100%.jpg Report 2025.pdf"},
		"at most, never folders":    {SearchQuery{MaxSize: n(5000), Sort: SortSize, Ascending: true}, "report_final.docx Report 2025.pdf"},
		"modified after":            {SearchQuery{After: at("2026-03-01T00:00:00Z")}, "beach 100x.jpg report_final.docx"},
		"modified before":           {SearchQuery{Before: at("2025-12-31T00:00:00Z")}, "beach 100%.jpg"},
		"the provider's time, zone": {SearchQuery{After: at("2020-05-06T01:30:00Z"), Before: at("2020-05-06T01:30:00Z")}, "beach 100%.jpg"},
		"by name, whatever the case": {SearchQuery{Sort: SortName, Ascending: true},
			"beach 100%.jpg beach 100x.jpg Report 2025.pdf report_final.docx Reports"},
	} {
		if got := f.search(t, f.alice, c.q); got != c.want {
			t.Errorf("%s: %s\nwant %s", what, got, c.want)
		}
	}
	if got := f.search(t, f.carol, SearchQuery{Name: "e"}); got != "" {
		t.Errorf("Carol finds Alice's %s", got)
	}
}

// Paging returns every match exactly once in every order, also when many have
// the same time, size or name, and for someone who can only see a few.
func TestSearchPages(t *testing.T) {
	f := newAccessFixture(t)
	mustExec(t, f.st.db, `DELETE FROM files`)
	const total, bobs = 2*searchChecked + 100, 3
	tx, err := f.st.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range total {
		owner := f.alice.UserID
		if i%2000 == 7 {
			owner = f.bob.UserID
		}
		if _, err := tx.Exec(`INSERT INTO files (user_id, name, size_bytes, updated_at) VALUES (?, ?, ?, ?)`,
			owner, fmt.Sprintf("n%d.txt", i%50), i%10, fmt.Sprintf("2026-01-01 00:00:%02d", i%30)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	all := f.carol
	all.All = true
	for _, sort := range []string{SortModified, SortName, SortSize} {
		for _, asc := range []bool{false, true} {
			for _, who := range []struct {
				name   string
				caller Caller
				want   int
			}{{"admin", all, total}, {"bob", f.bob, bobs}} {
				q := SearchQuery{Name: "txt", Sort: sort, Ascending: asc, Limit: 200}
				seen, pages := map[int64]bool{}, 0
				var before *File
				for {
					files, next, err := f.st.Search(context.Background(), who.caller, q)
					if err != nil {
						t.Fatal(err)
					}
					pages++
					for _, file := range files {
						if seen[file.ID] {
							t.Fatalf("%s by %s asc=%v: %d twice", who.name, sort, asc, file.ID)
						}
						seen[file.ID] = true
						if before != nil && !inOrder(before, file, sort, asc) {
							t.Fatalf("%s by %s asc=%v: %+v before %+v", who.name, sort, asc, before, file)
						}
						before = file
					}
					if next == nil {
						break
					}
					q.From = next
				}
				if len(seen) != who.want || pages > total/200+1 {
					t.Errorf("%s by %s asc=%v: %d results in %d pages, want %d", who.name, sort, asc, len(seen), pages, who.want)
				}
			}
		}
	}
}

func inOrder(a, b *File, sort string, asc bool) bool {
	if !asc {
		a, b = b, a
	}
	c := a.UpdatedAt.Compare(b.UpdatedAt)
	switch sort {
	case SortName:
		c = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	case SortSize:
		c = cmp.Compare(a.SizeBytes, b.SizeBytes)
	}
	return c < 0 || c == 0 && a.ID < b.ID
}

// Whether there's a next page must not tell of items the caller can't see.
func TestSearchDoesNotRevealHiddenMatches(t *testing.T) {
	f := newAccessFixture(t)
	for _, q := range []SearchQuery{{Name: "bob", Limit: 1}, {Name: "txt", Limit: 1}, {Name: "alice", Limit: 1}, {Type: TypeFile, Limit: 1}} {
		for _, asc := range []bool{false, true} {
			q.Ascending = asc
			// Bob sees bob.txt only, not bob-notes.txt, alice.txt or plan.txt.
			if _, next, err := f.st.Search(context.Background(), f.bob, q); err != nil || next != nil {
				t.Errorf("%+v: next page %+v, %v", q, next, err)
			}
		}
	}
}

func TestSearchIndexedContentSharedWithTheCaller(t *testing.T) {
	f := newAccessFixture(t)
	mustExec(t, f.st.db, `INSERT INTO accounts (id, user_id, provider, display_name, credentials_json) VALUES (1, ?, 's3', 'a', 'x')`, f.alice.UserID)
	mustExec(t, f.st.db, `UPDATE files SET account_id = 1 WHERE origin = 'discovered'`)
	if got := f.search(t, f.bob, SearchQuery{Name: "found"}); got != "" {
		t.Errorf("not shared, but found: %s", got)
	}
	f.share(t, f.indexed, PrincipalRole, f.team, PermissionView)
	if got := f.search(t, f.bob, SearchQuery{Name: "found"}); got != "found.txt" {
		t.Errorf("shared with Bob's role: %q", got)
	}
	if got := f.search(t, f.carol, SearchQuery{Name: "found"}); got != "" {
		t.Errorf("not shared with Carol, but found: %s", got)
	}
	f.share(t, f.foundFile, PrincipalUser, f.carol.UserID, PermissionView)
	if got := f.search(t, f.carol, SearchQuery{Name: "found"}); got != "found.txt" {
		t.Errorf("the file itself is shared with Carol: %q", got)
	}
}

func TestFolderPath(t *testing.T) {
	f := newAccessFixture(t)
	path := func(c Caller, id int64) string {
		t.Helper()
		folders, err := f.st.FolderPath(context.Background(), c, id)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range folders {
			shared := ""
			if p.Shared {
				shared = " shared"
			}
			out = append(out, p.Name+":"+p.Access+shared)
		}
		return strings.Join(out, "/")
	}
	admin := Caller{UserID: f.carol.UserID, All: true}
	f.share(t, f.plans, PrincipalUser, f.bob.UserID, PermissionEdit)
	for _, c := range []struct {
		name   string
		caller Caller
		want   string
	}{
		{"owner", f.alice, "Projects:full/Plans:full shared"},
		{"files.all", admin, "Projects:full/Plans:full shared"},
		{"shared below: the folder above stays unknown", f.bob, "Plans:edit"},
		{"nobody", f.carol, ""},
	} {
		if got := path(c.caller, f.plans); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// Parent links in a circle end.
	mustExec(t, f.st.db, `UPDATE files SET parent_id = ? WHERE id = ?`, f.plans, f.projects)
	if got := path(admin, f.plans); got != "Projects:full/Plans:full shared" {
		t.Errorf("circle: %q", got)
	}
}
