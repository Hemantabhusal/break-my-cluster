package attack

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSetAndClearImageTagOverride(t *testing.T) {
	base := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nnamespace: portal-resilient\n"

	withBad := SetImageTagOverride(base, portalImageName, "abc1234-faulty")
	if !strings.Contains(withBad, `newTag: "abc1234-faulty"`) {
		t.Fatalf("missing faulty tag in override:\n%s", withBad)
	}

	// Applying a second tag replaces cleanly without duplicating markers.
	withBad2 := SetImageTagOverride(withBad, portalImageName, "def5678-faulty")
	if strings.Count(withBad2, overrideStartMarker) != 1 || !strings.Contains(withBad2, "def5678-faulty") {
		t.Fatalf("duplicate or wrong override:\n%s", withBad2)
	}

	reverted := ClearImageTagOverride(withBad2)
	if reverted != base {
		t.Fatalf("reverted content mismatch:\ngot:\n%q\nwant:\n%q", reverted, base)
	}
}

func TestGitHubDeployerDeployAndRevert(t *testing.T) {
	fileContent := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\n"
	currentSHA := "sha-v1"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(contentsGetResp{
				SHA:     currentSHA,
				Content: base64.StdEncoding.EncodeToString([]byte(fileContent)),
			})
		case http.MethodPut:
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			raw, _ := base64.StdEncoding.DecodeString(body["content"])
			fileContent = string(raw)
			currentSHA = "sha-v2"
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"commit":{"sha":"1234567890abcdef"}}`))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	dep := NewGitHubDeployer(GitConfig{
		Owner:          "Hemantabhusal",
		Repo:           "break-my-cluster-deploy",
		Branch:         "main",
		Token:          "test-token",
		FaultyImageTag: "a42f8f1-faulty",
		BaseURL:        srv.URL,
		HTTPClient:     srv.Client(),
	})

	sha, err := dep.DeployBadRelease(context.Background(), TargetResilient)
	if err != nil || sha != "1234567" {
		t.Fatalf("DeployBadRelease = (%q, %v), want (1234567, nil)", sha, err)
	}
	if !strings.Contains(fileContent, "a42f8f1-faulty") {
		t.Fatalf("expected faulty tag committed, got:\n%s", fileContent)
	}

	if _, err := dep.RevertBadRelease(context.Background(), TargetResilient); err != nil {
		t.Fatalf("RevertBadRelease err = %v", err)
	}
	if strings.Contains(fileContent, "a42f8f1-faulty") {
		t.Fatalf("expected faulty tag removed on revert, got:\n%s", fileContent)
	}
}
