#!/usr/bin/env sh
set -eu

echo "==> Checking optional Python helpers (reddrix, trendspyg)..."
if command -v python3 >/dev/null 2>&1; then
    python3 -m pip install --upgrade reddrix trendspyg || echo "    pip update failed (built-in fallbacks remain active)."
elif command -v python >/dev/null 2>&1; then
    python -m pip install --upgrade reddrix trendspyg || echo "    pip update failed (built-in fallbacks remain active)."
else
    echo "    python not found; skipping (fusion has built-in DuckDuckGo web/reddit fallback)."
fi

echo "==> Checking optional local services..."
command -v docker >/dev/null 2>&1 && echo "    docker found." || echo "    docker not found (SearXNG container optional)."
command -v ollama >/dev/null 2>&1 && echo "    ollama found." || echo "    ollama not found (local inference optional; cloud Groq supported)."

echo "==> Building and installing fusion..."
CGO_ENABLED=0 go install ./cmd/fusion
echo "Done. Run: fusion"
