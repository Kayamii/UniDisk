package provider

import (
	"context"
	"errors"
)

// ObjectInfo is what a provider says about an object.
type ObjectInfo struct {
	Size int64
	// Hash tells whether the content is still the same: its type, a colon and
	// the value. "" if the provider has none for it.
	Hash string
}

// Stat describes an object. ErrObjectNotFound says for sure that it's gone, or
// in the provider's own recycle bin; any other failure says nothing about it.
type Stat func(ctx context.Context, remoteID string) (ObjectInfo, error)

// Statter is implemented by providers that can describe objects without
// sending them.
type Statter interface {
	Provider
	// Statter returns a Stat for an account. It's for asking about many objects
	// in a row, over the same connections.
	Statter(ctx context.Context, creds map[string]string) (Stat, error)
}

// ErrObjectNotFound is returned by a Stat for an object that doesn't exist.
var ErrObjectNotFound = errors.New("the object is no longer at its storage provider")
