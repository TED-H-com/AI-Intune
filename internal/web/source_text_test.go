package web

import (
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// A BAT reason reads in English on English pages and in Chinese on
// Traditional Chinese pages: the Hub's English sentence on one, the specific
// catalog reason on the other. A reason stored in Chinese still shows as
// written on Chinese pages.
func TestConnectWhyReadsInThePageLanguage(t *testing.T) {
	running := func(port int, addresses ...string) operator.MachineConnectBATObservation {
		value := &operator.MachineConnectBAT{Running: true, Port: port}
		for _, a := range addresses {
			value.ListenAddrs.Items = append(value.ListenAddrs.Items, operator.EvidenceText{Text: a})
		}
		return operator.MachineConnectBATObservation{Observed: true, Decoded: true, Value: value}
	}
	loopback := model.ConnectWhyNotListening(0)
	if _, why := model.ConnectURL(model.BAT{Running: true, Port: 8443, Bind: "localhost", ListenAddrs: []string{"127.0.0.1"}}, ""); why != "" {
		loopback = why
	}
	for _, tt := range []struct {
		name   string
		result operator.MachineConnectResult
		en, zh string
	}{
		{"no tailscale address",
			operator.MachineConnectResult{Why: operator.EvidenceText{Text: model.ConnectWhyNoTailscale}, BAT: running(8443, "0.0.0.0")},
			"this device's Tailscale address is unknown", "不知道這台的 Tailscale 位址"},
		{"nothing listening",
			operator.MachineConnectResult{Why: operator.EvidenceText{Text: model.ConnectWhyNotListening(8443)}, BAT: running(8443)},
			"nothing is listening on port 8443 in the kernel socket table", "核心的 socket 表上沒有東西在聽 8443"},
		{"loopback only",
			operator.MachineConnectResult{Why: operator.EvidenceText{Text: loopback}, BAT: running(8443, "127.0.0.1")},
			loopback, "bat-server 只綁在 loopback 位址，從別台機器連不進來；要先改成對外綁定或者走 SSH port forward"},
		{"reason stored in Chinese",
			operator.MachineConnectResult{Why: operator.EvidenceText{Text: "不知道這台的 Tailscale 位址"}, BAT: running(8443, "0.0.0.0")},
			"This device has no address to connect to.", "不知道這台的 Tailscale 位址"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			text := connectWhyText(tt.result)
			if got, err := text.render(navigationLocaleEnglish); err != nil || got != tt.en {
				t.Errorf("English = %q, %v; want %q", got, err, tt.en)
			}
			if got, err := text.render(navigationLocaleTraditionalChinese); err != nil || got != tt.zh {
				t.Errorf("Traditional Chinese = %q, %v; want %q", got, err, tt.zh)
			}
		})
	}
}
