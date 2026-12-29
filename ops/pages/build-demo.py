#!/usr/bin/env python3
"""Turn the exported sample-fleet console pages into the static demo on GitHub Pages.

Export the pages first:
  CLAWCTL_DEMO_DIR=DIR go test ./internal/web -run '^TestDemoFleetExport$' -count=1
Then:
  python3 ops/pages/build-demo.py --fixtures DIR --out site/demo

The export holds DIR/demo/NAME.LANG.html for every page in DIR/demo/pages.json,
in English (en) and Traditional Chinese (zh-Hant). The build writes NAME.html
(English) and NAME.zh-Hant.html, and an index of the pages marked Listed. Each page links to the other demo
pages in its own language, and the console's language switch opens the same
page in the other language. A link to any other console route opens the demo
index, and forms do not submit. The build checks its own output and exits with
an error when a link, a page or a language is wrong.
"""
import argparse
import html
import json
import pathlib
import re
import sys

# Languages: export suffix, output suffix, html lang, banner and labels.
LANGUAGES = {
    "en": {
        "out": "",
        "other": "zh-Hant",
        "banner": "<strong>Static preview with sample data.</strong> "
                  "<span>Forms do not submit. Links outside the demo open the demo index.</span>",
        "index": "Demo index",
        "home": "AI-Intune home",
        "switch": "繁體中文",
        "switch_lang": "zh-Hant",
    },
    "zh-Hant": {
        "out": ".zh-Hant",
        "other": "en",
        "banner": "<strong>靜態預覽，內容是範例資料。</strong>"
                  "<span>表單不會送出；連到展示以外頁面的連結會開啟展示目錄。</span>",
        "index": "展示目錄",
        "home": "AI-Intune 首頁",
        "switch": "English",
        "switch_lang": "en",
    },
}

# Page name to (English title, Chinese title, English summary, Chinese summary).
PAGE_TEXT = {
    "dashboard": ("Dashboard", "儀表板",
                  "Fleet health, devices that need attention, and recent changes.",
                  "機隊健康狀態、需要處理的裝置與最近的變更。"),
    "attention": ("Attention", "待處理事項",
                  "Open health findings by device, with the evidence, and the ones an admin acknowledged or deferred until a date.",
                  "依裝置列出尚未解決的健康問題與證據，以及管理員已確認收到或延後處理到某個日期的項目。"),
    "devices": ("Devices", "裝置",
                "Twelve sample machines on Linux, macOS and Windows, with reporting state and filters. Each one opens.",
                "十二台 Linux、macOS 與 Windows 範例機器，含回報狀態與篩選；每一台都能點開。"),
    "device": ("One machine", "單一機器",
               "One build runner: check-ins, reported facts, profile, jobs and actions.",
               "一台建置機器：回報、量到的事實、設定檔、工作與可用動作。"),
    "enrollment": ("Enrollment", "註冊",
                   "Register a machine and issue a one-time enrollment ticket.",
                   "登記機器並發出一次性的註冊票證。"),
    "configuration": ("Configuration", "設定",
                      "Settings policies the Hub checks against what each agent reports.",
                      "Hub 拿來比對每個 agent 回報內容的設定原則。"),
    "compliance": ("Compliance", "合規性",
                   "Policies judged only on facts the Hub measures itself.",
                   "只用 Hub 自己量到的事實來判定的原則。"),
    "ai-policy": ("AI policy", "AI 政策",
                  "AI roles, their assignments and the devices where each role is in effect.",
                  "AI 角色、角色的指派，以及角色已生效的裝置。"),
    "updates": ("Updates", "更新",
                "Update channels and which machines run which release.",
                "更新通道，以及每台機器跑的版本。"),
    "apps": ("Apps", "應用程式",
             "The AI CLI catalog and sign-ins that need an admin.",
             "AI CLI 目錄與需要管理員處理的登入。"),
    "deployments": ("Deployments", "部署",
                    "A canary rollout of the OpenClaw gateway, in progress.",
                    "進行中的 OpenClaw gateway canary 部署。"),
    "jobs": ("Jobs", "工作",
             "Jobs the Hub sent to agents and what each one reported back.",
             "Hub 派給 agent 的工作，以及每項工作回報的結果。"),
    "reports": ("Reports", "報表",
                "Fleet reports with CSV exports.",
                "機隊報表，可匯出 CSV。"),
    "error-records": ("Error records", "錯誤記錄",
                      "The errors Agents upload: the most frequent ones, the machines they affect and each record.",
                      "Agent 上傳的錯誤：最常發生的錯誤、受影響的機器，以及每一筆記錄。"),
    "usage": ("AI usage", "AI 用量",
              "Claude Code and OpenClaw token counts, daily budgets, 15-minute rates and suspected stalls by device.",
              "各裝置的 Claude Code 與 OpenClaw 詞元用量、日預算、15 分鐘速率及疑似空轉狀態。"),
    "software": ("Software report", "軟體報表",
                 "Every AI CLI version each machine reports.",
                 "每台機器回報的每個 AI CLI 版本。"),
    "install": ("Install report", "安裝報表",
                "Whether each assigned app is installed where it should be.",
                "每個指派的應用程式是否裝在該裝的地方。"),
    "update-report": ("Update status", "更新狀態",
                      "Which OpenClaw version each machine was asked for and runs, and what holds it back.",
                      "每台機器要它裝哪個 OpenClaw 版本、正在跑哪個，以及是什麼擋住它。"),
    "changes": ("Changes", "變更",
                "What changed on each machine, and when, from the Hub's ledger.",
                "依 Hub 記錄，每台機器在什麼時候改了什麼。"),
    "audit": ("Audit log", "稽核記錄",
              "Every admin change, who made it and the reason they gave.",
              "每一筆管理員變更、由誰做、留下的理由。"),
}

RAW_TEXT = re.compile(r"(<(style|script)\b[^>]*>.*?</\2>)", re.S | re.I)
URL_ATTR = re.compile(r'(\s(?:href|action|formaction|src)=")([^"]*)(")', re.I)
FORM_TAG = re.compile(r"<form\b[^>]*>", re.I)
LANGUAGE_FORM = re.compile(r'<form class="language-form"[^>]*>(.*?)</form>', re.S | re.I)
HIDDEN_INPUT = re.compile(r'\s*<input type="hidden"[^>]*>', re.I)
BODY_TAG = re.compile(r"<body\b[^>]*>", re.I)
HEAD_END = re.compile(r"</head>", re.I)
ID_ATTR = re.compile(r'\sid="([^"]+)"')
HAN = re.compile(r"[㐀-鿿豈-﫿]")
MAIN = re.compile(r'<main\b[^>]*id="main-content"[^>]*>(.*?)</main>', re.S | re.I)
TAG = re.compile(r"<[^>]+>")

INERT_FORMS = (
    "<script>document.addEventListener('submit',function(e){e.preventDefault();"
    "var f=e.target;if(f&&f.dataset&&f.dataset.demoHref){location.href=f.dataset.demoHref;}});</script>"
)

BANNER_CSS = """
.demo-banner{
  position:relative;z-index:1000;display:flex;flex-wrap:wrap;gap:8px 16px;align-items:center;
  padding:8px 16px;background:var(--accent-soft);border-bottom:1px solid var(--accent);
  font-size:var(--text-small);line-height:1.5;
}
"""


def out_name(name, lang):
    return f"{name}{LANGUAGES[lang]['out']}.html"


def banner(name, lang):
    text = LANGUAGES[lang]
    other = text["other"]
    return (f'<div role="note" class="demo-banner" lang="{lang}">\n'
            f"{text['banner']}\n"
            f'<a href="index.html">{text["index"]}</a>\n'
            f'<a href="{out_name(name, other)}" hreflang="{text["switch_lang"]}" lang="{text["switch_lang"]}">{text["switch"]}</a>\n'
            f'<a href="../">{text["home"]}</a>\n'
            "</div>")


class Routes:
    """Maps console paths to the exported demo pages."""

    def __init__(self, pages):
        self.by_route = {}
        for page in pages:
            route = page["Route"]
            if route in self.by_route:
                sys.exit(f"pages.json lists route {route} twice")
            self.by_route[route] = page["Name"]

    def name(self, path):
        return self.by_route.get(path)


def rewrite_url(url, lang, routes, ids_by_file):
    if not url.startswith("/") or url.startswith("//"):
        return url  # in-page, external, or already relative
    path, _, fragment = url.partition("#")
    # A query can identify an exported page. Other filters open the base page.
    name = routes.name(path) or routes.name(path.partition("?")[0])
    if name is None:
        return "index.html"
    target = out_name(name, lang)
    if fragment and fragment in ids_by_file.get(target, set()):
        return f"{target}#{fragment}"
    return target


def language_switch(name, lang):
    """Turns the console's language form into a link to the same page in the other language."""
    target = out_name(name, LANGUAGES[lang]["other"])

    def replace(match):
        inner = HIDDEN_INPUT.sub("", match.group(1))
        return (f'<form class="language-form" method="get" action="{target}" data-demo-href="{target}">'
                f"{inner}</form>")
    return replace


def rewrite_page(source, name, lang, routes, ids_by_file):
    source, count = LANGUAGE_FORM.subn(language_switch(name, lang), source, count=1)
    if count != 1:
        sys.exit(f"{name}.{lang}: no console language switch to point at the other language")
    parts = RAW_TEXT.split(source)
    out = []
    # split() with two groups yields: text, whole raw block, tag name, text, ...
    for i in range(0, len(parts), 3):
        text = parts[i]
        text = FORM_TAG.sub(
            lambda m: re.sub(r'\smethod="[^"]*"', ' method="get"', m.group(0), flags=re.I), text)
        text = URL_ATTR.sub(lambda m: m.group(1) + html.escape(
            rewrite_url(html.unescape(m.group(2)), lang, routes, ids_by_file), quote=True) + m.group(3), text)
        out.append(text)
        if i + 1 < len(parts):
            out.append(parts[i + 1])
    page = "".join(out).replace("</style>", BANNER_CSS + "</style>", 1)
    other = out_name(name, LANGUAGES[lang]["other"])
    head = ('<meta name="robots" content="noindex">\n'
            f'<link rel="alternate" hreflang="{LANGUAGES[lang]["switch_lang"]}" href="{other}">\n</head>')
    page = HEAD_END.sub(head, page, count=1)
    page = BODY_TAG.sub(lambda m: m.group(0) + "\n" + banner(name, lang), page, count=1)
    return page.replace("</body>", INERT_FORMS + "\n</body>", 1)


def index_page(pages):
    items = []
    for page in (page for page in pages if page.get("Listed")):
        en, zh, en_sum, zh_sum = PAGE_TEXT[page["Name"]]
        name = page["Name"]
        items.append(f"""      <li>
        <a class="lang-en" href="{out_name(name, 'en')}">{en}</a>
        <a class="lang-zh" href="{out_name(name, 'zh-Hant')}" lang="zh-Hant">{zh}</a>
        <p class="lang-en">{en_sum}</p>
        <p class="lang-zh" lang="zh-Hant">{zh_sum}</p>
      </li>""")
    return f"""<!doctype html>
<html lang="en" data-lang="en">
  <head>
    <meta charset="utf-8">
    <meta name="viewport" content="width=device-width, initial-scale=1">
    <meta name="description" content="Static preview of the AI-Intune web console with a sample fleet.">
    <link rel="canonical" href="https://ted-h-com.github.io/AI-Intune/demo/">
    <link rel="icon" href="../favicon.svg" type="image/svg+xml">
    <link rel="stylesheet" href="../styles.css">
    <title>AI-Intune console demo</title>
  </head>
  <body>
    <header class="site-header">
      <div class="header-inner">
        <a class="brand" href="../"><img src="../logo.svg" alt=""><span>AI-Intune</span></a>
        <nav class="site-nav is-static" aria-label="Demo navigation">
          <a href="../#install"><span class="lang-en">Install</span><span class="lang-zh">安裝</span></a>
          <div class="language-switch" aria-label="Language">
            <button type="button" data-language="en" aria-pressed="true">EN</button>
            <button type="button" data-language="zh" aria-pressed="false">繁中</button>
          </div>
        </nav>
      </div>
    </header>
    <main id="main" class="section demo-index">
      <p class="notice" role="note">
        <strong class="lang-en">Static preview with sample data.</strong>
        <strong class="lang-zh">靜態預覽，內容是範例資料。</strong>
        <span class="lang-en">These pages are rendered by the console's own templates from a sample fleet of twelve machines and two admins. Every page is in English and Traditional Chinese. Forms do not submit.</span>
        <span class="lang-zh">這些頁面由主控台自己的範本產生，資料是十二台機器與兩位管理員的範例機隊。每一頁都有英文與繁體中文版。表單不會送出。</span>
      </p>
      <h1><span class="lang-en">Console demo</span><span class="lang-zh">主控台展示</span></h1>
      <ul class="demo-list">
{chr(10).join(items)}
      </ul>
    </main>
    <script src="../app.js"></script>
  </body>
</html>
"""


def main_text(page):
    match = MAIN.search(page)
    if not match:
        return None
    return html.unescape(TAG.sub(" ", match.group(1)))


def check(out, pages, routes):
    """Checks every built page; returns a list of problems."""
    problems = []
    files = {path.name: path.read_text(encoding="utf-8") for path in out.glob("*.html")}
    ids = {name: set(ID_ATTR.findall(text)) for name, text in files.items()}
    for page in pages:
        for lang in LANGUAGES:
            name = out_name(page["Name"], lang)
            target = rewrite_url(page["Route"], lang, routes, ids)
            if target != name:
                problems.append(f"{name}: links to its console route resolve to {target}")
            text = files.get(name)
            if text is None:
                problems.append(f"{name} was not written")
                continue
            body = main_text(text)
            if body is None:
                problems.append(f"{name} has no main content")
            elif lang == "en" and HAN.search(body):
                problems.append(f"{name} shows Chinese in its main content: {HAN.search(body).group(0)}")
            elif lang == "zh-Hant" and not HAN.search(body):
                problems.append(f"{name} has no Chinese in its main content")
            if f'<html lang="{lang}"' not in text:
                problems.append(f"{name} does not declare lang={lang}")
            if re.search(r'<form\b[^>]*method="post"', text, re.I):
                problems.append(f"{name} still has a form that posts")
            if 'class="demo-banner"' not in text:
                problems.append(f"{name} has no demo banner")
    for name, text in files.items():
        markup = RAW_TEXT.sub("", text)
        if len(re.findall(r"<h1\b", markup, re.I)) != 1:
            problems.append(f"{name} must have exactly one h1")
        if re.search(r"<[a-z][^>]*\sstyle\s*=", markup, re.I):
            problems.append(f"{name} has an inline style")
        for match in URL_ATTR.finditer(markup):
            url = html.unescape(match.group(2))
            if url.startswith(("http://", "https://", "mailto:", "?", "../")) or url == "":
                continue
            if url.startswith("/"):
                problems.append(f"{name} still links to the console route {url}")
                continue
            target, _, fragment = url.partition("#")
            target = target or name
            if target not in files:
                problems.append(f"{name} links to {url}, which the demo does not have")
            elif fragment and fragment not in ids[target]:
                problems.append(f"{name} links to {url}, which has no #{fragment}")
    return problems


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--fixtures", required=True, type=pathlib.Path,
                        help="the CLAWCTL_DEMO_DIR the export wrote to")
    parser.add_argument("--out", required=True, type=pathlib.Path)
    args = parser.parse_args()

    export = args.fixtures / "demo"
    manifest = export / "pages.json"
    if not manifest.is_file():
        sys.exit(f"missing {manifest}; export the pages with TestDemoFleetExport first")
    pages = json.loads(manifest.read_text(encoding="utf-8"))
    routes = Routes(pages)
    missing = [page["Name"] for page in pages if page.get("Listed") and page["Name"] not in PAGE_TEXT]
    if missing:
        sys.exit(f"no index title for {', '.join(missing)}; add it to PAGE_TEXT")

    sources = {}
    for page in pages:
        for lang in LANGUAGES:
            path = export / f"{page['Name']}.{lang}.html"
            if not path.is_file():
                sys.exit(f"missing {path}")
            sources[(page["Name"], lang)] = path.read_text(encoding="utf-8")
    ids_by_file = {out_name(name, lang): set(ID_ATTR.findall(src)) for (name, lang), src in sources.items()}

    args.out.mkdir(parents=True, exist_ok=True)
    for stale in args.out.glob("*.html"):
        stale.unlink()
    for (name, lang), src in sources.items():
        (args.out / out_name(name, lang)).write_text(rewrite_page(src, name, lang, routes, ids_by_file),
                                                     encoding="utf-8")
    (args.out / "index.html").write_text(index_page(pages), encoding="utf-8")

    problems = check(args.out, pages, routes)
    if problems:
        for problem in problems:
            print(problem, file=sys.stderr)
        sys.exit(f"the demo in {args.out} has {len(problems)} problem{'s' if len(problems) != 1 else ''}")
    listed = sum(1 for page in pages if page.get("Listed"))
    print(f"{args.out}: {len(pages)} pages ({listed} on the index) in English and Traditional Chinese, and index.html")


if __name__ == "__main__":
    main()
