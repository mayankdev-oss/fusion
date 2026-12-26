# Fusion setup

[Back to the README](../README.md) · [Windows releases](https://github.com/mayankdev-oss/fusion/releases/latest)

## Install the Windows release

Use Windows x64 and a terminal such as Windows Terminal. Download `fusion-windows-amd64.exe` from **Assets**. GitHub's source archives contain the development files. The EXE contains the app, the Python runtime and the Google AI Mode client.

If you use GitHub CLI, run the following in an empty folder. For a private repository, sign in with `gh auth login` using an account with access.

```powershell
gh release download --repo mayankdev-oss/fusion --pattern "fusion-windows-amd64.exe*"
$expected = (Get-Content .\fusion-windows-amd64.exe.sha256 -Raw).Split(" ")[0]
$actual = (Get-FileHash .\fusion-windows-amd64.exe -Algorithm SHA256).Hash
if ($actual -ne $expected) { throw "Checksum mismatch" }
.\fusion-windows-amd64.exe
```

The checksum file is optional at runtime. To update, close Fusion and replace the EXE. The bundled runtime unpacks into a versioned directory in `%LOCALAPPDATA%\Fusion` on the first Google AI Mode check or search. It does not install a system Python or modify your Python environment.

## First launch

- **Cloud reports**. Select **cloud (Groq)**, press **Enter** and paste your [Groq key](https://console.groq.com/keys). Groq receives your question and permitted evidence excerpts. Choose local AI if you want to run inference on your machine.
- **Social search**. Enter a Monid key to search Reddit and X through Monid. The gateway can use paid fallbacks. Press **Esc** to skip and keep the configured social sources.
- **Google AI Mode**. Paste the token from your [Browserless account](https://www.browserless.io/account/home). Browserless handles the proxy for Google AI Mode. Each web search with a key can consume [Browserless units](https://docs.browserless.io/overview/unit-consumption). Press **Esc** to skip. If a saved Python key is detected, **Ctrl+R** explicitly imports it.
- **First query**. Ask a question and press **Enter**. Try `/sources` to change the selection or `/setup` to revisit the AI choice. Update individual keys with `/key`, `/monid` or `/browserless`.

For a zero-network check, run `.\fusion-windows-amd64.exe --demo`. Demo mode uses synthetic fixtures. Live mode only shows results returned by enabled providers.

## Settings and data

| Location on Windows | Contents |
| --- | --- |
| `%USERPROFILE%\.fusion\config.toml` | Standalone TUI settings |
| `%USERPROFILE%\.fusion\groq.key`, `monid.key`, `browserless.key` | Separate plaintext credentials in the same folder |
| `fusion.db` | Default SQLite history in the working directory |
| `config.local.toml` | Project settings created by `run.ps1` |
| `fusion.local.db` and `fusion.demo.db` | Default project launcher databases |

The standalone TUI and the project launcher use different settings files. They share saved credentials. Headless commands accept `--config <path>`. To disable a saved service, close Fusion, remove its saved key and unset the corresponding environment variable. For Groq, switch to `/local` first so the saved configuration no longer requires a Groq key.

Set variables in the shell that launches Fusion. Fusion does not automatically load `.env`. See [the example](../.env.example). Environment keys take precedence over key files. Keep credentials out of TOML, shell history, shared logs and commits.

| Variable | Purpose |
| --- | --- |
| `GROQ_API_KEY`, `MONID_API_KEY`, `BROWSERLESS_API_KEY` | Optional service keys |
| `OLLAMA_URL` | Ollama base URL, default `http://127.0.0.1:11434` |
| `SEARXNG_URL` | SearXNG base URL, default `http://127.0.0.1:8888` |
| `X_NITTER_URL` | Authorized self-hosted Nitter endpoint |
| `REDDIT_ACCESS_TOKEN`, `REDDIT_USER_AGENT` | Optional direct Reddit OAuth search |
| `FUSION_DB_PATH` | Override the SQLite path |

## Local reports

For Ollama, install and start the service, then download a model. The project profile uses this one.

```powershell
ollama pull qwen2.5:3b
ollama list
```

For the standalone EXE, edit the existing `[inference]` section in `%USERPROFILE%\.fusion\config.toml` while Fusion is closed. Create the file and directory if necessary. Use a model name that appears in `ollama list`.

```toml
[inference]
backend = "local"
local_runtime = "ollama"
local_model = "qwen2.5:3b"
ollama_url = "http://127.0.0.1:11434"
groq_enabled = false
```

Launch Fusion and choose **local ai**. The app also supports llama.cpp. Model weights and inference servers are separate downloads. Fusion does not switch from a failed local model to Groq automatically.

## Search providers

**Web.** The `google` source uses Google AI Mode through Browserless when a key is set. Fusion tries standard web search if Google AI Mode fails or the key is absent. SearXNG is a separate search service. Start Docker Desktop before opening the TUI if you want Fusion to start or create the local `fusion-searxng` container. Headless commands expect services to be running. A built-in DuckDuckGo fallback may be used when enabled and SearXNG is unreachable.

The [project profile](../config.local.example.toml) sets `searxng_engines = ["mwmbl"]` and disables that additional fallback. Use `--time all` with Mwmbl. Check its [dataset terms](https://api.mwmbl.org/static/terms-and-conditions/) for noncommercial use and attribution. JSON output identifies the upstream engine.

**Reddit and X.** The project profile selects `hn_links` for both sources. It searches [Hacker News submissions](https://hn.algolia.com/api) for links to those sites. Coverage is limited to indexed titles and URLs. Dates refer to submissions. The profile keeps those links display-only. An explicit `hn_links` choice takes precedence over a Monid key. To use Monid in this profile, edit the existing `[adapters]` section and set both `reddit_backend` and `x_backend` to `"monid"`. Save the key with `/monid`. Review each provider's collection, display, inference, cache and export permissions.

- For authorized Reddit OAuth search, see [Reddit's builder policy](https://support.reddithelp.com/hc/en-us/articles/42728983564564-Responsible-Builder-Policy) and [OAuth access](https://support.reddithelp.com/hc/en-us/articles/16160319875092-Reddit-Data-API-Wiki). Choose `reddit_backend = "oauth"`, supply a token and user agent through the environment and set authorized scopes in `[permissions.reddit]`. This adapter searches public posts only.
- FxTwitter supports individual X status URLs. For a self-hosted Nitter instance, set `x_backend = "nitter"` and `x_nitter_url`. The release does not install Nitter.

**Trends.** The home feed uses Trending Now RSS. Enable it with `dashboard_enabled = true` under `[trends]`. The project template leaves it off. Keyword Explore is separate and optional. It needs the external `trendspyg` helper and `topic_report_enabled = true`. Enable Trends in `/sources` or supply `--trend-keyword "solar energy"`. When specifying `--source`, include `topic_trends` in the list. A missing data point means unknown interest. See [Google Trends attribution guidance](https://support.google.com/trends/answer/4365538?hl=en).

## Command reference

Run `.\fusion-windows-amd64.exe --help` or add `--help` after a command. Replace placeholders such as `<id>` with values from `history`.

| Command | What it does |
| --- | --- |
| `--demo` | Open the offline interface |
| `doctor --local --json` | Check providers and helpers. Some checks contact providers. The Browserless check only tests the client. |
| `search "question"` | Search with `--mode quick` or `--mode deep`, `--source google,reddit,x`, `--geo US`, `--time all` or `--format json` |
| `search --no-ai "question"` | Skip report synthesis while keeping enabled retrieval services |
| `search --groq --confirm-groq "question"` | Send permitted evidence to Groq when enabled in the selected config |
| `trends --geo IN --limit 10` | List regional topics |
| `history --limit 20` | Show saved searches and IDs |
| `export <id> --format markdown --out report.md` | Export permitted results. JSON is also available. |
| `resynth <id> --groq --confirm-groq` | Generate a Groq report from an existing evidence snapshot |
| `health --json` | Inspect recent failures and circuit state |
| `cache purge` | Purge expired records |

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| Google AI Mode times out or reports a block | Check Browserless units and service availability. The standard search fallback can also time out. Use `/health` to see which provider responded. |
| Local web search refuses the connection | Check Docker Desktop, `docker ps` and `http://127.0.0.1:8888/healthz`. If the existing container is stopped, run `docker start fusion-searxng`. |
| Reddit or X returns zero links | Check `/sources`. Try a shorter query with `hn_links`. For keyword search through Monid, verify the selected adapter and key. |
| Sources appear without a report | Check the local model name and service, or the Groq selection, quota and permissions. Display-only sources cannot be used for inference. |
| The mouse wheel moves terminal history | Use a terminal that supports mouse reporting. **Tab** and **j / k** also work. |
| The app asks for Python | Check that you opened the Windows release EXE. Source builds and optional keyword Trends have separate requirements. |

## Build from source

Install Go 1.26.3 or a compatible newer toolchain. The core uses Bubble Tea and pure-Go SQLite with CGO disabled.

```powershell
gh repo clone mayankdev-oss/fusion
Set-Location fusion
.\scripts\setup.ps1
.\run.ps1 --demo
.\run.ps1
```

The launcher copies [config.local.example.toml](../config.local.example.toml) once, then uses `config.local.toml`. Edit that copy for your machine. Source builds without a bundled runtime can use `python -m pip install google-ai-mode-py==1.0.0`. To install optional keyword Trends, use `.\scripts\setup.ps1 -InstallHelpers`.

### Create the portable Windows EXE

On Windows x64, install Python with pip on the build machine and run this from the repository root.

```powershell
python -I .\scripts\build-portable.py
```

The builder verifies pinned CPython and wheel hashes, packages the client and parser, runs the portable test suite and writes the EXE and SHA-256 file under `dist\`. The runtime archive is generated locally and ignored by Git. The Windows launcher and setup scripts use it when present. Only the maintainer needs the build tools.

### Test the core

```sh
go mod verify
go test -count=1 ./...
go vet ./...
CGO_ENABLED=0 go build -o ./bin/fusion ./cmd/fusion
./bin/fusion search --demo "Go terminal libraries"
```

The last two commands use a Unix shell. On Windows, `.\scripts\setup.ps1` verifies modules, runs tests and vet, builds `bin\fusion.exe` and installs the `fusion` command.
