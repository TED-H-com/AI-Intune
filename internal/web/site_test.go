package web

import (
	"io/fs"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

const siteDir = "../../site"

func siteIndex(t *testing.T) *html.Node {
	t.Helper()
	f, err := os.Open(siteDir + "/index.html")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	doc, err := html.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func siteLinks(t *testing.T, doc *html.Node) []*url.URL {
	t.Helper()
	var links []*url.URL
	for node := range doc.Descendants() {
		for _, attr := range node.Attr {
			if attr.Key != "href" && attr.Key != "src" {
				continue
			}
			u, err := url.Parse(strings.TrimSpace(attr.Val))
			if err != nil {
				t.Errorf("site/index.html: %v", err)
				continue
			}
			switch u.Scheme {
			case "http", "https", "mailto":
				continue
			}
			if strings.HasPrefix(u.Path, "demo/") {
				continue // Built by the Pages workflow.
			}
			links = append(links, u)
		}
	}
	return links
}

func TestSiteLinksResolve(t *testing.T) {
	doc := siteIndex(t)
	ids := map[string]bool{}
	for node := range doc.Descendants() {
		for _, attr := range node.Attr {
			if attr.Key == "id" {
				ids[attr.Val] = true
			}
		}
	}
	site, err := os.OpenRoot(siteDir)
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	for _, u := range siteLinks(t, doc) {
		if (u.Path == "" || path.Clean(u.Path) == "index.html") && u.Fragment != "" && !ids[u.Fragment] {
			t.Errorf("site/index.html: %q has no matching id", u)
		}
		if u.Path == "" && u.Fragment != "" {
			continue
		}
		info, err := site.Stat(u.Path)
		if err != nil || !info.Mode().IsRegular() {
			t.Errorf("site/index.html: %q does not resolve to a file under site/", u)
		}
	}
}

func TestSiteCarriesNoStyleAttributes(t *testing.T) {
	for node := range siteIndex(t).Descendants() {
		for _, attr := range node.Attr {
			if attr.Key == "style" {
				t.Errorf("site/index.html: style attribute on <%s>", node.Data)
			}
		}
	}
}

func TestSiteScreenshotsAreUsed(t *testing.T) {
	used := map[string]bool{}
	for _, u := range siteLinks(t, siteIndex(t)) {
		name := path.Clean(u.Path)
		if strings.HasPrefix(name, "screenshots/") && strings.EqualFold(path.Ext(name), ".png") {
			used[name] = true
		}
	}
	// The READMEs can reference screenshots in Markdown or HTML.
	screenshot := regexp.MustCompile(`(?i)site/(screenshots/[^\s"'<>?#)]+\.png)`)
	for _, name := range []string{"README.md", "README.zh-TW.md"} {
		raw, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range screenshot.FindAllStringSubmatch(string(raw), -1) {
			used[match[1]] = true
		}
	}
	err := fs.WalkDir(os.DirFS(siteDir), "screenshots", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && strings.EqualFold(path.Ext(name), ".png") {
			if !used[name] {
				t.Errorf("site/%s is unreferenced", name)
			}
			delete(used, name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name := range used {
		t.Errorf("site/%s is referenced but missing", name)
	}
}
