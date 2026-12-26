"""Isolated one-shot bridge for google-ai-mode-py 1.0.0. Read secrets on stdin."""
import asyncio
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory


def answer_content(answer):
    """Prefer the response pane when the package falls back to document.body."""
    from bs4 import BeautifulSoup
    from google_ai_mode_py.parser import parse_folwr_response

    html = answer.raw_html
    if not html or "data-target-container-id=" in html:
        return answer.text
    soup = BeautifulSoup(html, "html.parser")
    pane = (soup.select_one('[data-xid="aim-threads-view"]')
            or soup.select_one('main, [role="main"], #main-col')
            or soup.body or soup)
    for element in pane.select(
        'nav, header, footer, form, dialog, [hidden], [aria-hidden="true"], '
        '[role="navigation"], [role="dialog"], [role="search"], '
        '[role="toolbar"], [role="menu"], [role="button"]'
    ):
        element.decompose()
    return parse_folwr_response(str(pane), include_citations=False).text


def main():
    from google_ai_mode_py.client import AIModeClient
    from google_ai_mode_py.config import Settings

    request = json.load(sys.stdin)
    if request.get("check"):
        from google_ai_mode_py.browserless import BrowserlessClient
        from google_ai_mode_py.parser import parse_folwr_response
        from bs4 import BeautifulSoup
        import certifi
        return {"ready": callable(BrowserlessClient.fetch_ai_mode_via_bql)
                and callable(parse_folwr_response) and callable(BeautifulSoup)
                and Path(certifi.where()).is_file()}
    with TemporaryDirectory(prefix="fusion-google-") as directory:
        root = Path(directory)
        settings = Settings(
            lang=request["lang"],
            browserless_api_key=request["key"],
            auto_save=False,
            cookie_file=root / "cookies.json",
            conversations_dir=root / "history",
            max_retries=1,
            auto_bootstrap_cookies=False,
            fallback_to_bql=False,
        )
        # A single user-selected Browserless session, never a retry on a block.
        # Keep the package's normal usage ledger and quota enforcement.
        client = AIModeClient(settings=settings)
        answer = asyncio.run(client.browserless.fetch_ai_mode_via_bql(
            request["query"], preferred_country=request.get("geo"), max_rotations=1
        ))
        return {
            "text": answer_content(answer)[:32000],
            "citations": [item.to_dict() for item in answer.citations[:50]],
        }


if __name__ == "__main__":
    try:
        result = main()
    except Exception as exc:
        # Package exception messages can contain credential-bearing URLs.
        result = {"error": type(exc).__name__}
    print(json.dumps(result, ensure_ascii=True))
