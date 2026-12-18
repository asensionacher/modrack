package main

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/asensionacher/tfplatform/internal/catalog"
	"github.com/asensionacher/tfplatform/internal/gitsource"
	"github.com/asensionacher/tfplatform/internal/provider"
	"github.com/asensionacher/tfplatform/internal/registry"
	"github.com/asensionacher/tfplatform/internal/tfstate"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	authenticator, err := auth.New(os.Getenv("REGISTRY_TOKENS"))
	if err != nil {
		return err
	}
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return errors.New("database connection failed")
	}
	store := catalog.Postgres{Pool: pool}
	if err := store.Migrate(ctx); err != nil {
		return errors.New("database initialization failed")
	}
	identityStore := auth.Postgres{Pool: pool}
	if err := identityStore.Migrate(ctx); err != nil {
		return errors.New("identity database initialization failed")
	}
	states := &tfstate.Store{Pool: pool}
	if err := states.Migrate(ctx); err != nil {
		return errors.New("state database initialization failed")
	}
	if err := identityStore.Bootstrap(ctx, os.Getenv("BOOTSTRAP_ADMIN_USERNAME"), os.Getenv("BOOTSTRAP_ADMIN_PASSWORD")); err != nil {
		return err
	}
	origin := os.Getenv("PUBLIC_ORIGIN")
	if origin == "" {
		origin = "http://localhost:8080"
	}
	sessions, err := auth.NewSessions(identityStore, identityStore, origin)
	if err != nil {
		return err
	}
	hosts := os.Getenv("GIT_ALLOWED_HOSTS")
	if hosts == "" {
		hosts = "github.com,dev.azure.com"
	}
	git, err := gitsource.New(hosts, os.Getenv("GIT_CREDENTIALS"))
	if err != nil {
		return err
	}
	cacheDir := os.Getenv("GIT_CACHE_DIR")
	if cacheDir == "" {
		cacheDir, err = filepath.Abs(".local/git")
		if err != nil {
			return err
		}
	}
	cache, err := gitsource.NewCache(git, cacheDir)
	if err != nil {
		return err
	}
	providers := provider.Postgres{Pool: pool}
	if err := providers.Migrate(ctx); err != nil {
		return errors.New("provider database initialization failed")
	}
	providerDir := os.Getenv("PROVIDER_DATA_DIR")
	if providerDir == "" {
		providerDir, err = filepath.Abs(".local/providers")
		if err != nil {
			return err
		}
	}
	artifacts, err := provider.NewArtifacts(filepath.Join(providerDir, "artifacts"))
	if err != nil {
		return err
	}
	signingKey, err := provider.LoadOrCreateSigningKey(filepath.Join(providerDir, "signing"))
	if err != nil {
		return err
	}
	var grantKey [32]byte
	if _, err := rand.Read(grantKey[:]); err != nil {
		return err
	}
	interval := 24 * time.Hour
	if raw := os.Getenv("GIT_SYNC_INTERVAL"); raw != "" {
		interval, err = time.ParseDuration(raw)
		if err != nil || interval < time.Second {
			return errors.New("GIT_SYNC_INTERVAL must be a duration of at least one second")
		}
	}
	host := os.Getenv("MODULE_REGISTRY_HOST")
	if host == "" {
		host = "tf.registry.lan"
	}
	parsedHost, err := url.Parse("https://" + host)
	if err != nil || parsedHost.Host != host || parsedHost.Hostname() == "" || parsedHost.User != nil ||
		parsedHost.Path != "" || parsedHost.RawQuery != "" || parsedHost.Fragment != "" {
		return errors.New("MODULE_REGISTRY_HOST must be a hostname with an optional port")
	}
	execPath, err := exec.CommandContext(ctx, "git", "--exec-path").Output()
	if err != nil {
		return errors.New("Git is required")
	}
	gitBackend := filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend")
	if info, err := os.Stat(gitBackend); err != nil || info.IsDir() || info.Mode()&0111 == 0 {
		return errors.New("Git smart HTTP backend is required")
	}
	go synchronizeGit(ctx, store, cache, interval)
	go synchronizeProviders(ctx, providers, cache, interval)
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	srv := &http.Server{
		Addr: addr, Handler: registry.Server{Store: store, Auth: authenticator, Sessions: sessions, Users: identityStore, TerraformAuth: identityStore, PersonalTokens: identityStore, Git: cache, GitCache: cache, GitBackend: gitBackend, StaticDir: os.Getenv("STATIC_DIR"), ModuleRegistryHost: host, Providers: &providers, ProviderArtifacts: artifacts, ProviderSigningKey: signingKey, ProviderGrantKey: grantKey, States: states}.Routes(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Minute, WriteTimeout: 6 * time.Minute, IdleTimeout: 60 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Printf("Registry listening on %s", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func synchronizeGit(ctx context.Context, store catalog.Store, cache *gitsource.Cache, interval time.Duration) {
	run := func() {
		modules, err := store.Modules(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Print("Could not load modules for Git synchronization")
			}
			return
		}
		synced := make(map[string]bool)
		for _, module := range modules {
			if ctx.Err() != nil {
				return
			}
			if !synced[module.Repository] {
				if err := cache.Sync(ctx, module.Repository); err != nil {
					log.Printf("Git synchronization failed for %s/%s/%s", module.Namespace, module.Name, module.Provider)
				}
				synced[module.Repository] = true
			}
			selections, err := store.Selections(ctx, module.Namespace, module.Name, module.Provider)
			if err != nil {
				log.Printf("Could not load published versions for %s/%s/%s", module.Namespace, module.Name, module.Provider)
				continue
			}
			for _, selection := range selections {
				if err := cache.EnsureSnapshot(ctx, module.Repository, selection.Commit); err != nil {
					log.Printf("Could not prepare version %s of %s/%s/%s", selection.Version, module.Namespace, module.Name, module.Provider)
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
