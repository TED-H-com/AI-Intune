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

// TestDevicePageRendersInTheRequestLanguage walks one device page per
// lifecycle stage in each locale. The whole page declares the request
// language and shows nothing from the other one, apart from the panels it
// shares with English-only pages.
func TestDevicePageRendersInTheRequestLanguage(t *testing.T) {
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
		{"online device", onlineID, []string{"machine.checkin.heading", "machine.identity.heading", "machine.actions.heading", "machine.lifecycle.heading",
			"machine.occupancy.heading", "machine.credentials.heading", "machine.tools.heading", "machine.expectations.heading", "machine.systemd.heading",
			"readiness.heading", "readiness.item.checkin", "readiness.form.save"}},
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
					if got != test.tag {
						t.Errorf("%s declares %s %q, want %q", device.name, label, got, test.tag)
					}
				}
				shared := []*regexp.Regexp(nil)
				if test.tag == "zh-Hant" {
					shared = devicePageEnglishPanels
				}
				assertOneLanguage(t, device.name, withoutElements(body, shared...), test.tag)
				text := html.UnescapeString(body)
				for _, id := range device.ids {
					if want := mustText(t, locale, id); !strings.Contains(text, want) {
						t.Errorf("%s is missing the %s text %q", device.name, test.tag, want)
					}
				}
			}
		})
	}
}

// devicePageEnglishPanels open the panels that the device page shares with
// English-only pages: disks, loops and disk growth.
var devicePageEnglishPanels = []*regexp.Regexp{
	regexp.MustCompile(`<div class="panel section-anchor" id="disks">`),
	regexp.MustCompile(`<div class="panel" id="loops">`),
	regexp.MustCompile(`<div class="panel"><h2>Disk growth</h2>`),
}

// withoutElements returns body without each element whose start tag matches
// one of opens, up to its matching end tag.
func withoutElements(body string, opens ...*regexp.Regexp) string {
	for _, open := range opens {
		for {
			start := open.FindStringIndex(body)
			if start == nil {
				break
			}
			name := regexp.MustCompile(`^<([a-z]+)`).FindStringSubmatch(body[start[0]:])[1]
			tag := regexp.MustCompile(`<(/?)` + name + `\b[^>]*>`)
			rest, depth, end := body[start[1]:], 1, len(body)
			for _, match := range tag.FindAllStringSubmatchIndex(rest, -1) {
				if rest[match[2]:match[3]] == "/" {
					depth--
				} else {
					depth++
				}
				if depth == 0 {
					end = start[1] + match[1]
					break
				}
			}
			body = body[:start[0]] + body[end:]
		}
	}
	return body
}

// TestEveryDeviceActionHasEnglishWords keeps the action table from rendering
// an empty English label when the operator package adds an action or a
// reason an action is blocked, and keeps the catalog's English equal to the
// operator's words, which the CLI and the API show.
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
		assertOperatorSentence(t, string(kind)+" label", localized(ids.label), operator.MachineActionLabel(kind))
		assertOperatorSentence(t, string(kind)+" effect", localized(ids.effect), operator.MachineActionEffect(kind))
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
		next := operator.MachineActionBlockerNextStep(blocker)
		switch {
		case ids.nextStep == "" && next != "":
			t.Errorf("blocker %q has the operator next step %q but no catalog wording", blocker, next)
		case ids.nextStep != "":
			assertOperatorSentence(t, string(blocker)+" next step", localized(ids.nextStep), next)
		}
	}
}

// TestDeviceOperatingSystemOmitsMissingParts keeps the identity table from
// ending the operating system with a separator when no version was reported.
func TestDeviceOperatingSystemOmitsMissingParts(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	cell := regexp.MustCompile(`<th>Operating system</th><td class="mono">([^<]*)</td>`)
	for _, test := range []struct{ name, kernel, want string }{
		{"no-version", "", "linux amd64"},
		{"with-version", "6.8.0-49-generic", "linux amd64 · 6.8.0-49-generic"},
	} {
		id := enroll(t, st, test.name, now.Add(-time.Hour))
		b := batch(now.Add(-time.Minute))
		b.Identity.Kernel = test.kernel
		if err := st.RecordObservation(id, b, now.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
		body := getInLanguage(t, s, "/machines/"+id, "en")
		if got := strings.TrimSpace(html.UnescapeString(submatch(cell, body))); got != test.want {
			t.Errorf("kernel %q: operating system reads %q, want %q", test.kernel, got, test.want)
		}
	}
}
