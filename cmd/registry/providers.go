package main

import (
	"context"
	"log"
	"time"

	"github.com/asensionacher/tfplatform/internal/gitsource"
	"github.com/asensionacher/tfplatform/internal/provider"
)

func synchronizeProviders(ctx context.Context, store provider.Postgres, cache *gitsource.Cache, interval time.Duration) {
	run := func() {
		items, err := store.List(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Print("Could not load providers for Git synchronization")
			}
			return
		}
		seen := map[string]bool{}
		for _, item := range items {
			if ctx.Err() != nil {
				return
			}
			if !seen[item.Repository] {
				if err := cache.Sync(ctx, item.Repository); err != nil {
					log.Printf("Git synchronization failed for provider %s/%s/%s", item.Host, item.Namespace, item.Name)
				}
				seen[item.Repository] = true
			}
			for _, version := range item.Versions {
				if err := cache.EnsureSnapshot(ctx, item.Repository, version.Commit); err != nil {
					log.Printf("Could not prepare provider version %s of %s/%s/%s", version.Version, item.Host, item.Namespace, item.Name)
				}
			}
		}
	}
	run()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}
