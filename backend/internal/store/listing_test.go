package store

import (
	"context"
	"strings"
	"testing"
)

func TestListingOrder(t *testing.T) {
	f := newAccessFixture(t)
	dir := f.folder(t, f.alice, nil, "Mixed")
	for _, row := range []struct {
		name, mime string
		dir        bool
		size       int64
		updated    string
		provider   any
	}{
		// A folder's stored size must not matter.
		{"sub-b", "inode/directory", true, 5, "2026-01-01 00:00:00", nil},
		{"Sub-a", "inode/directory", true, 0, "2026-03-01 00:00:00", nil},
		{"b.pdf", "application/pdf", false, 300, "2026-02-01 00:00:00", nil},
		{"A.txt", "text/plain", false, 100, "2026-04-01 00:00:00", nil},
		{"c.jpg", "image/jpeg", false, 200, "2026-06-01 00:00:00", "2020-01-01 00:00:00"}, // the provider's date counts
		{"d.pdf", "application/pdf", false, 300, "2026-02-01 00:00:00", nil},
	} {
		mustExec(t, f.st.db, `INSERT INTO files (user_id, parent_id, name, mime_type, is_dir, size_bytes, updated_at, provider_modified_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, f.alice.UserID, dir, row.name, row.mime, row.dir, row.size, row.updated, row.provider)
	}
	for _, c := range []struct {
		l    Listing
		want string
	}{
		{Listing{}, "Sub-a sub-b A.txt b.pdf c.jpg d.pdf"},
		{Listing{Descending: true}, "sub-b Sub-a d.pdf c.jpg b.pdf A.txt"},
		{Listing{Sort: SortSize, Descending: true}, "Sub-a sub-b b.pdf d.pdf c.jpg A.txt"},
		{Listing{Sort: SortSize}, "Sub-a sub-b A.txt c.jpg b.pdf d.pdf"},
		{Listing{Sort: SortModified, Descending: true}, "Sub-a sub-b A.txt b.pdf d.pdf c.jpg"},
		{Listing{Sort: SortModified}, "sub-b Sub-a c.jpg b.pdf d.pdf A.txt"},
		{Listing{Sort: SortType}, "Sub-a sub-b b.pdf d.pdf A.txt c.jpg"}, // documents, the PDFs together, then images
		{Listing{Type: "document"}, "A.txt b.pdf d.pdf"},
		{Listing{Type: "image", Sort: SortSize}, "c.jpg"},
		{Listing{Type: TypeFolder}, "Sub-a sub-b"},
		{Listing{Type: TypeFile, Limit: 2, Offset: 1}, "b.pdf c.jpg"},
		{Listing{Sort: SortSize, Descending: true, Limit: 2, Offset: 3}, "d.pdf c.jpg"}, // equal sizes keep one order across pages
	} {
		files, err := f.st.ListChildren(context.Background(), &dir, c.l)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, x := range files {
			got = append(got, x.Name)
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%+v: %s, want %s", c.l, g, c.want)
		}
	}
	home, err := f.st.ListRootOwnedBy(context.Background(), f.alice.UserID, Listing{Type: TypeFile})
	if err != nil || len(home) != 1 || home[0].ID != f.aliceRoot {
		t.Errorf("files at alice's top level: %v %v", home, err)
	}
}
