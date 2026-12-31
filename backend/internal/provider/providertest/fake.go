// Package providertest provides an in-memory storage provider for tests. It
// implements provider.Provider and provider.Lister over a folder tree held in
// memory, pages listings, and lets a test inject failures. It records every
// mutating call so tests can assert that read-only paths never make one.
package providertest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
)

// Fake is an in-memory provider. The zero value is not usable; call New.
type Fake struct {
	name string

	mu       sync.Mutex
	pageSize int
	children map[string][]string // folder id ("" = root) → child ids, in order
	items    map[string]provider.RemoteItem
	parent   map[string]string
	content  map[string][]byte
	nextID   int

	// ListHook, if set, runs before every ListFolder call; a non-nil error
	// is returned from that call instead of a page.
	ListHook func(folderID, pageToken string) error

	// DeleteHook, if set, runs before every Delete call; a non-nil error is
	// returned from that call and the object stays.
	DeleteHook func(remoteID string) error
	// UploadHook runs once Upload has read everything, before it returns.
	UploadHook func()

	// StatHook, if set, runs before every Stat call; a non-nil error is
	// returned from that call.
	StatHook func(remoteID string) error
	NoHash   bool // Stat doesn't know any

	// UsageHook, if set, runs before every Usage call; a non-nil error is
	// returned from that call.
	UsageHook func() error

	// ReadHook, if set, can put something between an object and who reads it.
	ReadHook func(remoteID string, body io.Reader) io.Reader

	// SendHook, if set, runs before a chunk of an upload is stored; a non-nil
	// error is returned from that call. With AfterSend it's returned although
	// the chunk is stored, as if the answer got lost.
	SendHook  func(offset int64) error
	ChunkSize int64 // if set, what StartUpload wants
	AfterSend func(offset int64) error

	sessions map[string][]byte // unfinished uploads
	aborts   []string

	listCalls int
	uploads   []string
	deletes   []string
	ranges    []string
}

// New returns an empty fake named name (its provider identifier).
func New(name string) *Fake {
	return &Fake{
		name:     name,
		pageSize: 100,
		children: map[string][]string{"": nil},
		items:    map[string]provider.RemoteItem{},
		parent:   map[string]string{},
		content:  map[string][]byte{},
		sessions: map[string][]byte{},
	}
}

// SetPageSize sets how many children ListFolder returns per page.
func (f *Fake) SetPageSize(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pageSize = n
}

// AddFolder creates a folder under parent ("" = root) and returns its id.
func (f *Fake) AddFolder(parent, name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := fmt.Sprintf("dir-%d", f.nextID)
	f.put(parent, provider.RemoteItem{ID: id, Name: name, IsDir: true})
	f.children[id] = nil
	return id
}

// AddFile creates a file under parent and returns its id.
func (f *Fake) AddFile(parent, name string, content []byte) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := fmt.Sprintf("file-%d", f.nextID)
	f.put(parent, provider.RemoteItem{
		ID: id, Name: name, Size: int64(len(content)), Downloadable: true,
		ModifiedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	})
	f.content[id] = content
	return id
}

// AddItem adds an arbitrary item (e.g. one that is not downloadable).
func (f *Fake) AddItem(parent string, it provider.RemoteItem) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.put(parent, it)
	if it.IsDir {
		f.children[it.ID] = nil
	}
}

func (f *Fake) put(parent string, it provider.RemoteItem) {
	f.items[it.ID] = it
	f.parent[it.ID] = parent
	f.children[parent] = append(f.children[parent], it.ID)
}

// Rename changes an item's name in the provider.
func (f *Fake) Rename(id, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	it := f.items[id]
	it.Name = name
	f.items[id] = it
}

// Move moves an item to another folder.
func (f *Fake) Move(id, newParent string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old := f.parent[id]
	f.children[old] = without(f.children[old], id)
	f.parent[id] = newParent
	f.children[newParent] = append(f.children[newParent], id)
}

// Remove deletes an item (and, for a folder, its subtree) from the provider,
// as if done outside UniDisk.
func (f *Fake) Remove(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.remove(id)
}

func (f *Fake) remove(id string) {
	for _, c := range f.children[id] {
		f.remove(c)
	}
	p := f.parent[id]
	f.children[p] = without(f.children[p], id)
	delete(f.children, id)
	delete(f.items, id)
	delete(f.parent, id)
	delete(f.content, id)
}

func without(ids []string, id string) []string {
	out := ids[:0:0]
	for _, x := range ids {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}

// ListCalls returns how many ListFolder calls were made.
func (f *Fake) ListCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listCalls
}

// Deletes returns the ids passed to Delete, in order.
func (f *Fake) Deletes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deletes...)
}

// Uploads returns the ids created by Upload, in order.
func (f *Fake) Uploads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.uploads...)
}

// ---- provider.Provider ----

func (f *Fake) Name() string                                 { return f.name }
func (f *Fake) Title() string                                { return "Fake " + f.name }
func (f *Fake) CredentialSchema() []provider.CredentialField { return nil }

func (f *Fake) Verify(_ context.Context, creds map[string]string) (provider.VerifyResult, map[string]string, error) {
	return provider.VerifyResult{DisplayName: f.name + "@example.com"}, creds, nil
}

func (f *Fake) Usage(context.Context, map[string]string) (provider.Usage, error) {
	f.mu.Lock()
	hook := f.UsageHook
	f.mu.Unlock()
	if hook != nil {
		if err := hook(); err != nil {
			return provider.Usage{}, err
		}
	}
	return provider.Usage{QuotaBytes: 1 << 30}, nil
}

// Upload stores the object at the provider root, like the real providers.
func (f *Fake) Upload(_ context.Context, _ map[string]string, name string, _ int64, r io.Reader) (string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	if f.UploadHook != nil {
		f.UploadHook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := fmt.Sprintf("up-%d", f.nextID)
	f.put("", provider.RemoteItem{ID: id, Name: name, Size: int64(len(b)), Downloadable: true})
	f.content[id] = b
	f.uploads = append(f.uploads, id)
	return id, nil
}

// ---- provider.ChunkUploader ----

// StartUpload takes any size of chunks, unless ChunkSize is set.
func (f *Fake) StartUpload(_ context.Context, _ map[string]string, name string, _, chunk int64) (string, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	state := fmt.Sprintf("session-%d/%s", f.nextID, name)
	f.sessions[state] = []byte{}
	if f.ChunkSize > 0 {
		chunk = f.ChunkSize
	}
	return state, chunk, nil
}

func (f *Fake) SendChunk(_ context.Context, _ map[string]string, state string, offset, size int64, chunk []byte) (string, string, error) {
	f.mu.Lock()
	before, after := f.SendHook, f.AfterSend
	f.mu.Unlock()
	if before != nil {
		if err := before(offset); err != nil {
			return "", "", err
		}
	}
	id, err := f.storeChunk(state, offset, size, chunk)
	if err == nil && after != nil {
		err = after(offset)
	}
	if err != nil {
		return "", "", err
	}
	return state, id, nil
}

func (f *Fake) storeChunk(state string, offset, size int64, chunk []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	got, ok := f.sessions[state]
	if !ok {
		return "", provider.UploadGone(errors.New("fake: no such session"))
	}
	if offset > int64(len(got)) {
		return "", fmt.Errorf("fake: chunk at %d, but only %d bytes so far", offset, len(got))
	}
	got = append(got[:offset:offset], chunk...)
	if int64(len(got)) < size {
		f.sessions[state] = got
		return "", nil
	}
	delete(f.sessions, state)
	_, name, _ := strings.Cut(state, "/")
	f.nextID++
	id := fmt.Sprintf("up-%d", f.nextID)
	f.put("", provider.RemoteItem{ID: id, Name: name, Size: size, Downloadable: true})
	f.content[id] = got
	f.uploads = append(f.uploads, id)
	return id, nil
}

func (f *Fake) AbortUpload(_ context.Context, _ map[string]string, state string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aborts = append(f.aborts, state)
	delete(f.sessions, state)
	return nil
}

// Sessions returns how many uploads are unfinished, and Aborts which were
// aborted.
func (f *Fake) Sessions() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sessions)
}

func (f *Fake) Aborts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.aborts...)
}

// Content returns an object's bytes.
func (f *Fake) Content(id string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.content[id]
}

func (f *Fake) Download(_ context.Context, _ map[string]string, remoteID string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.content[remoteID]
	if !ok {
		return nil, errors.New("fake: no such object")
	}
	return f.body(remoteID, b), nil
}

func (f *Fake) body(id string, b []byte) io.ReadCloser {
	var r io.Reader = bytes.NewReader(b)
	if f.ReadHook != nil {
		r = f.ReadHook(id, r)
	}
	return io.NopCloser(r)
}

// DownloadRange implements provider.RangeReader.
func (f *Fake) DownloadRange(_ context.Context, _ map[string]string, remoteID string, offset, length, size int64) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.content[remoteID]
	if !ok {
		return nil, errors.New("fake: no such object")
	}
	f.ranges = append(f.ranges, provider.RangeHeader(offset, length))
	if size != int64(len(b)) {
		return nil, provider.ErrContentChanged
	}
	return f.body(remoteID, b[offset:offset+length]), nil
}

// Ranges returns the parts asked for with DownloadRange, in order.
func (f *Fake) Ranges() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ranges...)
}

func (f *Fake) Delete(_ context.Context, _ map[string]string, remoteID string) error {
	f.mu.Lock()
	hook := f.DeleteHook
	f.mu.Unlock()
	if hook != nil {
		if err := hook(remoteID); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, remoteID)
	f.remove(remoteID)
	return nil
}

// ---- provider.Lister ----

// ListFolder pages a folder's children; the page token is the offset.
func (f *Fake) ListFolder(ctx context.Context, _ map[string]string, folderID, pageToken string) ([]provider.RemoteItem, string, error) {
	f.mu.Lock()
	f.listCalls++
	hook := f.ListHook
	f.mu.Unlock()
	if hook != nil {
		if err := hook(folderID, pageToken); err != nil {
			return nil, "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	ids, ok := f.children[folderID]
	if !ok {
		return nil, "", provider.ErrFolderNotFound
	}
	offset := 0
	if pageToken != "" {
		n, err := strconv.Atoi(pageToken)
		if err != nil {
			return nil, "", fmt.Errorf("fake: bad page token %q", pageToken)
		}
		offset = n
	}
	if offset > len(ids) {
		offset = len(ids)
	}
	end := min(offset+f.pageSize, len(ids))
	page := make([]provider.RemoteItem, 0, end-offset)
	for _, id := range ids[offset:end] {
		page = append(page, f.items[id])
	}
	next := ""
	if end < len(ids) {
		next = strconv.Itoa(end)
	}
	return page, next, nil
}

// Tree returns "path → id" for every item, for debugging assertions.
func (f *Fake) Tree() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	var walk func(folder, prefix string)
	walk = func(folder, prefix string) {
		for _, id := range f.children[folder] {
			it := f.items[id]
			out = append(out, prefix+it.Name)
			if it.IsDir {
				walk(id, prefix+it.Name+"/")
			}
		}
	}
	walk("", "/")
	sort.Strings(out)
	return out
}

// Edit replaces a file's content, as if done outside UniDisk.
func (f *Fake) Edit(id string, content []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	it := f.items[id]
	it.Size, it.ModifiedAt = int64(len(content)), it.ModifiedAt.Add(time.Hour)
	f.items[id], f.content[id] = it, content
}

// Statter implements provider.Statter. The hash is a new one after Edit, also if
// the content is the same.
func (f *Fake) Statter(context.Context, map[string]string) (provider.Stat, error) {
	return f.stat, nil
}

func (f *Fake) stat(_ context.Context, remoteID string) (provider.ObjectInfo, error) {
	f.mu.Lock()
	hook := f.StatHook
	f.mu.Unlock()
	if hook != nil {
		if err := hook(remoteID); err != nil {
			return provider.ObjectInfo{}, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	it, ok := f.items[remoteID]
	if !ok {
		return provider.ObjectInfo{}, provider.ErrObjectNotFound
	}
	if f.NoHash {
		return provider.ObjectInfo{Size: it.Size}, nil
	}
	return provider.ObjectInfo{Size: it.Size, Hash: fmt.Sprintf("fake:%d", it.ModifiedAt.Unix())}, nil
}
