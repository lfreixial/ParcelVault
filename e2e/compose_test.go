//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lfreixial/ParcelVault/internal/parcels"
	"github.com/lfreixial/ParcelVault/internal/version"
)

const parcelPath = "/api/v1/parcels"

func TestComposeDeployment(t *testing.T) {
	ctx := t.Context()
	override := filepath.Join(t.TempDir(), "ports.yaml")
	if err := os.WriteFile(override, []byte(`services:
  parcelvault:
    ports: !override ["127.0.0.1::8080"]
    environment:
      PARCELVAULT_ENABLE_FAKE_COURIER: "true"
`), 0600); err != nil {
		t.Fatal(err)
	}
	project := "pv-smoke-" + strings.ToLower(rand.Text())
	args := []string{"compose", "--project-name", project, "-f", "compose.yaml", "-f", override}
	compose := func(ctx context.Context, input io.Reader, command ...string) string {
		t.Helper()
		return runDocker(t, ctx, input, append(append([]string{}, args...), command...)...)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		compose(cleanup, nil, "down", "--volumes", "--rmi", "local")
	})

	// The password belongs to this disposable Compose project and only travels over stdin and loopback.
	password := rand.Text()
	compose(ctx, nil, "build", "parcelvault")
	compose(ctx, strings.NewReader(password+"\n"), "run", "--rm", "-T", "parcelvault", "bootstrap", "local-user")

	start := func() string {
		t.Helper()
		compose(ctx, nil, "up", "--no-build", "--wait", "--wait-timeout", "90")
		addr := compose(ctx, nil, "port", "parcelvault", "8080")
		host, port, err := net.SplitHostPort(addr)
		if err != nil || host != "127.0.0.1" || port == "" {
			t.Fatal("expected a loopback address for the temporary Compose project")
		}
		return "http://" + addr
	}
	base := start()
	client := &http.Client{
		Timeout:       10 * time.Second,
		Transport:     &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	for _, probe := range []struct{ path, field, want string }{
		{"/healthz", "status", "ok"},
		{"/readyz", "status", "ready"},
		{"/api/v1/version", "version", version.Version},
	} {
		var result map[string]string
		smokeRequest(t, client, http.MethodGet, base+probe.path, "", nil, http.StatusOK, &result)
		if result[probe.field] != probe.want {
			t.Fatalf("%s returned an unexpected %s", probe.path, probe.field)
		}
	}

	var session struct {
		AccessToken string `json:"access_token"`
	}
	smokeRequest(t, client, http.MethodPost, base+"/api/v1/auth/login", "",
		map[string]string{"username": "local-user", "password": password}, http.StatusOK, &session)
	if session.AccessToken == "" {
		t.Fatal("login response did not include an access token")
	}
	var created parcels.Parcel
	smokeRequest(t, client, http.MethodPost, base+parcelPath, session.AccessToken,
		map[string]string{"courier": "fake", "tracking_number": "SAMPLE1"}, http.StatusCreated, &created)
	if created.ID == "" {
		t.Fatal("create response did not include a parcel ID")
	}
	itemURL := base + parcelPath + "/" + created.ID
	smokeRequest(t, client, http.MethodPost, itemURL+"/refresh", session.AccessToken, nil, http.StatusAccepted, nil)
	wait := time.NewTimer(10 * time.Second)
	defer wait.Stop()
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	var refreshed parcels.Parcel
	for refreshed.LastRefreshedAt == nil {
		select {
		case <-wait.C:
			t.Fatal("background refresh did not complete")
		case <-poll.C:
			smokeRequest(t, client, http.MethodGet, itemURL, session.AccessToken, nil, http.StatusOK, &refreshed)
		}
	}
	if refreshed.Status != "in_transit" {
		t.Fatal("fake provider did not update the cached parcel status")
	}

	id := compose(ctx, nil, "ps", "-q", "parcelvault")
	compose(ctx, nil, "stop", "parcelvault")
	if runDocker(t, ctx, nil, "inspect", "--format", "{{.State.ExitCode}}", id) != "0" ||
		!strings.Contains(compose(ctx, nil, "logs", "parcelvault"), `"msg":"shutdown complete"`) {
		t.Fatal("ParcelVault did not shut down cleanly")
	}
	base = start()
	var page parcels.Page
	smokeRequest(t, client, http.MethodGet, base+parcelPath, session.AccessToken, nil, http.StatusOK, &page)
	if len(page.Items) != 1 || page.Items[0].ID != created.ID || page.Items[0].TrackingNumber != "SAMPLE1" ||
		page.Items[0].Status != "in_transit" || page.Items[0].LastRefreshedAt == nil {
		t.Fatal("saved parcel did not survive the restart")
	}
}

func runDocker(t *testing.T, ctx context.Context, input io.Reader, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = ".."
	cmd.Stdin = input
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("docker %s failed: %v\n%s\n%s", strings.Join(args, " "), err, output, &stderr)
	}
	return strings.TrimSpace(string(output))
}

func smokeRequest(t *testing.T, client *http.Client, method, url, token string, input any, status int, result any) {
	t.Helper()
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		t.Fatalf("%s %s returned %d, want %d", method, req.URL.Path, resp.StatusCode, status)
	}
	if result != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(result); err != nil {
			t.Fatalf("%s %s returned invalid JSON", method, req.URL.Path)
		}
	}
}
