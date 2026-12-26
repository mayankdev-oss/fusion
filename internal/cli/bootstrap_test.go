package cli

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
)

type mockCall struct {
	name string
	args []string
}

type mockBootstrapRunner struct {
	lookPathFn func(file string) (string, error)
	runFn      func(ctx context.Context, name string, args ...string) ([]byte, error)
	detachFn   func(name string, args ...string) error
	calls      []mockCall
	detached   []mockCall
}

func (m *mockBootstrapRunner) LookPath(file string) (string, error) {
	if m.lookPathFn != nil {
		return m.lookPathFn(file)
	}
	return "", errors.New("not found")
}

func (m *mockBootstrapRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	m.calls = append(m.calls, mockCall{name: name, args: append([]string(nil), args...)})
	if m.runFn != nil {
		return m.runFn(ctx, name, args...)
	}
	return nil, nil
}

func (m *mockBootstrapRunner) StartDetached(name string, args ...string) error {
	m.detached = append(m.detached, mockCall{name: name, args: append([]string(nil), args...)})
	if m.detachFn != nil {
		return m.detachFn(name, args...)
	}
	return nil
}

func TestEnsureBackendAlreadyRunningSkipsDocker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/healthz" {
			t.Errorf("startup should only probe /healthz, got %q", r.URL.RequestURI())
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.Adapters.SearXNGURL = srv.URL
	cfg.Inference.Backend = model.InferenceGroq // skip ollama check

	runner := &mockBootstrapRunner{
		lookPathFn: func(file string) (string, error) {
			t.Fatalf("unexpected LookPath(%q) when SearXNG is already healthy", file)
			return "", nil
		},
	}

	rep := EnsureBackendWithOptions(context.Background(), cfg, srv.Client(), runner, BootstrapOptions{
		SearXNGDir: t.TempDir(),
	})
	if !rep.SearXNGReady || rep.SearXNGStarted || len(runner.calls) != 0 {
		t.Fatalf("unexpected report=%+v calls=%+v", rep, runner.calls)
	}
}

func TestEnsureBackendMissingDockerFallsBackCleanly(t *testing.T) {
	// Closed server guarantees connection failure without external network.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := srv.URL
	srv.Close()

	cfg := config.Default()
	cfg.Adapters.SearXNGURL = deadURL
	cfg.Inference.Backend = model.InferenceGroq

	runner := &mockBootstrapRunner{}
	rep := EnsureBackendWithOptions(context.Background(), cfg, nil, runner, BootstrapOptions{
		SearXNGDir:  t.TempDir(),
		PollTimeout: 50 * time.Millisecond,
	})
	if rep.SearXNGReady || rep.DockerAvailable {
		t.Fatalf("expected SearXNGReady=false DockerAvailable=false, got %+v", rep)
	}
	if !strings.Contains(strings.ToLower(rep.FallbackNote), "built-in web fallback") {
		t.Fatalf("expected honest fallback note, got %q", rep.FallbackNote)
	}
}

func TestEnsureBackendStartsExistingStoppedContainer(t *testing.T) {
	var healthy atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if healthy.Load() {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.Adapters.SearXNGURL = srv.URL
	cfg.Inference.Backend = model.InferenceGroq

	runner := &mockBootstrapRunner{
		lookPathFn: func(file string) (string, error) {
			if file == "docker" {
				return "/usr/bin/docker", nil
			}
			return "", errors.New("not found")
		},
		runFn: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "info" {
				return []byte("ok"), nil
			}
			if len(args) > 0 && args[0] == "ps" {
				return []byte("fusion-searxng\n"), nil
			}
			if len(args) > 0 && args[0] == "start" {
				healthy.Store(true)
				return []byte("fusion-searxng"), nil
			}
			return nil, nil
		},
	}

	rep := EnsureBackendWithOptions(context.Background(), cfg, srv.Client(), runner, BootstrapOptions{
		SearXNGDir:   t.TempDir(),
		PollTimeout:  2 * time.Second,
		PollInterval: 20 * time.Millisecond,
	})
	if !rep.DockerAvailable || !rep.SearXNGStarted || !rep.SearXNGReady {
		t.Fatalf("expected container started & ready, got %+v", rep)
	}

	sawStart := false
	for _, c := range runner.calls {
		if c.name == "docker" && len(c.args) == 2 && c.args[0] == "start" && c.args[1] == "fusion-searxng" {
			sawStart = true
		}
		if c.name == "docker" && len(c.args) > 0 && c.args[0] == "run" {
			t.Fatalf("did not expect docker run when container already exists: %+v", c)
		}
	}
	if !sawStart {
		t.Fatalf("expected docker start fusion-searxng call, got %+v", runner.calls)
	}
}

func TestEnsureBackendCreatesSettingsAndRunsContainer(t *testing.T) {
	var healthy atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if healthy.Load() {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.Adapters.SearXNGURL = srv.URL
	cfg.Inference.Backend = model.InferenceGroq
	sxDir := t.TempDir()

	var runArgs []string
	runner := &mockBootstrapRunner{
		lookPathFn: func(file string) (string, error) {
			if file == "docker" {
				return "/usr/bin/docker", nil
			}
			return "", errors.New("not found")
		},
		runFn: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "info" {
				return []byte("ok"), nil
			}
			if len(args) > 0 && args[0] == "ps" {
				return []byte(""), nil
			}
			if len(args) > 0 && args[0] == "run" {
				runArgs = append([]string(nil), args...)
				healthy.Store(true)
				return []byte("container-id"), nil
			}
			return nil, nil
		},
	}

	rep := EnsureBackendWithOptions(context.Background(), cfg, srv.Client(), runner, BootstrapOptions{
		SearXNGDir:   sxDir,
		PollTimeout:  2 * time.Second,
		PollInterval: 20 * time.Millisecond,
	})
	if !rep.DockerAvailable || !rep.SearXNGStarted || !rep.SearXNGReady {
		t.Fatalf("expected new container ready, got %+v", rep)
	}

	settingsFile := filepath.Join(sxDir, "settings.yml")
	raw, err := os.ReadFile(settingsFile)
	if err != nil {
		t.Fatalf("expected settings.yml written: %v", err)
	}
	if !strings.Contains(string(raw), "- json") || !strings.Contains(string(raw), "secret_key:") {
		t.Fatalf("settings.yml missing json format or secret_key:\n%s", string(raw))
	}

	joined := strings.Join(runArgs, " ")
	wantPort := extractSearXNGPort(srv.URL)
	if !strings.Contains(joined, "127.0.0.1:"+wantPort+":8080") {
		t.Fatalf("expected docker run bound to 127.0.0.1:%s:8080, got: %s", wantPort, joined)
	}
	if !strings.Contains(joined, searxngImage) {
		t.Fatalf("expected searxng image in docker run, got: %s", joined)
	}
}

func TestEnsureDepsThrottleAndForce(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "deps_check.json")
	now := time.Now().UTC()

	runner := &mockBootstrapRunner{
		lookPathFn: func(file string) (string, error) {
			if file == "python" || file == "docker" {
				return "/bin/" + file, nil
			}
			return "", errors.New("not found")
		},
	}

	// First run updates pip and writes state file (no docker pull when force=false).
	rep1 := EnsureDepsWithState(context.Background(), config.Default(), false, runner, statePath, now)
	if rep1.Skipped || !rep1.PipUpdated || rep1.DockerPulled {
		t.Fatalf("unexpected first EnsureDeps report: %+v", rep1)
	}

	// Within 24h without force: skipped cleanly with zero extra calls.
	prevCalls := len(runner.calls)
	rep2 := EnsureDepsWithState(context.Background(), config.Default(), false, runner, statePath, now.Add(2*time.Hour))
	if !rep2.Skipped || len(runner.calls) != prevCalls {
		t.Fatalf("expected throttled skip within 24h, got rep=%+v calls=%d/%d", rep2, len(runner.calls), prevCalls)
	}

	// force=true runs both pip upgrade and docker pull.
	rep3 := EnsureDepsWithState(context.Background(), config.Default(), true, runner, statePath, now.Add(2*time.Hour))
	if rep3.Skipped || !rep3.PipUpdated || !rep3.DockerPulled {
		t.Fatalf("expected force=true to update pip and pull docker image, got %+v", rep3)
	}
}
