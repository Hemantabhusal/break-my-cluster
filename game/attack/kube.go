package attack

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

const portalLabelSelector = "app=portal"

// KubeConfig configures Kubernetes attack parameters and timeouts.
type KubeConfig struct {
	LoadgenNamespace    string
	FaultPort           int
	TrafficRushDuration time.Duration
	SlowPodDelay        time.Duration
	SlowPodDuration     time.Duration
	FaultHTTPClient     *http.Client
	FaultURLForPod      func(pod *corev1.Pod) string
	GitDeployer         *GitHubDeployer
}

// KubeExecutor runs real cluster attacks scoped strictly to portal-fragile, portal-resilient and loadgen.
type KubeExecutor struct {
	client kubernetes.Interface
	cfg    KubeConfig
	pick   func(n int) int

	mu         sync.Mutex
	rushCancel context.CancelFunc
}

// NewKubeExecutor creates an executor backed by a Kubernetes clientset.
func NewKubeExecutor(client kubernetes.Interface, cfg KubeConfig) *KubeExecutor {
	if cfg.LoadgenNamespace == "" {
		cfg.LoadgenNamespace = "game"
	}
	if cfg.FaultPort <= 0 {
		cfg.FaultPort = 9000
	}
	if cfg.TrafficRushDuration <= 0 {
		cfg.TrafficRushDuration = 45 * time.Second
	}
	if cfg.SlowPodDelay <= 0 {
		cfg.SlowPodDelay = 3 * time.Second
	}
	if cfg.SlowPodDuration <= 0 {
		cfg.SlowPodDuration = 30 * time.Second
	}
	if cfg.FaultHTTPClient == nil {
		cfg.FaultHTTPClient = &http.Client{Timeout: 3 * time.Second}
	}
	if cfg.FaultURLForPod == nil {
		port := cfg.FaultPort
		cfg.FaultURLForPod = func(pod *corev1.Pod) string {
			return fmt.Sprintf("http://%s:%d/fault/delay", pod.Status.PodIP, port)
		}
	}
	return &KubeExecutor{
		client: client,
		cfg:    cfg,
		pick:   rand.IntN,
	}
}

// Execute performs one fixed attack against target.
func (k *KubeExecutor) Execute(ctx context.Context, target Target, kind Kind) (Result, error) {
	ns, err := NamespaceFor(target)
	if err != nil {
		return Result{}, err
	}

	switch kind {
	case KindKillPod:
		return k.killPod(ctx, ns)
	case KindTrafficRush:
		return k.trafficRush(ctx, target)
	case KindSlowPod:
		return k.slowPod(ctx, ns)
	case KindBadRelease:
		return k.badRelease(ctx, target)
	default:
		return Result{}, fmt.Errorf("unknown attack %q", kind)
	}
}

func (k *KubeExecutor) killPod(ctx context.Context, namespace string) (Result, error) {
	ready, err := k.listReadyPods(ctx, namespace)
	if err != nil {
		return Result{}, err
	}
	if len(ready) == 0 {
		return Result{}, ErrNoReadyPods
	}

	victim := ready[k.pick(len(ready))]
	var zero int64
	err = k.client.CoreV1().Pods(namespace).Delete(ctx, victim.Name, metav1.DeleteOptions{
		GracePeriodSeconds: &zero,
	})
	if err != nil {
		return Result{}, fmt.Errorf("delete pod %s/%s: %w", namespace, victim.Name, err)
	}
	return Result{Summary: fmt.Sprintf("Deleted pod %s", victim.Name)}, nil
}

func (k *KubeExecutor) trafficRush(ctx context.Context, target Target) (Result, error) {
	deployName, err := LoadgenDeploymentFor(target)
	if err != nil {
		return Result{}, err
	}
	if err := k.scaleDeployment(ctx, deployName, 1); err != nil {
		return Result{}, err
	}

	// Automatically return the load generator to zero replicas after TrafficRushDuration.
	timerCtx, cancel := context.WithCancel(context.Background())
	k.mu.Lock()
	if k.rushCancel != nil {
		k.rushCancel()
	}
	k.rushCancel = cancel
	k.mu.Unlock()

	go func() {
		defer cancel()
		timer := time.NewTimer(k.cfg.TrafficRushDuration)
		defer timer.Stop()
		select {
		case <-timerCtx.Done():
			return
		case <-timer.C:
			scaleCtx, scaleCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer scaleCancel()
			if err := k.scaleDeployment(scaleCtx, deployName, 0); err != nil {
				log.Printf("auto-stop %s error: %v", deployName, err)
			}
		}
	}()

	return Result{
		Summary: fmt.Sprintf("Scaled %s to 1 for %ds", deployName, int(k.cfg.TrafficRushDuration.Seconds())),
	}, nil
}

func (k *KubeExecutor) slowPod(ctx context.Context, namespace string) (Result, error) {
	ready, err := k.listReadyPods(ctx, namespace)
	if err != nil {
		return Result{}, err
	}
	candidates := make([]corev1.Pod, 0, len(ready))
	for _, p := range ready {
		if p.Status.PodIP != "" {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return Result{}, ErrNoReadyPods
	}

	victim := candidates[k.pick(len(candidates))]
	payload, err := json.Marshal(map[string]int{
		"delay_ms":   int(k.cfg.SlowPodDelay.Milliseconds()),
		"duration_s": int(k.cfg.SlowPodDuration.Seconds()),
	})
	if err != nil {
		return Result{}, err
	}

	url := k.cfg.FaultURLForPod(&victim)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return Result{}, fmt.Errorf("build fault request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := k.cfg.FaultHTTPClient.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("call fault port on %s: %w", victim.Name, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("fault port on %s returned HTTP %d", victim.Name, resp.StatusCode)
	}

	return Result{
		Summary: fmt.Sprintf("Delayed pod %s by %dms for %ds", victim.Name, k.cfg.SlowPodDelay.Milliseconds(), int(k.cfg.SlowPodDuration.Seconds())),
	}, nil
}

func (k *KubeExecutor) badRelease(ctx context.Context, target Target) (Result, error) {
	if k.cfg.GitDeployer == nil || !k.cfg.GitDeployer.Enabled() {
		return Result{}, fmt.Errorf("bad release not configured (missing GAME_GIT_TOKEN or GAME_FAULTY_IMAGE_TAG)")
	}
	commitSHA, err := k.cfg.GitDeployer.DeployBadRelease(ctx, target)
	if err != nil {
		return Result{}, err
	}
	k.triggerArgoRefresh(ctx, target)
	return Result{
		Summary: fmt.Sprintf("Committed faulty tag %s to %s overlay (%s)", k.cfg.GitDeployer.cfg.FaultyImageTag, target, commitSHA),
	}, nil
}

// RevertBadRelease clears the faulty image override in the config repo and refreshes Argo CD.
func (k *KubeExecutor) RevertBadRelease(ctx context.Context, target Target) (Result, error) {
	if k.cfg.GitDeployer == nil {
		return Result{}, fmt.Errorf("git revert not configured")
	}
	commitSHA, err := k.cfg.GitDeployer.RevertBadRelease(ctx, target)
	if err != nil {
		return Result{}, err
	}
	k.triggerArgoRefresh(ctx, target)
	return Result{
		Summary: fmt.Sprintf("Reverted %s overlay in config repo (%s)", target, commitSHA),
	}, nil
}

// triggerArgoRefresh annotates the fixed Argo CD Application to sync immediately instead of waiting for polling.
func (k *KubeExecutor) triggerArgoRefresh(ctx context.Context, target Target) {
	appName, err := NamespaceFor(target)
	if err != nil {
		return
	}
	restClient := k.client.Discovery().RESTClient()
	if restClient == nil {
		return
	}
	patch := []byte(`{"metadata":{"annotations":{"argocd.argoproj.io/refresh":"hard"}}}`)
	_ = restClient.Patch(types.MergePatchType).
		AbsPath("/apis/argoproj.io/v1alpha1/namespaces/argocd/applications", appName).
		Body(patch).
		Do(ctx).
		Error()
}

// StopAll cancels active rush timers, returns both load generators to 0 replicas, and clears delays on all portal pods.
func (k *KubeExecutor) StopAll(ctx context.Context) error {
	k.mu.Lock()
	if k.rushCancel != nil {
		k.rushCancel()
		k.rushCancel = nil
	}
	k.mu.Unlock()

	var firstErr error
	for _, target := range []Target{TargetFragile, TargetResilient} {
		deployName, _ := LoadgenDeploymentFor(target)
		if err := k.scaleDeployment(ctx, deployName, 0); err != nil && !apierrors.IsNotFound(err) && firstErr == nil {
			firstErr = err
		}

		ns, _ := NamespaceFor(target)
		pods, err := k.client.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{
			LabelSelector: portalLabelSelector,
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for i := range pods.Items {
			p := &pods.Items[i]
			if p.Status.Phase != corev1.PodRunning || p.Status.PodIP == "" || p.DeletionTimestamp != nil {
				continue
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodDelete, k.cfg.FaultURLForPod(p), nil)
			if err != nil {
				continue
			}
			resp, err := k.cfg.FaultHTTPClient.Do(req)
			if err == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
				_ = resp.Body.Close()
			}
		}
	}
	return firstErr
}

// ReadyPods counts currently Running and Ready portal pods in target's namespace.
func (k *KubeExecutor) ReadyPods(ctx context.Context, target Target) (int, error) {
	ns, err := NamespaceFor(target)
	if err != nil {
		return 0, err
	}
	ready, err := k.listReadyPods(ctx, ns)
	if err != nil {
		return 0, err
	}
	return len(ready), nil
}

func (k *KubeExecutor) listReadyPods(ctx context.Context, namespace string) ([]corev1.Pod, error) {
	pods, err := k.client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: portalLabelSelector,
	})
	if err != nil {
		return nil, fmt.Errorf("list pods in %s: %w", namespace, err)
	}
	ready := make([]corev1.Pod, 0, len(pods.Items))
	for i := range pods.Items {
		if isPodReady(&pods.Items[i]) {
			ready = append(ready, pods.Items[i])
		}
	}
	return ready, nil
}

func (k *KubeExecutor) scaleDeployment(ctx context.Context, name string, replicas int32) error {
	scale, err := k.client.AppsV1().Deployments(k.cfg.LoadgenNamespace).GetScale(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if scale.Spec.Replicas == replicas {
		return nil
	}
	scale.Spec.Replicas = replicas
	_, err = k.client.AppsV1().Deployments(k.cfg.LoadgenNamespace).UpdateScale(ctx, name, scale, metav1.UpdateOptions{})
	return err
}

func isPodReady(p *corev1.Pod) bool {
	if p.DeletionTimestamp != nil || p.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, cond := range p.Status.Conditions {
		if cond.Type == corev1.PodReady && cond.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}
