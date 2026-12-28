package attack

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const portalImageName = "ghcr.io/hemantabhusal/break-my-cluster/portal"

// GitConfig configures GitHub API access to the deployment config repository.
type GitConfig struct {
	Owner          string
	Repo           string
	Branch         string
	Token          string
	FaultyImageTag string
	BaseURL        string
	HTTPClient     *http.Client
}

// GitHubDeployer commits and reverts bad-release image overrides in the config repository
// using the GitHub Contents REST API (requires no git binary inside minimal containers).
type GitHubDeployer struct {
	cfg GitConfig
}

// NewGitHubDeployer creates a deployer for the config repo.
func NewGitHubDeployer(cfg GitConfig) *GitHubDeployer {
	if cfg.Branch == "" {
		cfg.Branch = "main"
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.github.com"
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &GitHubDeployer{cfg: cfg}
}

// Enabled reports whether Git credentials and a faulty image tag are configured.
func (g *GitHubDeployer) Enabled() bool {
	return g != nil && g.cfg.Owner != "" && g.cfg.Repo != "" && g.cfg.Token != "" && g.cfg.FaultyImageTag != ""
}

// OverlayPathFor maps a target to its fixed kustomization path inside the config repository.
func OverlayPathFor(target Target) (string, error) {
	switch target {
	case TargetFragile:
		return "portal/overlays/fragile/kustomization.yaml", nil
	case TargetResilient:
		return "portal/overlays/resilient/kustomization.yaml", nil
	default:
		return "", fmt.Errorf("unknown target %q", target)
	}
}

// DeployBadRelease sets the portal image tag override in the target overlay's kustomization.yaml.
func (g *GitHubDeployer) DeployBadRelease(ctx context.Context, target Target) (string, error) {
	if !g.Enabled() {
		return "", errors.New("bad release not configured (missing GAME_GIT_TOKEN or GAME_FAULTY_IMAGE_TAG)")
	}
	path, err := OverlayPathFor(target)
	if err != nil {
		return "", err
	}
	return g.updateOverlay(ctx, path, func(content string) string {
		return SetImageTagOverride(content, portalImageName, g.cfg.FaultyImageTag)
	}, fmt.Sprintf("Deploy bad release %s to %s portal", g.cfg.FaultyImageTag, target))
}

// RevertBadRelease removes the bad-release image override from the target overlay's kustomization.yaml.
func (g *GitHubDeployer) RevertBadRelease(ctx context.Context, target Target) (string, error) {
	if g == nil || g.cfg.Owner == "" || g.cfg.Repo == "" || g.cfg.Token == "" {
		return "", errors.New("git revert not configured (missing GAME_GIT_TOKEN)")
	}
	path, err := OverlayPathFor(target)
	if err != nil {
		return "", err
	}
	return g.updateOverlay(ctx, path, ClearImageTagOverride, fmt.Sprintf("Revert bad release on %s portal", target))
}

type contentsGetResp struct {
	SHA     string `json:"sha"`
	Content string `json:"content"`
}

type contentsPutResp struct {
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

func (g *GitHubDeployer) updateOverlay(ctx context.Context, path string, transform func(string) string, message string) (string, error) {
	url := fmt.Sprintf("%s/repos/%s/%s/contents/%s?ref=%s",
		strings.TrimRight(g.cfg.BaseURL, "/"), g.cfg.Owner, g.cfg.Repo, path, g.cfg.Branch)

	getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	g.setHeaders(getReq)

	getResp, err := g.cfg.HTTPClient.Do(getReq)
	if err != nil {
		return "", fmt.Errorf("fetch %s: %w", path, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(getResp.Body, 4096))
		_ = getResp.Body.Close()
	}()
	if getResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch %s returned HTTP %d", path, getResp.StatusCode)
	}

	var current contentsGetResp
	if err := json.NewDecoder(getResp.Body).Decode(&current); err != nil {
		return "", fmt.Errorf("decode %s: %w", path, err)
	}

	rawBytes, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(current.Content, "\n", ""))
	if err != nil {
		return "", fmt.Errorf("decode content of %s: %w", path, err)
	}
	updated := transform(string(rawBytes))
	if updated == string(rawBytes) {
		return "already up to date", nil
	}

	putBody, err := json.Marshal(map[string]string{
		"message": message,
		"content": base64.StdEncoding.EncodeToString([]byte(updated)),
		"sha":     current.SHA,
		"branch":  g.cfg.Branch,
	})
	if err != nil {
		return "", err
	}

	putURL := fmt.Sprintf("%s/repos/%s/%s/contents/%s",
		strings.TrimRight(g.cfg.BaseURL, "/"), g.cfg.Owner, g.cfg.Repo, path)
	putReq, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL, bytes.NewReader(putBody))
	if err != nil {
		return "", err
	}
	g.setHeaders(putReq)
	putReq.Header.Set("Content-Type", "application/json")

	putResp, err := g.cfg.HTTPClient.Do(putReq)
	if err != nil {
		return "", fmt.Errorf("commit %s: %w", path, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(putResp.Body, 4096))
		_ = putResp.Body.Close()
	}()
	if putResp.StatusCode != http.StatusOK && putResp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("commit %s returned HTTP %d", path, putResp.StatusCode)
	}

	var putResult contentsPutResp
	_ = json.NewDecoder(putResp.Body).Decode(&putResult)
	if len(putResult.Commit.SHA) >= 7 {
		return putResult.Commit.SHA[:7], nil
	}
	return "committed", nil
}

func (g *GitHubDeployer) setHeaders(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+g.cfg.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
}

const (
	overrideStartMarker = "# BEGIN BAD-RELEASE OVERRIDE"
	overrideEndMarker   = "# END BAD-RELEASE OVERRIDE"
)

// SetImageTagOverride appends or replaces a marked images override block in a kustomization.yaml.
func SetImageTagOverride(content, imageName, tag string) string {
	cleaned := ClearImageTagOverride(content)
	cleaned = strings.TrimRight(cleaned, "\n") + "\n"
	block := fmt.Sprintf("\n%s\nimages:\n  - name: %s\n    newTag: %q\n%s\n",
		overrideStartMarker, imageName, tag, overrideEndMarker)
	return cleaned + block
}

// ClearImageTagOverride removes any marked bad-release override block so the overlay inherits base.
func ClearImageTagOverride(content string) string {
	start := strings.Index(content, overrideStartMarker)
	if start == -1 {
		return content
	}
	end := strings.Index(content, overrideEndMarker)
	if end == -1 || end < start {
		return content
	}
	end += len(overrideEndMarker)
	if end < len(content) && content[end] == '\n' {
		end++
	}
	prefix := strings.TrimRight(content[:start], "\n")
	suffix := strings.TrimLeft(content[end:], "\n")
	if suffix == "" {
		return prefix + "\n"
	}
	return prefix + "\n\n" + suffix
}
