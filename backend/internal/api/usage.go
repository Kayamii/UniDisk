package api

import (
	"context"
	"log"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// countFileUsage fills in the used bytes of accounts whose provider can't
// report usage (provider.FileCountedUsage, i.e. S3) from the files UniDisk
// knows on them. It's computed when accounts are read, so it stays right
// after uploads, deletes, scans and removed accounts without bookkeeping.
// On a query error the stored figure is kept and the error logged.
func (s *Server) countFileUsage(ctx context.Context, accounts []*store.Account) {
	var ids []int64
	for _, a := range accounts {
		p, err := s.registry.Get(a.Provider)
		if err != nil {
			continue
		}
		if _, ok := p.(provider.FileCountedUsage); ok {
			ids = append(ids, a.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	used, err := s.store.FileBytesByAccount(ctx, ids)
	if err != nil {
		log.Printf("usage: counting file sizes: %v", err)
		return
	}
	counted := make(map[int64]bool, len(ids))
	for _, id := range ids {
		counted[id] = true
	}
	for _, a := range accounts {
		if counted[a.ID] {
			a.UsedBytes = used[a.ID] // 0 when it holds no known files
		}
	}
}
