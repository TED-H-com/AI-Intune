package web

import (
	"html"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// TestDevicePageRendersItsLocalizedRegionsInTheRequestLanguage walks one
// device page per lifecycle stage in each locale. The page is not in
// localizedTemplates yet, so <main> stays Traditional Chinese, and every
// region it has localized declares the request language and shows nothing
// from the other one.
func TestDevicePageRendersItsLocalizedRegionsInTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	pendingID, _, err := st.CreateEnrollTokenFor("edge-pending", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	onlineID := onlineMachine(t, st, "edge-online")
	retiredID := onlineMachine(t, st, "edge-retired")
	if err := st.RetireMachine(retiredID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	devices := []struct {
		name, id string
		ids      []string
	}{
		{"pending device", pendingID, []string{"machine.actions.heading", "machine.enrollment.pending", "machine.lifecycle.heading"}},
		{"online device", onlineID, []string{"machine.checkin.heading", "machine.identity.heading", "machine.actions.heading", "machine.lifecycle.heading"}},
		{"retired device", retiredID, []string{"machine.retired", "machine.checkin.heading", "machine.identity.heading"}},
	}
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			for _, device := range devices {
				response := getWithLanguage(t, s, "/machines/"+device.id, nil, test.acceptLanguage)
				body := response.Body.String()
				if response.Code != http.StatusOK || !strings.Contains(body, "</html>") {
					t.Fatalf("%s = %d:\n%s", device.name, response.Code, tail(body, 400))
				}
				for label, got := range map[string]string{
					"Content-Language": response.Header().Get("Content-Language"),
					"<html lang>":      submatch(htmlLangRE, body),
					"<main lang>":      submatch(mainLangRE, body),
				} {
					want := test.tag
					if label == "<main lang>" {
						want = "zh-Hant"
					}
					if got != want {
						t.Errorf("%s declares %s %q, want %q", device.name, label, got, want)
					}
				}
				regions := languageRegions(body, test.tag)
				if len(regions) < 3 {
					t.Fatalf("%s has %d regions in %s, want the heading, the check-ins and the actions", device.name, len(regions), test.tag)
				}
				for _, region := range regions {
					assertOneLanguage(t, device.name, region, test.tag)
				}
				text := html.UnescapeString(strings.Join(regions, "\n"))
				for _, id := range device.ids {
					if want := mustText(t, locale, id); !strings.Contains(text, want) {
						t.Errorf("%s is missing the %s text %q", device.name, test.tag, want)
					}
				}
			}
		})
	}
}

// languageRegions returns the markup of each div in body that declares tag,
// up to its matching end tag.
func languageRegions(body, tag string) []string {
	open := regexp.MustCompile(`<div\b[^>]*\blang="` + regexp.QuoteMeta(tag) + `"[^>]*>`)
	div := regexp.MustCompile(`<(/?)div\b[^>]*>`)
	var regions []string
	for _, start := range open.FindAllStringIndex(body, -1) {
		rest, depth, end := body[start[1]:], 1, len(body)
		for _, tag := range div.FindAllStringSubmatchIndex(rest, -1) {
			if rest[tag[2]:tag[3]] == "/" {
				depth--
			} else {
				depth++
			}
			if depth == 0 {
				end = start[1] + tag[1]
				break
			}
		}
		regions = append(regions, body[start[0]:end])
	}
	return regions
}

// TestEveryDeviceActionHasEnglishWords keeps the action table from rendering
// an empty English label when the operator package adds an action or a
// reason an action is blocked.
func TestEveryDeviceActionHasEnglishWords(t *testing.T) {
	for _, kind := range operator.MachineActionKinds() {
		ids, ok := machineActionTextIDs[kind]
		if !ok {
			t.Errorf("action %q has no catalog label", kind)
			continue
		}
		for _, id := range []string{ids.label, ids.effect} {
			if _, ok := messages[id]; !ok {
				t.Errorf("action %q names %q, which is not in the catalog", kind, id)
			}
		}
	}
	source, err := os.ReadFile("../operator/machine_actions.go")
	if err != nil {
		t.Fatal(err)
	}
	blockers := regexp.MustCompile(`\bMachineActionBlocker = "([a-z_]+)"`).FindAllStringSubmatch(string(source), -1)
	if len(blockers) == 0 {
		t.Fatal("found no MachineActionBlocker constants in the operator package")
	}
	for _, match := range blockers {
		blocker := operator.MachineActionBlocker(match[1])
		ids, ok := machineActionBlockerTextIDs[blocker]
		if !ok {
			t.Errorf("blocker %q has no catalog situation", blocker)
			continue
		}
		for _, id := range []string{ids.situation, ids.nextStep} {
			if _, ok := messages[id]; id != "" && !ok {
				t.Errorf("blocker %q names %q, which is not in the catalog", blocker, id)
			}
		}
	}
}
