package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
)

const depsCheckTTL = 24 * time.Hour

type depsStateFile struct {
	LastChecked time.Time `json:"last_checked"`
}

// DepsReport summarizes optional dependency install/update checks.
type DepsReport struct {
	Skipped      bool   `json:"skipped,omitempty"`
	PythonFound  bool   `json:"python_found"`
	PythonCmd    string `json:"python_cmd,omitempty"`
	PipUpdated   bool   `json:"pip_updated"`
	PipNote      string `json:"pip_note,omitempty"`
	DockerPulled bool   `json:"docker_pulled"`
	DockerNote   string `json:"docker_note,omitempty"`
	StatePath    string `json:"state_path,omitempty"`
}

// EnsureDeps checks/installs optional Python helpers (`reddrix`, `trendspyg`) and,
// when force is true, pulls `searxng/searxng` if Docker is running.
// Results are throttled via ~/.fusion/deps_check.json (24h TTL) unless force is true.
func EnsureDeps(ctx context.Context, cfg config.Config, force bool, runner BootstrapRunner) DepsReport {
	return EnsureDepsWithState(ctx, cfg, force, runner, filepath.Join(config.DefaultDir(), "deps_check.json"), time.Now().UTC())
}

// EnsureDepsWithState is the testable form of EnsureDeps accepting an explicit state file path and clock.
func EnsureDepsWithState(
	ctx context.Context,
	cfg config.Config,
	force bool,
	runner BootstrapRunner,
	statePath string,
	now time.Time,
) DepsReport {
	_ = cfg
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rep := DepsReport{StatePath: statePath}
	if runner == nil {
		runner = execBootstrapRunner{}
	}

	if !force && statePath != "" {
		if raw, err := os.ReadFile(statePath); err == nil {
			var st depsStateFile
			if json.Unmarshal(raw, &st) == nil && !st.LastChecked.IsZero() && now.Sub(st.LastChecked) < depsCheckTTL {
				rep.Skipped = true
				return rep
			}
		}
	}

	// Pick python executable (python or python3).
	for _, candidate := range []string{"python", "python3"} {
		if _, err := runner.LookPath(candidate); err == nil {
			rep.PythonFound = true
			rep.PythonCmd = candidate
			break
		}
	}
	if rep.PythonFound {
		pipCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		_, err := runner.Run(pipCtx, rep.PythonCmd, "-m", "pip", "install", "--upgrade", "reddrix", "trendspyg")
		cancel()
		if err == nil {
			rep.PipUpdated = true
			rep.PipNote = "reddrix and trendspyg up to date"
		} else {
			rep.PipNote = "optional python helpers update failed (fallback active)"
		}
	} else {
		rep.PipNote = "python not found (optional helpers skipped; built-in fallbacks active)"
	}

	if force {
		if _, err := runner.LookPath("docker"); err == nil {
			infoCtx, cancelInfo := context.WithTimeout(ctx, 3*time.Second)
			_, infoErr := runner.Run(infoCtx, "docker", "info")
			cancelInfo()
			if infoErr == nil {
				pullCtx, cancelPull := context.WithTimeout(ctx, 120*time.Second)
				_, pullErr := runner.Run(pullCtx, "docker", "pull", searxngImage)
				cancelPull()
				if pullErr == nil {
					rep.DockerPulled = true
					rep.DockerNote = "searxng/searxng image updated"
				} else {
					rep.DockerNote = "docker pull searxng/searxng failed"
				}
			}
		}
	}

	if strings.TrimSpace(statePath) != "" {
		_ = os.MkdirAll(filepath.Dir(statePath), 0o700)
		if data, err := json.Marshal(depsStateFile{LastChecked: now.UTC()}); err == nil {
			_ = os.WriteFile(statePath, data, 0o600)
		}
	}
	return rep
}
