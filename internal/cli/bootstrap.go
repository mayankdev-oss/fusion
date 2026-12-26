package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

const (
	searxngContainerName = "fusion-searxng"
	searxngImage         = "searxng/searxng"
	defaultSearXNGPort   = "8888"
)

// BootstrapRunner executes local backend bootstrap commands without shell interpolation.
// It is mockable in unit tests.
type BootstrapRunner interface {
	LookPath(file string) (string, error)
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
	StartDetached(name string, args ...string) error
}

type execBootstrapRunner struct{}

func (execBootstrapRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

func (execBootstrapRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.CombinedOutput()
}

func (execBootstrapRunner) StartDetached(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// BootstrapOptions controls timeouts and paths for EnsureBackend.
type BootstrapOptions struct {
	SearXNGDir   string
	PollTimeout  time.Duration
	PollInterval time.Duration
}

// BootstrapReport summarizes non-fatal local backend bootstrap outcomes.
type BootstrapReport struct {
	SearXNGReady    bool   `json:"searxng_ready"`
	SearXNGStarted  bool   `json:"searxng_started"`
	DockerAvailable bool   `json:"docker_available"`
	OllamaStarted   bool   `json:"ollama_started"`
	SettingsPath    string `json:"settings_path,omitempty"`
	FallbackNote    string `json:"fallback_note,omitempty"`
}

// EnsureBackend checks whether SearXNG (and local Ollama when configured) are reachable.
// If SearXNG is unreachable and Docker is running, it starts or creates the fusion-searxng
// container with JSON format enabled. It never returns a fatal error; failures populate FallbackNote.
func EnsureBackend(ctx context.Context, cfg config.Config, client *http.Client, runner BootstrapRunner) BootstrapReport {
	return EnsureBackendWithOptions(ctx, cfg, client, runner, BootstrapOptions{})
}

// EnsureBackendWithOptions is the configurable form of EnsureBackend used by tests.
func EnsureBackendWithOptions(
	ctx context.Context,
	cfg config.Config,
	client *http.Client,
	runner BootstrapRunner,
	opts BootstrapOptions,
) BootstrapReport {
	var rep BootstrapReport
	if runner == nil {
		runner = execBootstrapRunner{}
	}
	if strings.TrimSpace(opts.SearXNGDir) == "" {
		opts.SearXNGDir = filepath.Join(config.DefaultDir(), "searxng")
	}
	if opts.PollTimeout <= 0 {
		opts.PollTimeout = 12 * time.Second
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 500 * time.Millisecond
	}

	if searxngHealthy(ctx, cfg.Adapters.SearXNGURL, client) {
		rep.SearXNGReady = true
	} else {
		bootstrapSearXNG(ctx, cfg, client, runner, opts, &rep)
	}

	// Optional detached Ollama startup when local Ollama backend is selected and offline.
	if cfg.Inference.Backend == model.InferenceLocal && cfg.Inference.LocalRuntime == model.RuntimeOllama {
		probeCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		online := probeLocalRuntime(probeCtx, cfg, client)
		cancel()
		if !online {
			if _, err := runner.LookPath("ollama"); err == nil {
				if err := runner.StartDetached("ollama", "serve"); err == nil {
					rep.OllamaStarted = true
				}
			}
		}
	}

	return rep
}

func bootstrapSearXNG(
	ctx context.Context,
	cfg config.Config,
	client *http.Client,
	runner BootstrapRunner,
	opts BootstrapOptions,
	rep *BootstrapReport,
) {
	if _, err := runner.LookPath("docker"); err != nil {
		rep.FallbackNote = "searxng offline (docker unavailable) — using built-in web fallback"
		return
	}

	infoCtx, cancelInfo := context.WithTimeout(ctx, 3*time.Second)
	_, err := runner.Run(infoCtx, "docker", "info")
	cancelInfo()
	if err != nil {
		rep.FallbackNote = "searxng offline (docker unavailable) — using built-in web fallback"
		return
	}
	rep.DockerAvailable = true

	psCtx, cancelPS := context.WithTimeout(ctx, 5*time.Second)
	psOut, psErr := runner.Run(psCtx, "docker", "ps", "-a", "--filter", "name=^/"+searxngContainerName+"$", "--format", "{{.Names}}")
	cancelPS()

	containerExists := psErr == nil && containsLine(string(psOut), searxngContainerName)
	if containerExists {
		startCtx, cancelStart := context.WithTimeout(ctx, 15*time.Second)
		_, startErr := runner.Run(startCtx, "docker", "start", searxngContainerName)
		cancelStart()
		if startErr != nil {
			rep.FallbackNote = "searxng offline (failed to start container) — using built-in web fallback"
			return
		}
		rep.SearXNGStarted = true
	} else {
		settingsPath, sErr := ensureSearXNGSettings(opts.SearXNGDir)
		if sErr != nil {
			rep.FallbackNote = "searxng offline (failed to write settings) — using built-in web fallback"
			return
		}
		rep.SettingsPath = settingsPath
		port := extractSearXNGPort(cfg.Adapters.SearXNGURL)
		mountSpec := filepath.Clean(opts.SearXNGDir) + ":/etc/searxng:ro"

		runCtx, cancelRun := context.WithTimeout(ctx, 30*time.Second)
		_, runErr := runner.Run(
			runCtx,
			"docker",
			"run", "-d",
			"--name", searxngContainerName,
			"-p", "127.0.0.1:"+port+":8080",
			"-v", mountSpec,
			searxngImage,
		)
		cancelRun()
		if runErr != nil {
			rep.FallbackNote = "searxng offline (failed to launch container) — using built-in web fallback"
			return
		}
		rep.SearXNGStarted = true
	}

	// Check readiness without sending a search to upstream engines.
	deadline := time.Now().Add(opts.PollTimeout)
	for {
		if searxngHealthy(ctx, cfg.Adapters.SearXNGURL, client) {
			rep.SearXNGReady = true
			return
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			rep.FallbackNote = "searxng starting slowly — using built-in web fallback until ready"
			return
		}
		timer := time.NewTimer(opts.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			rep.FallbackNote = "searxng offline (startup cancelled) — using built-in web fallback"
			return
		case <-timer.C:
		}
	}
}

func searxngHealthy(ctx context.Context, baseURL string, client *http.Client) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return false
	}
	endpoint := trimmed + "/healthz"
	if client == nil {
		client = &http.Client{Timeout: 1500 * time.Millisecond}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func ensureSearXNGSettings(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	settingsPath := filepath.Join(dir, "settings.yml")
	if _, err := os.Stat(settingsPath); err == nil {
		return settingsPath, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}

	secret := randomHex(32)
	content := fmt.Sprintf(
		"use_default_settings: true\n\nserver:\n  secret_key: %q\n  limiter: false\n  image_proxy: false\n\nsearch:\n  formats:\n    - html\n    - json\n",
		secret,
	)
	if err := os.WriteFile(settingsPath, []byte(content), 0o600); err != nil {
		return "", err
	}
	return settingsPath, nil
}

func extractSearXNGPort(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return defaultSearXNGPort
	}
	if p := strings.TrimSpace(u.Port()); p != "" {
		return p
	}
	return defaultSearXNGPort
}

func containsLine(out, want string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "fusion-local-change-me"
	}
	return hex.EncodeToString(buf)
}
