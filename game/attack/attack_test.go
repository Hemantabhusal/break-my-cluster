package attack

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestNamespaceBoundary(t *testing.T) {
	cases := []struct {
		target Target
		want   string
		ok     bool
	}{
		{TargetFragile, "portal-fragile", true},
		{TargetResilient, "portal-resilient", true},
		{Target("kube-system"), "", false},
		{Target("argocd"), "", false},
		{Target(""), "", false},
	}

	for _, tc := range cases {
		got, err := NamespaceFor(tc.target)
		if tc.ok && (err != nil || got != tc.want) {
			t.Fatalf("NamespaceFor(%q) = (%q, %v), want (%q, nil)", tc.target, got, err, tc.want)
		}
		if !tc.ok && err == nil {
			t.Fatalf("NamespaceFor(%q) succeeded with %q, want error", tc.target, got)
		}
	}
}

func TestFakeExecutorKillPodAndRecovery(t *testing.T) {
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	var killed []Target
	exec := NewFakeExecutor(clock, func(target Target) {
		killed = append(killed, target)
	})

	ready, err := exec.ReadyPods(context.Background(), TargetFragile)
	if err != nil || ready != 1 {
		t.Fatalf("initial fragile ReadyPods = (%d, %v), want (1, nil)", ready, err)
	}

	if _, err := exec.Execute(context.Background(), TargetFragile, KindKillPod); err != nil {
		t.Fatalf("fragile kill_pod failed: %v", err)
	}
	if len(killed) != 1 || killed[0] != TargetFragile {
		t.Fatalf("onKill = %v, want [fragile]", killed)
	}

	// Fragile has 0 ready pods while restarting and rejects another kill.
	ready, _ = exec.ReadyPods(context.Background(), TargetFragile)
	if ready != 0 {
		t.Fatalf("fragile ReadyPods after kill = %d, want 0", ready)
	}
	if _, err := exec.Execute(context.Background(), TargetFragile, KindKillPod); !errors.Is(err, ErrNoReadyPods) {
		t.Fatalf("second fragile kill_pod err = %v, want ErrNoReadyPods", err)
	}

	// After recovery window, pod is ready again.
	now = now.Add(7 * time.Second)
	ready, _ = exec.ReadyPods(context.Background(), TargetFragile)
	if ready != 1 {
		t.Fatalf("fragile ReadyPods after recovery = %d, want 1", ready)
	}

	// Resilient keeps 4 pods ready during replacement.
	if _, err := exec.Execute(context.Background(), TargetResilient, KindKillPod); err != nil {
		t.Fatalf("resilient kill_pod failed: %v", err)
	}
	ready, _ = exec.ReadyPods(context.Background(), TargetResilient)
	if ready != 4 {
		t.Fatalf("resilient ReadyPods after kill = %d, want 4", ready)
	}
}

func TestKubeExecutorDeletesReadyPodWithZeroGracePeriod(t *testing.T) {
	readyPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "portal-abc",
			Namespace: "portal-fragile",
			Labels:    map[string]string{"app": "portal"},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: corev1.ConditionTrue},
			},
		},
	}
	otherNsPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "portal-other",
			Namespace: "portal-resilient",
			Labels:    map[string]string{"app": "portal"},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: corev1.ConditionTrue},
			},
		},
	}

	client := fake.NewClientset(readyPod, otherNsPod)
	var sawGrace *int64
	client.PrependReactor("delete", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if del, ok := action.(k8stesting.DeleteAction); ok {
			sawGrace = del.GetDeleteOptions().GracePeriodSeconds
		}
		return false, nil, nil
	})

	exec := NewKubeExecutor(client)
	exec.pick = func(n int) int { return 0 }

	res, err := exec.Execute(context.Background(), TargetFragile, KindKillPod)
	if err != nil {
		t.Fatalf("Execute kill_pod error: %v", err)
	}
	if res.Summary != "Deleted pod portal-abc" {
		t.Fatalf("Summary = %q, want %q", res.Summary, "Deleted pod portal-abc")
	}
	if sawGrace == nil || *sawGrace != 0 {
		t.Fatalf("GracePeriodSeconds = %v, want 0", sawGrace)
	}

	// Only portal-fragile was touched; portal-resilient remains intact.
	fragileCount, _ := exec.ReadyPods(context.Background(), TargetFragile)
	resilientCount, _ := exec.ReadyPods(context.Background(), TargetResilient)
	if fragileCount != 0 || resilientCount != 1 {
		t.Fatalf("ReadyPods fragile=%d resilient=%d, want 0 and 1", fragileCount, resilientCount)
	}
}
