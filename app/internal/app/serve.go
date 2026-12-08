package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

func serve(cfg config) error {
	if cfg.WebDir != "" {
		if _, err := os.Stat(filepath.Join(cfg.WebDir, "index.html")); err != nil {
			return fmt.Errorf("serve web UI: %w", err)
		}
	}
	db, err := store.Open(cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()
	dataDirectory, err := dataDir()
	if err != nil {
		return fmt.Errorf("resolve data directory: %w", err)
	}
	if err := os.MkdirAll(dataDirectory, 0o755); err != nil {
		return fmt.Errorf("create data directory %s: %w", dataDirectory, err)
	}
	models, err := db.Models()
	if err != nil {
		return fmt.Errorf("load models: %w", err)
	}
	if err := validateModels(models); err != nil {
		return fmt.Errorf("invalid stored routing configuration: %w", err)
	}
	cfg.Models = models
	cfg.db = db

	p, err := newProxy(cfg)
	if err != nil {
		return err
	}
	if err := p.scopes.load(db); err != nil {
		return fmt.Errorf("load stats: %w", err)
	}
	p.loadGuardrailAllows()
	if err := p.sessionStore().prune(time.Now()); err != nil {
		log.Printf("could not prune expired sessions: %v", err)
	}
	p.loadClaimedKeys()
	if verdicts, verdictErr := openVerdictLog(filepath.Join(dataDirectory, "guardrails-verdicts.jsonl")); verdictErr != nil {
		log.Printf("guardrails: could not open the verdict log: %v", verdictErr)
	} else {
		p.verdicts = verdicts
		defer verdicts.Close()
	}
	// The degradation switch: ORR_DEGRADATION only seeds a state the dashboard has
	// never toggled, so the seed lands before the stored controls are applied.
	p.stats.seedDegradation(cfg.degradationDefault())
	// Every scope restores its own pins and controls: what one key pinned, how it
	// weighs speed against price, and whether its watchdog runs must not leak
	// into another's routing.
	p.applyPersistedControls()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// Exactly one process serves at a time: the holder of the database lease.
	// The campaign runs on its own context so shutdown can keep the lease until
	// the last state is written, then hand it over.
	gate := &leaderGate{}
	p.leadership = gate
	campaignCtx, stopCampaign := context.WithCancel(context.Background())
	defer stopCampaign()
	campaignDone := make(chan struct{})
	go func() {
		defer close(campaignDone)
		newCampaign(db, leaseHolder(), gate, p.promote).run(campaignCtx)
	}()

	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	api := &managementAPI{p: p}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			if !gate.serving() && !gate.await(r.Context(), handoverWait) {
				writeStandby(w)
				return
			}
			api.ServeHTTP(w, r)
			return
		}
		if serveAPIDocs(w, r) {
			return
		}
		p.ServeHTTP(w, r)
	})
	server := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	configureGuardrailEngine(cfg.Guardrails)
	statsDone := make(chan struct{})
	go saveStatsPeriodically(ctx, p.scopes, db, gate, statsDone)
	go pollCredits(ctx, &http.Client{Timeout: 20 * time.Second}, cfg.Upstream, cfg.openRouterKey(), p.stats, gate)
	go prefetchEndpoints(ctx, p)

	p.trackEndpoints = true
	serverErrors := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if !errors.Is(err, http.ErrServerClosed) {
			serverErrors <- err
		}
		close(serverErrors)
	}()

	log.Printf("orr listening on http://%s/v1", cfg.Listen)
	log.Printf("forwarding to %s", strings.TrimRight(cfg.Upstream, "/"))
	// Loop detection ships on in recover mode, which means orr may cut a repeating
	// tail and spend a second upstream request to continue the answer. An operator
	// should read that policy at startup rather than infer it from a cut stream.
	log.Printf("loop detection: %s", cfg.Loop.Mode)
	select {
	case <-ctx.Done():
	case serveErr := <-serverErrors:
		err = serveErr
	}

	// Close the gate first so nothing new is accepted, but keep the lease: a
	// standby must not start writing before this process's last save lands.
	wasServing := gate.serving()
	gate.set(false)
	cancel()
	<-statsDone
	api.stop()
	p.stopDailyBenchmarks()
	// Persist, then hand the lease over, then drain. A standby that took the
	// lease before this save would reload rows this process is about to
	// overwrite, and the requests still in flight here would be recorded in a
	// snapshot nobody keeps.
	var saveErr error
	if wasServing {
		saveErr = p.scopes.save(db)
	}
	stopCampaign()
	<-campaignDone
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	shutdownErr := server.Shutdown(shutdownCtx)
	api.wg.Wait()
	p.routing.waitForRefreshes()
	p.waitForDailyBenchmarks()
	if err != nil {
		return err
	}
	if shutdownErr != nil {
		return shutdownErr
	}
	return saveErr
}

func prefetchEndpoints(ctx context.Context, p *proxy) {
	for model := range p.routing.modelsSnapshot() {
		if ctx.Err() != nil {
			return
		}
		p.routing.refreshEndpoints(model, p.client, p.cfg.Upstream, p.cfg.openRouterKey())
	}
}
