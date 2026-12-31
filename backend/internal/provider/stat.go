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

// Statter is implemented by providers that can describe an object without
// sending it.
type Statter interface {
	Provider
	// Stat describes an object. ErrObjectNotFound says for sure that it's gone,
	// or in the provider's own recycle bin.
	Stat(ctx context.Context, creds map[string]string, remoteID string) (ObjectInfo, error)
}

// ErrObjectNotFound is returned by Stat for an object that doesn't exist.
var ErrObjectNotFound = errors.New("the object is no longer at its storage provider")
