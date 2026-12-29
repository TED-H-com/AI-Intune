package aipolicy

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestHelperInbox(t *testing.T) {
	for _, tc := range []struct {
		os, path string
		home     []string
	}{
		{"linux", "/home/a/.config/clawctl/ai-policy", []string{"home", "a"}},
		{"linux", "/a/.config/clawctl/ai-policy", []string{"a"}},
		{"linux", "/.config/clawctl/ai-policy", nil},
		{"linux", "/home/a/.config/clawctl/ai-policy/", nil},
		{"linux", "home/a/.config/clawctl/ai-policy", nil},
		{"linux", "/home//a/.config/clawctl/ai-policy", nil},
		{"linux", "/home/../.config/clawctl/ai-policy", nil},
		{"linux", "/home/./.config/clawctl/ai-policy", nil},
		{"linux", "/home/a\x00/.config/clawctl/ai-policy", nil},
		{"linux", "/Library/Application Support/clawctl-policy-inbox", nil},
		{"darwin", "/Library/Application Support/clawctl-policy-inbox", []string{"Library", "Application Support", "clawctl-policy-inbox"}},
		{"darwin", "/home/a/.config/clawctl/ai-policy", nil},
		{"darwin", "/Library/Application Support/clawctl-policy-inbox/other", nil},
		{"windows", "/ProgramData/clawctl-policy-inbox", []string{"ProgramData", "clawctl-policy-inbox"}},
		{"windows", "/Library/Application Support/clawctl-policy-inbox", nil},
		{"plan9", "/home/a/.config/clawctl/ai-policy", nil},
	} {
		parts, home, ok := HelperInbox(tc.os, tc.path)
		if ok != (tc.home != nil) || !slices.Equal(home, tc.home) {
			t.Fatalf("%s %q: home %q ok %v, want %q", tc.os, tc.path, home, ok, tc.home)
		}
		if ok && "/"+strings.Join(parts, "/") != tc.path {
			t.Fatalf("%s %q: parts %q", tc.os, tc.path, parts)
		}
	}
}

func TestParseHelperConfig(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	valid := HelperConfig{
		Schema: HelperConfigSchema, MachineID: "m1", KeyID: KeyID(pub), PublicKey: FormatPublicKey(pub),
		AgentUser: "agent", Inbox: "/home/agent/.config/clawctl/ai-policy", Enabled: true,
	}
	encode := func(c HelperConfig) []byte {
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cfg, key, ok := ParseHelperConfig("linux", append(encode(valid), '\n'))
	if !ok || cfg != valid || !key.Equal(pub) {
		t.Fatalf("valid config: %+v %v", cfg, ok)
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	edits := map[string]func(*HelperConfig){
		"schema":       func(c *HelperConfig) { c.Schema = "ai-policy-helper/v2" },
		"machine":      func(c *HelperConfig) { c.MachineID = "-bad" },
		"machine size": func(c *HelperConfig) { c.MachineID = strings.Repeat("a", 65) },
		"machine char": func(c *HelperConfig) { c.MachineID = "a:b" },
		"pub":          func(c *HelperConfig) { c.PublicKey = "bad" },
		"key":          func(c *HelperConfig) { c.KeyID = KeyID(other) },
		"user empty":   func(c *HelperConfig) { c.AgentUser = "" },
		"user size":    func(c *HelperConfig) { c.AgentUser = strings.Repeat("u", 257) },
		"user control": func(c *HelperConfig) { c.AgentUser = "u\n" },
		"user ascii":   func(c *HelperConfig) { c.AgentUser = "ué" },
		"inbox":        func(c *HelperConfig) { c.Inbox += "x" },
		"inbox os":     func(c *HelperConfig) { c.Inbox = "/Library/Application Support/clawctl-policy-inbox" },
	}
	for name, edit := range edits {
		c := valid
		edit(&c)
		if _, _, ok := ParseHelperConfig("linux", encode(c)); ok {
			t.Fatalf("%s: accepted", name)
		}
	}
	b := encode(valid)
	for name, data := range map[string][]byte{
		"large":     append(b, bytes.Repeat([]byte(" "), MaxHelperConfigBytes+1-len(b))...),
		"extra":     append([]byte(`{"extra":1,`), b[1:]...),
		"duplicate": append([]byte(`{"enabled":true,`), b[1:]...),
		"trailing":  append(append([]byte{}, b...), []byte(" {}")...),
		"empty":     nil,
	} {
		if _, _, ok := ParseHelperConfig("linux", data); ok {
			t.Fatalf("%s: accepted", name)
		}
	}
	if _, _, ok := ParseHelperConfig("linux", append(b, bytes.Repeat([]byte(" "), MaxHelperConfigBytes-len(b))...)); !ok {
		t.Fatal("a config at the size limit is refused")
	}
	mac := valid
	mac.Inbox = "/Library/Application Support/clawctl-policy-inbox"
	if _, _, ok := ParseHelperConfig("darwin", encode(mac)); !ok {
		t.Fatal("macOS config refused")
	}
	if _, _, ok := ParseHelperConfig("darwin", encode(valid)); ok {
		t.Fatal("a Linux inbox is accepted on macOS")
	}
	win := valid
	win.Inbox = "/ProgramData/clawctl-policy-inbox"
	win.AgentUser = "S-1-5-21-1004336348-1177238915-682003330-1001"
	if got, _, ok := ParseHelperConfig("windows", encode(win)); !ok || got != win {
		t.Fatal("Windows config with a user SID refused")
	}
	for _, user := range []string{
		"agent", "S-1-5", "s-1-5-18", "S-1-5-18-",
		"S-1-5" + strings.Repeat("-1", 16), "S-1-5" + strings.Repeat("-1", 17),
		"S-1-12345678901234-1", "S-1-5-12345678901",
	} {
		win.AgentUser = user
		if _, _, ok := ParseHelperConfig("windows", encode(win)); ok {
			t.Fatalf("Windows config accepted agent_user %q", user)
		}
	}
}
