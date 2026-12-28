package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Hemantabhusal/break-my-cluster/game/attack"
	"github.com/Hemantabhusal/break-my-cluster/game/game"
	"github.com/Hemantabhusal/break-my-cluster/game/probe"
	"github.com/Hemantabhusal/break-my-cluster/game/web"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

var buildVersion = "dev"

func main() {
	cfg := game.DefaultConfig(buildVersion)

	var (
		executor attack.Executor
		fakeExec *attack.FakeExecutor
	)
	if cfg.FakeMode {
		fakeExec = attack.NewFakeExecutor(time.Now, nil)
		executor = fakeExec
		log.Printf("game server starting in FAKE mode (version=%s)", cfg.Version)
	} else {
		client, err := buildKubeClient()
		if err != nil {
			log.Fatalf("kubernetes client error: %v", err)
		}
		var gitDeployer *attack.GitHubDeployer
		if cfg.GitToken != "" && cfg.FaultyImageTag != "" {
			gitDeployer = attack.NewGitHubDeployer(attack.GitConfig{
				Owner:          cfg.ConfigRepoOwner,
				Repo:           cfg.ConfigRepoName,
				Branch:         cfg.ConfigRepoBranch,
				Token:          cfg.GitToken,
				FaultyImageTag: cfg.FaultyImageTag,
			})
		}
		executor = attack.NewKubeExecutor(client, attack.KubeConfig{
			LoadgenNamespace:    "game",
			FaultPort:           9000,
			TrafficRushDuration: cfg.TrafficRushDuration,
			SlowPodDelay:        cfg.SlowPodDelay,
			SlowPodDuration:     cfg.SlowPodDuration,
			GitDeployer:         gitDeployer,
		})
		log.Printf("game server starting in KUBERNETES mode (version=%s)", cfg.Version)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Ensure a clean starting state whenever the game server restarts.
	initCtx, initCancel := context.WithTimeout(ctx, 10*time.Second)
	if err := executor.StopAll(initCtx); err != nil {
		log.Printf("startup StopAll warning: %v", err)
	}
	initCancel()

	metrics := game.NewMetrics(true)
	engine := game.NewEngine(cfg, executor, metrics, time.Now)
	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           web.NewServer(engine).Handler(),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
	}

	httpProber := probe.NewHTTPProber(cfg.ProbeTimeout, time.Now)

	var wg sync.WaitGroup
	// Round timer + ready pod polling loop (1s).
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				engine.Tick()
				target, _ := engine.ActiveTarget()
				qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
				if count, err := executor.ReadyPods(qCtx, target); err == nil {
					engine.SetReadyPods(count)
				}
				cancel()
			}
		}
	}()

	// Synthetic user prober loop (5 req/s by default while a round is running).
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(cfg.ProbeInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				target, state := engine.ActiveTarget()
				if state != game.StateRunning {
					continue
				}
				var sample probe.Sample
				if cfg.FakeMode {
					sample = fakeProbe(fakeExec, target)
				} else {
					url := cfg.FragilePortalURL
					if target == attack.TargetResilient {
						url = cfg.ResilientPortalURL
					}
					pCtx, cancel := context.WithTimeout(ctx, cfg.ProbeTimeout+200*time.Millisecond)
					sample = httpProber.Probe(pCtx, url)
					cancel()
				}
				engine.RecordProbe(sample)
			}
		}
	}()

	errCh := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		log.Printf("game server listening on %s", cfg.ListenAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		log.Printf("shutdown signal received")
	case err := <-errCh:
		log.Printf("http server error: %v", err)
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	_ = executor.StopAll(shutdownCtx)
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown error: %v", err)
	}
	wg.Wait()
}

func fakeProbe(exec *attack.FakeExecutor, target attack.Target) probe.Sample {
	now := time.Now()
	healthy, latency, reason := exec.SimulatedProbeStatus(target)
	status := http.StatusOK
	if !healthy {
		status = http.StatusServiceUnavailable
	}
	return probe.Sample{
		At:       now,
		Success:  healthy,
		Status:   status,
		Duration: latency,
		Err:      reason,
	}
}

func buildKubeClient() (kubernetes.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		rules := clientcmd.NewDefaultClientConfigLoadingRules()
		cfg, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{}).ClientConfig()
		if err != nil {
			return nil, err
		}
	}
	return kubernetes.NewForConfig(cfg)
}
