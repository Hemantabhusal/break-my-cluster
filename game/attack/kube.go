package attack

import (
	"context"
	"fmt"
	"math/rand/v2"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const portalLabelSelector = "app=portal"

// KubeExecutor runs real cluster attacks scoped strictly to portal-fragile and portal-resilient.
type KubeExecutor struct {
	client kubernetes.Interface
	pick   func(n int) int
}

// NewKubeExecutor creates an executor backed by a Kubernetes clientset.
func NewKubeExecutor(client kubernetes.Interface) *KubeExecutor {
	return &KubeExecutor{
		client: client,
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
	case KindTrafficRush, KindSlowPod, KindBadRelease:
		return Result{}, ErrNotImplemented
	default:
		return Result{}, fmt.Errorf("unknown attack %q", kind)
	}
}

func (k *KubeExecutor) killPod(ctx context.Context, namespace string) (Result, error) {
	pods, err := k.client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: portalLabelSelector,
	})
	if err != nil {
		return Result{}, fmt.Errorf("list pods in %s: %w", namespace, err)
	}

	ready := make([]corev1.Pod, 0, len(pods.Items))
	for _, p := range pods.Items {
		if isPodReady(&p) {
			ready = append(ready, p)
		}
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

// StopAll resets active cluster faults (extended in later milestones for loadgen and delays).
func (k *KubeExecutor) StopAll(ctx context.Context) error {
	return nil
}

// ReadyPods counts currently Running and Ready portal pods in target's namespace.
func (k *KubeExecutor) ReadyPods(ctx context.Context, target Target) (int, error) {
	ns, err := NamespaceFor(target)
	if err != nil {
		return 0, err
	}
	pods, err := k.client.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{
		LabelSelector: portalLabelSelector,
	})
	if err != nil {
		return 0, fmt.Errorf("list pods in %s: %w", ns, err)
	}
	count := 0
	for i := range pods.Items {
		if isPodReady(&pods.Items[i]) {
			count++
		}
	}
	return count, nil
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
