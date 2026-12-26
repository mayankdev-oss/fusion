//go:build portable

package providers

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPortableGoogleWithoutSystemPython(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Fusion Test")
	t.Setenv("LOCALAPPDATA", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", filepath.Join(os.Getenv("SystemRoot"), "System32"))
	t.Setenv("PYTHONPATH", filepath.Join(home, "missing"))
	t.Setenv("BROWSERLESS_API_KEY", "")
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	res, err := runGoogleAI(ctx, map[string]any{"check": true})
	if err != nil || !res.Ready {
		t.Fatalf("bundled import check failed: %+v, %v", res, err)
	}
	python, err := googlePython()
	if err != nil || !strings.HasPrefix(python, home+string(os.PathSeparator)) {
		t.Fatalf("unexpected interpreter %q: %v", python, err)
	}
	// Exercise the actual bridge, client, parser and cleanup without a billable request.
	const fixture = `
from google_ai_mode_py.browserless import BrowserlessClient
async def offline(self, *args, **kwargs):
    html = "<body><nav>Skip to main content</nav><main><p>Solar panels convert sunlight into electricity using photovoltaic cells.</p></main><footer>Sign in</footer></body>"
    return {"goto": {"status": 200}, "mainHtml": {"value": html}}
BrowserlessClient._run_bql = offline
`
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "-X", "utf8", "-c", fixture+googleBridge)
	cmd.Stdin = strings.NewReader(`{"key":"test-only","query":"solar panels","geo":"IN","lang":"en"}`)
	out, err := cmd.CombinedOutput()
	if err != nil || json.Unmarshal(out, &res) != nil || !strings.Contains(res.Text, "photovoltaic") || strings.Contains(res.Text, "Sign in") {
		t.Fatalf("bundled offline response: %v %s", err, out)
	}
}
