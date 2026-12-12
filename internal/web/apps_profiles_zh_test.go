package web

import (
	"html"
	"strings"
	"testing"
)

// The Traditional Chinese Profiles and Assignments pages name those views in
// Chinese, in visible text and in the labels a screen reader speaks.
func TestAppsProfilesAndAssignmentsNameTheirViewsInChinese(t *testing.T) {
	s, _ := newServer(t)
	for _, path := range []string{"/apps?view=profiles", "/apps?view=assignments"} {
		body := adminGetInLanguage(t, s, path, "zh-Hant").Body.String()
		text := visibleText(body)
		for _, attribute := range spokenAttributeRE.FindAllStringSubmatch(body, -1) {
			text += "\n" + html.UnescapeString(attribute[1])
		}
		for _, english := range []string{"Assignments", "Profiles", "machine_profiles", "revision"} {
			if strings.Contains(text, english) {
				t.Errorf("Traditional Chinese %s shows %q", path, english)
			}
		}
		if path == "/apps?view=profiles" && !strings.Contains(text, "再到「指派」頁指派給機器") {
			t.Errorf("Traditional Chinese %s does not point to the Assignments view in Chinese:\n%s", path, text)
		}
		english := adminGetInLanguage(t, s, path, "en").Body.String()
		assertOneLanguage(t, path, english, "en")
		if path == "/apps?view=profiles" && !strings.Contains(visibleText(english), "assign it to devices in Assignments") {
			t.Errorf("English %s lost its pointer to Assignments", path)
		}
	}
}
