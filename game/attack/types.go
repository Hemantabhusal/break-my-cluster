package attack

import (
	"context"
	"errors"
	"fmt"
)

// Target identifies which portal deployment a round is attacking.
type Target string

const (
	TargetFragile   Target = "fragile"
	TargetResilient Target = "resilient"
)

// Kind identifies one of the fixed attacks players are allowed to request.
type Kind string

const (
	KindKillPod     Kind = "kill_pod"
	KindTrafficRush Kind = "traffic_rush"
	KindSlowPod     Kind = "slow_pod"
	KindBadRelease  Kind = "bad_release"
)

// ErrNotImplemented is returned for attacks scheduled in later milestones.
var ErrNotImplemented = errors.New("attack not enabled yet")

// ErrNoReadyPods is returned when no ready portal pod exists to target.
var ErrNoReadyPods = errors.New("no ready portal pod found")

// NamespaceFor enforces the fixed namespace boundary so players can never target arbitrary namespaces.
func NamespaceFor(target Target) (string, error) {
	switch target {
	case TargetFragile:
		return "portal-fragile", nil
	case TargetResilient:
		return "portal-resilient", nil
	default:
		return "", fmt.Errorf("unknown target %q", target)
	}
}

// LoadgenDeploymentFor maps a target to its fixed k6 load generator Deployment name.
func LoadgenDeploymentFor(target Target) (string, error) {
	switch target {
	case TargetFragile:
		return "loadgen-fragile", nil
	case TargetResilient:
		return "loadgen-resilient", nil
	default:
		return "", fmt.Errorf("unknown target %q", target)
	}
}

// ValidTarget reports whether target is one of the two allowed portal versions.
func ValidTarget(target Target) bool {
	_, err := NamespaceFor(target)
	return err == nil
}

// ValidKind reports whether kind is one of the fixed attack names.
func ValidKind(kind Kind) bool {
	switch kind {
	case KindKillPod, KindTrafficRush, KindSlowPod, KindBadRelease:
		return true
	default:
		return false
	}
}

// Result describes what an accepted attack did.
type Result struct {
	Summary string
}

// Executor runs fixed attacks against one of the two portal targets.
type Executor interface {
	Execute(ctx context.Context, target Target, kind Kind) (Result, error)
	RevertBadRelease(ctx context.Context, target Target) (Result, error)
	StopAll(ctx context.Context) error
	ReadyPods(ctx context.Context, target Target) (int, error)
}
