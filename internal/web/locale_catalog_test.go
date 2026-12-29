package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/state"
)

var (
	messageVerbRE        = regexp.MustCompile(`%[-+# 0]*[0-9]*(?:\.[0-9]+)?[a-zA-Z%]`)
	templateMessageRefRE = regexp.MustCompile(`\.T\s+"([^"]+)"`)
	goMessageRefRE       = regexp.MustCompile(`"([a-z_]+\.[a-z0-9_.]+)"`)
	templateActionRE     = regexp.MustCompile(`(?s)\{\{.*?\}\}`)
	decorativeMarkupRE   = regexp.MustCompile(`(?s)<[a-z]+\b[^>]*\baria-hidden="true"[^>]*>[^<]*</[a-z]+>`)
	markupTagRE          = regexp.MustCompile(`(?s)<[^>]*>`)
	visibleAttributeRE   = regexp.MustCompile(`\b(?:placeholder|aria-label|title|alt)="([^"]*)"`)
)

func TestMessageCatalog(t *testing.T) {
	sources := map[string]string{}
	templates, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range templates {
		raw, err := templateFS.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sources[path] = string(raw)
		for _, match := range templateMessageRefRE.FindAllStringSubmatch(string(raw), -1) {
			if _, ok := messages[match[1]]; !ok {
				t.Errorf("%s reads message %q, which the catalog does not have", path, match[1])
			}
		}
	}
	goFiles, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range goFiles {
		if strings.HasSuffix(path, "_test.go") || path == "locale_catalog.go" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sources[path] = string(raw)
	}

	ids := make([]string, 0, len(messages))
	groups := map[string]bool{}
	for id := range messages {
		ids = append(ids, id)
		groups[strings.SplitN(id, ".", 2)[0]] = true
	}
	sort.Strings(ids)
	// Go code names messages for templates to render, as in localized("id")
	// or in a table of ids. A literal in a catalog group that the catalog does
	// not have would fail only when a page reached it.
	for path, source := range sources {
		if !strings.HasSuffix(path, ".go") {
			continue
		}
		for _, match := range goMessageRefRE.FindAllStringSubmatch(source, -1) {
			id := match[1]
			if !groups[strings.SplitN(id, ".", 2)[0]] || strings.HasSuffix(id, ".html") {
				continue
			}
			if _, ok := messages[id]; !ok {
				t.Errorf("%s names message %q, which the catalog does not have", path, id)
			}
		}
	}
	for _, id := range ids {
		m := messages[id]
		if strings.TrimSpace(m.en) == "" || strings.TrimSpace(m.zhHant) == "" {
			t.Errorf("message %q is missing a locale: en=%q zh-Hant=%q", id, m.en, m.zhHant)
		}
		for _, r := range m.en {
			if unicode.Is(unicode.Han, r) {
				t.Errorf("English message %q contains Chinese text: %q", id, m.en)
				break
			}
		}
		if en, zh := messageVerbRE.FindAllString(m.en, -1), messageVerbRE.FindAllString(m.zhHant, -1); !reflect.DeepEqual(en, zh) {
			t.Errorf("message %q takes %v in English and %v in Traditional Chinese", id, en, zh)
		}
		used := false
		for _, source := range sources {
			if strings.Contains(source, `"`+id+`"`) {
				used = true
				break
			}
		}
		if !used {
			t.Errorf("message %q is not read by any template or Go source", id)
		}
	}

	for _, candidate := range state.AllStates {
		id, ok := machineStateLabelIDs[candidate]
		if _, known := messages[id]; !ok || !known {
			t.Errorf("state %q has no catalog label (id %q)", candidate, id)
		}
	}
}

// localizedPartials are templates that a localized page includes. They are
// not pages of their own, so they are not in localizedTemplates.
var localizedPartials = []string{"ai_policy_parts.html", "machines_index.html", "disk_setup.html", "update_ring_pause_deployments.html"}

// TestLocalizedTemplatesTakeEveryWordFromTheCatalog fails for a word typed
// into the markup of the shell or of a localized page. Such a word renders in
// one language whatever the request asked for.
func TestLocalizedTemplatesTakeEveryWordFromTheCatalog(t *testing.T) {
	files := append([]string{"base.html"}, localizedPartials...)
	for page := range localizedTemplates {
		files = append(files, page)
	}
	sort.Strings(files)
	for _, file := range files {
		for _, text := range templateMarkupText(t, file) {
			if strings.IndexFunc(text, unicode.IsLetter) >= 0 {
				t.Errorf("%s types %q into its markup; read it from the message catalog", file, text)
			}
		}
	}
}

// TestEveryPageDeclaresTheLanguageItIsWrittenIn keeps the page registry in
// step with the templates: every console page takes its words from the
// catalog, so its main region follows the console language. A page left out
// of localizedTemplates would tell screen readers and translators that it is
// written in Chinese.
func TestEveryPageDeclaresTheLanguageItIsWrittenIn(t *testing.T) {
	pages := map[string]bool{}
	files, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		raw, err := templateFS.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `{{template "head"`) {
			continue
		}
		file := strings.TrimPrefix(path, "templates/")
		pages[file] = true
		if !localizedTemplates[file] {
			t.Errorf("%s is not in localizedTemplates; take its words from the catalog and list it there", file)
		}
	}
	for file := range localizedTemplates {
		if !pages[file] {
			t.Errorf("%s is registered but is not a page template", file)
		}
	}

	s, previews := interfacePreviewServer(t)
	for name, path := range previews {
		for _, lang := range []string{"en", "zh-Hant"} {
			if got := submatch(mainLangRE, getInLanguage(t, s, path, lang)); got != lang {
				t.Errorf("%s in %s: main lang = %q", name, lang, got)
			}
		}
	}
}

// templateMarkupText is the text a template types into its markup: text
// nodes and spoken attributes, without template actions or decorative marks.
func templateMarkupText(t *testing.T, file string) []string {
	t.Helper()
	raw, err := templateFS.ReadFile("templates/" + file)
	if err != nil {
		t.Fatal(err)
	}
	markup := decorativeMarkupRE.ReplaceAllString(templateActionRE.ReplaceAllString(string(raw), ""), "")
	var text []string
	for _, attribute := range visibleAttributeRE.FindAllStringSubmatch(markup, -1) {
		text = append(text, attribute[1])
	}
	return append(text, strings.Fields(markupTagRE.ReplaceAllString(markup, " "))...)
}

// chineseCatalogEnglishWords are the English words a Traditional Chinese
// message may keep: product and channel names, Unix terms an operator types
// or searches for, setting values such as OpenClaw's gateway.mode=local, and
// the letters of a worked example.
var chineseCatalogEnglishWords = map[string]bool{
	"A": true, "B": true, "Z": true, "v": true, "ms": true, "KiB": true,
	"AI-Intune": true, "Agent": true, "Antigravity": true, "Claude": true, "Code": true, "Codex": true,
	"Grok": true, "Hermes": true, "Hub": true, "OpenClaw": true, "Server": true, "Store": true,
	"bat-server": true, "clawctl": true, "clawctl-agent": true, "hub": true, "openclaw": true, "openclaw-gateway": true,
	"Canary": true, "canary": true, "Stable": true, "stable": true,
	"Cloudflare": true, "OAuth": true, "SQLite": true, "Tunnel": true, "Tailscale": true, "Tailnet": true, "tailnet": true, "Telegram": true,
	"Linux": true, "macOS": true, "Windows": true, "PowerShell": true, "Node": true, "node": true, "npm": true,
	"Cron": true, "KillMode": true, "User-Agent": true, "active": true, "cgroup": true, "crash-loop": true,
	"current": true, "drop-in": true, "linger": true, "machine-id": true, "memcg": true, "none": true,
	"noop": true, "oomd": true, "root": true, "socket": true, "stderr": true, "stdout": true, "sudo": true,
	"sudoers": true, "systemd": true, "systemctl": true, "daemon-reload": true, "true": true, "user": true, "local": true,
	"LaunchAgent": true, "launchd": true,
	"clawctl-policy-helper": true, "enable": true, "status": true,
	"Bitwarden": true, "Secrets": true, "Manager": true, "bws": true, "Wi-Fi": true, "unattended-upgrades": true, "service": true,
	"Docker": true, "Cargo": true, "uv": true, "MiB": true, "inode": true, "Discord": true, "Webhook": true, "env": true,
	"direct-db-cli": true, "fast-fleet": true, "fleet-floor": true, "operator-api": true,
	"OpenAPI": true, "Authorization": true, "Bearer": true, "Idempotency-Key": true, "operator-admin": true,
}

var (
	chineseCatalogWordRE = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]*(?:[-._/+][A-Za-z0-9]+)*`)
	// chineseCatalogNameRE matches what a message quotes for the operator to
	// type: a command-line flag or an address.
	chineseCatalogNameRE = regexp.MustCompile(`--[A-Za-z0-9-]+|https?://[^\s，。）]*`)
)

// TestChineseMessagesSayThingsInChinese fails for an English word in a
// Traditional Chinese message that is not a name or a term in
// chineseCatalogEnglishWords. Acronyms, versions and identifiers (a word
// with a digit, an underscore, a dot or a slash) are names already.
func TestChineseMessagesSayThingsInChinese(t *testing.T) {
	ids := make([]string, 0, len(messages))
	for id := range messages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		text := markupTagRE.ReplaceAllString(messageVerbRE.ReplaceAllString(messages[id].zhHant, ""), "")
		text = chineseCatalogNameRE.ReplaceAllString(text, "")
		if id == "maintenance.drill.no_readable_backup" || id == "dashboard.restore_drill.backup_first" {
			// Literal directory and file names an operator needs to match.
			text = strings.NewReplacer("backups 目錄", "目錄", "clawctl-*.sqlite 檔", "檔", "clawctl-*.sqlite 備份", "備份").Replace(text)
		}
		kept := map[string]bool{}
		for _, word := range chineseCatalogWordRE.FindAllString(text, -1) {
			if chineseCatalogEnglishWords[word] || strings.ContainsAny(word, "0123456789_./") || word == strings.ToUpper(word) || kept[word] {
				continue
			}
			kept[word] = true
			t.Errorf("Traditional Chinese message %q keeps the English word %q: %q", id, word, messages[id].zhHant)
		}
	}
}

// TestANameEndingInHanSitsAgainstTheNextHanCharacter checks nameText: in
// zh-Hant the space a template puts after a name drops when the name ends in
// a Han character and a Han character follows. A name ending in a Latin
// letter, English, and operator text keep their spaces.
func TestANameEndingInHanSitsAgainstTheNextHanCharacter(t *testing.T) {
	node := nameText{localized("packages.title.node_runtime")}
	for _, test := range []struct {
		locale navigationLocale
		args   []any
		want   string
	}{
		{navigationLocaleTraditionalChinese, []any{verbatimText("OpenClaw"), node, node},
			"這台的 OpenClaw 需要 Node 執行環境，所以 Node 執行環境會留著。"},
		{navigationLocaleTraditionalChinese, []any{node, verbatimText("工作 站"), verbatimText("工作 站")},
			"這台的 Node 執行環境需要 工作 站，所以 工作 站 會留著。"},
		{navigationLocaleEnglish, []any{verbatimText("OpenClaw"), node, node},
			"OpenClaw on this device needs Node runtime, so Node runtime stays."},
	} {
		got, err := test.locale.text("packages.removal.refusal.needed_by", test.args...)
		if err != nil {
			t.Fatal(err)
		}
		if got != test.want || strings.ContainsRune(got, nameEnd) {
			t.Errorf("%s: got %q, want %q", test.locale, got, test.want)
		}
	}
}
