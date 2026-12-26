# Fusion

Research a question from your terminal. Fusion gathers web results and discussions from Reddit and X, then builds a report with citations you can open. Read sources as they arrive, switch between local AI and Groq, and export your findings as Markdown or JSON.

**[Download Fusion for Windows x64](https://github.com/mayankdev-oss/fusion/releases/latest/download/fusion-windows-amd64.exe)** · [Releases and checksums](https://github.com/mayankdev-oss/fusion/releases/latest) · [Setup and troubleshooting](docs/setup.md)

![Fusion showing sources beside a Google AI Mode answer and the status of each provider](docs/images/research.png)

## Get started on Windows

1. Download **`fusion-windows-amd64.exe`** from the release assets. Put it in a folder where you can save files and open it. The portable build includes Python and `google-ai-mode-py`. The cloud setup needs only the EXE and your own keys.
2. Choose **cloud (Groq)** with the arrow keys and press **Enter**. Paste your Groq key for reports. If you already run a compatible local model, choose **local ai** instead.
3. Choose **use monid** and paste your key for Reddit and X searches, or press **Esc** to skip. At the Google AI Mode prompt, paste a [Browserless key](https://www.browserless.io/account/home) or press **Esc** for standard web search.
4. Type a question and press **Enter**. Try `How does SQLite handle concurrent writes?`

Fusion asks which AI backend to use on each live launch. You can reuse saved keys. To try the interface offline with sample data, run this in PowerShell from the download folder.

```powershell
.\fusion-windows-amd64.exe --demo
```

### Which keys do I need?

| Feature | Service | Change it in Fusion |
| --- | --- | --- |
| Generate a cloud report | [Groq](https://console.groq.com/keys) | `/key` or `/cloud` |
| Search Reddit and X through a gateway | [Monid](https://monid.ai/) | `/monid` |
| Get a Google AI Mode answer and references | [Browserless](https://www.browserless.io/account/home) | `/browserless` |
| Generate a report on your machine | [Ollama or llama.cpp](docs/setup.md#local-reports) | `/local` |

Only enable the services you want to use. Browserless sessions, Monid requests and Groq inference can consume credits. Local inference keeps report generation on your device. Live searches still send queries to the selected services.

**Keep your keys private.** Fusion saves entered keys in separate plaintext files under `%USERPROFILE%\.fusion`. Share the EXE alone. See [settings and data](docs/setup.md#settings-and-data) for file locations and environment overrides.

## Search and read

![Home screen with a question and regional trending topics](docs/images/home.png)

Type `/` to open the command menu. Use `/quick` or `/deep` to set the search depth, `/geo US` to switch region and `/sources` to choose providers. Selecting a home trend fills the search box. Press **Enter** to submit it. Ordinary searches skip keyword Trends unless you enable it.

| In the results view | Action |
| --- | --- |
| Mouse wheel | Scroll the panel under the pointer, or the visible tab in a narrow terminal |
| **Tab** | Switch between sources and report |
| **↑ ↓** or **j / k** | Move through the focused panel |
| **n / p** then **Enter** | Select a citation in the report and jump to its source |
| **Enter** on a source | Open its link in your browser |
| **e** | Export the report as Markdown |
| **r** | Retry the search, which may use additional credits |
| **Esc** | Cancel a running search or return home |

Use `/history` to reopen saved searches and `/health` to check provider status. **Ctrl+C** exits Fusion.

<details>
<summary>See a completed report with citations and provider limitations</summary>

![Report showing cited findings, limitations and a source list](docs/images/report.png)

</details>

A provider can time out while others return results. Check the status line and the report’s limitations before relying on an answer. Fusion checks that citations refer to retrieved sources. Read the linked material to verify each claim. Screenshots illustrate the interface and may contain inaccurate generated text.

## Command line

```powershell
# Offline example with a report
.\fusion-windows-amd64.exe search --demo "Go terminal libraries"

# Live web results without a separate AI report
.\fusion-windows-amd64.exe search --source google --no-ai "SQLite WAL mode"

# List searches and export a saved report using its ID
.\fusion-windows-amd64.exe history
.\fusion-windows-amd64.exe export 'replace-with-search-id' --format markdown --out report.md
```

`--no-ai` skips report generation. If a Browserless key is configured, web retrieval can still consume Browserless units. For a saved TUI configuration, pass `--config "$HOME\.fusion\config.toml"` to headless commands.

## Build and configure

- [Windows release build, source setup and tests](docs/setup.md#build-from-source)
- [Local models, web fallback and provider configuration](docs/setup.md#local-reports)
- [CLI reference and troubleshooting](docs/setup.md#command-reference)
- [Environment variable template](.env.example) and [Windows project profile](config.local.example.toml)
- [Product requirements](new_prd.md) and [technical requirements](new_trd.md) use the original working name SIGNAL.
