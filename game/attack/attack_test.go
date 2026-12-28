package attack

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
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

func TestFakeExecutorKillRushSlowAndStopAll(t *testing.T) {
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	var killed []Target
	exec := NewFakeExecutor(clock, func(target Target) {
		killed = append(killed, target)
	})

	// Kill fragile pod -> drops to 0 ready pods, rejects second kill until recovery.
	if _, err := exec.Execute(context.Background(), TargetFragile, KindKillPod); err != nil {
		t.Fatalf("fragile kill_pod failed: %v", err)
	}
	if len(killed) != 1 || killed[0] != TargetFragile {
		t.Fatalf("onKill = %v, want [fragile]", killed)
	}
	if ready, _ := exec.ReadyPods(context.Background(), TargetFragile); ready != 0 {
		t.Fatalf("fragile ReadyPods after kill = %d, want 0", ready)
	}
	if _, err := exec.Execute(context.Background(), TargetFragile, KindKillPod); !errors.Is(err, ErrNoReadyPods) {
		t.Fatalf("second fragile kill_pod err = %v, want ErrNoReadyPods", err)
	}

	// Recover fragile, then trigger traffic_rush on resilient -> scales to 8 after 5s.
	now = now.Add(7 * time.Second)
	if _, err := exec.Execute(context.Background(), TargetResilient, KindTrafficRush); err != nil {
		t.Fatalf("resilient traffic_rush failed: %v", err)
	}
	now = now.Add(6 * time.Second)
	if ready, _ := exec.ReadyPods(context.Background(), TargetResilient); ready != 8 {
		t.Fatalf("resilient ReadyPods during rush = %d, want 8", ready)
	}

	// Slow pod on fragile causes unhealthy simulated probe; StopAll clears it immediately.
	if _, err := exec.Execute(context.Background(), TargetFragile, KindSlowPod); err != nil {
		t.Fatalf("fragile slow_pod failed: %v", err)
	}
	if healthy, lat, _ := exec.SimulatedProbeStatus(TargetFragile); healthy || lat < 2*time.Second {
		t.Fatalf("expected unhealthy slow fragile probe, got healthy=%v lat=%v", healthy, lat)
	}
	if err := exec.StopAll(context.Background()); err != nil {
		t.Fatalf("StopAll failed: %v", err)
	}
	if healthy, _, _ := exec.SimulatedProbeStatus(TargetFragile); !healthy {
		t.Fatal("expected healthy probe after StopAll")
	}
}

func TestKubeExecutorKillRushSlowAndStopAll(t *testing.T) {
	fragilePod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "portal-abc",
			Namespace: "portal-fragile",
			Labels:    map[string]string{"app": "portal"},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: "10.42.0.10",
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: corev1.ConditionTrue},
			},
		},
	}
	resilientPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "portal-res-1",
			Namespace: "portal-resilient",
			Labels:    map[string]string{"app": "portal"},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: "10.42.0.20",
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: corev1.ConditionTrue},
			},
		},
	}
	var zero int32
	loadgenFragile := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "loadgen-fragile", Namespace: "game"},
		Spec:       appsv1.DeploymentSpec{Replicas: &zero},
	}
	loadgenResilient := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "loadgen-resilient", Namespace: "game"},
		Spec:       appsv1.DeploymentSpec{Replicas: &zero},
	}

	client := fake.NewClientset(fragilePod, resilientPod, loadgenFragile, loadgenResilient)

	// Track scale subresource calls since fake clientset does not manage /scale subresources automatically.
	scales := map[string]int32{
		"loadgen-fragile":   0,
		"loadgen-resilient": 0,
	}
	client.PrependReactor("get", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "scale" {
			return false, nil, nil
		}
		getAction := action.(k8stesting.GetAction)
		return true, &autoscalingv1.Scale{
			ObjectMeta: metav1.ObjectMeta{Name: getAction.GetName(), Namespace: getAction.GetNamespace()},
			Spec:       autoscalingv1.ScaleSpec{Replicas: scales[getAction.GetName()]},
		}, nil
	})
	client.PrependReactor("update", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "scale" {
			return false, nil, nil
		}
		upd := action.(k8stesting.UpdateAction)
		sc := upd.GetObject().(*autoscalingv1.Scale)
		scales[sc.Name] = sc.Spec.Replicas
		return true, sc, nil
	})

	var sawGrace *int64
	client.PrependReactor("delete", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if del, ok := action.(k8stesting.DeleteAction); ok {
			sawGrace = del.GetDeleteOptions().GracePeriodSeconds
		}
		return false, nil, nil
	})

	// Mock the portal fault port (9000) HTTP endpoint.
	var postCount, deleteCount atomic.Int32
	var gotDelayMS atomic.Int32
	faultSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			var body map[string]int
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotDelayMS.Store(int32(body["delay_ms"]))
			postCount.Add(1)
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			deleteCount.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer faultSrv.Close()

	exec := NewKubeExecutor(client, KubeConfig{
		LoadgenNamespace:    "game",
		TrafficRushDuration: 45 * time.Second,
		SlowPodDelay:        3 * time.Second,
		SlowPodDuration:     30 * time.Second,
		FaultHTTPClient:     faultSrv.Client(),
		FaultURLForPod: func(pod *corev1.Pod) string {
			return faultSrv.URL + "/fault/delay"
		},
	})
	exec.pick = func(n int) int { return 0 }

	// 1. Slow pod calls POST /fault/delay with 3000ms.
	if _, err := exec.Execute(context.Background(), TargetResilient, KindSlowPod); err != nil {
		t.Fatalf("Execute slow_pod error: %v", err)
	}
	if postCount.Load() != 1 || gotDelayMS.Load() != 3000 {
		t.Fatalf("fault POST count=%d delay_ms=%d, want 1 and 3000", postCount.Load(), gotDelayMS.Load())
	}

	// 2. Traffic rush scales loadgen-fragile to 1.
	if _, err := exec.Execute(context.Background(), TargetFragile, KindTrafficRush); err != nil {
		t.Fatalf("Execute traffic_rush error: %v", err)
	}
	if scales["loadgen-fragile"] != 1 || scales["loadgen-resilient"] != 0 {
		t.Fatalf("scales after rush = %v, want fragile=1 resilient=0", scales)
	}

	// 3. StopAll scales loadgen back to 0 and sends DELETE /fault/delay to running portal pods.
	if err := exec.StopAll(context.Background()); err != nil {
		t.Fatalf("StopAll error: %v", err)
	}
	if scales["loadgen-fragile"] != 0 || scales["loadgen-resilient"] != 0 {
		t.Fatalf("scales after StopAll = %v, want both 0", scales)
	}
	if deleteCount.Load() != 2 {
		t.Fatalf("fault DELETE count = %d, want 2 (fragile + resilient pods)", deleteCount.Load())
	}

	// 4. Kill a pod deletes with GracePeriodSeconds=0 only in portal-fragile.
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
}
