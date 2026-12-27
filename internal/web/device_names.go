package web

import (
	"fmt"
	"strings"
)

// deviceNames records the first registration seen for a name, or an empty
// ID once the page lists another registration with that name.
type deviceNames map[string]string

func (names deviceNames) add(name, id string) {
	if prior, ok := names[name]; ok && prior != id {
		names[name] = ""
	} else {
		names[name] = id
	}
}

func (names deviceNames) Device(name, id string) attentionDevice {
	device := attentionDevice{Name: name}
	if first, ok := names[name]; ok && first == "" {
		device.ShortID = fmt.Sprintf("%.8s", id)
	}
	return device
}

func (p *page) collectDashboardNames() {
	names := p.DeviceNames
	if p.MachineIndex {
		for _, row := range p.MachineList.Result.Items {
			names.add(row.DisplayName, row.MachineID)
		}
	} else {
		for _, row := range p.MachineTable.Rows {
			names.add(row.DisplayName, row.MachineID)
		}
		for _, row := range p.Tailnet.RetiredButOnline {
			names.add(row.DisplayName, row.MachineID)
		}
	}
	for _, row := range p.Overview.Findings {
		names.add(row.DisplayName, row.MachineID)
	}
	for _, row := range p.DoubleAgents {
		names.add(row.DisplayName, row.MachineID)
	}
	for _, row := range p.DeadSignals {
		names.add(row.DisplayName, row.MachineID)
	}
	names.addSoftwareMatrix(p.Tools)
}

func (names deviceNames) addSoftwareMatrix(matrix softwareMatrix) {
	for _, row := range matrix.Columns {
		names.add(row.DisplayName, row.MachineID)
	}
}

// A dashboard sentence may mention a device before another section lists
// its namesake. Resolve the suffix only when the whole page is ready.
type dashboardMention struct {
	names    deviceNames
	name, id string
	// href links the device name; empty leaves it as text.
	href string
}

func (names deviceNames) mention(name, id string) dashboardMention {
	if names != nil {
		names.add(name, id)
	}
	return dashboardMention{names: names, name: name, id: id}
}

// link is a mention whose device name links to href.
func (names deviceNames) link(name, id, href string) dashboardMention {
	mention := names.mention(name, id)
	mention.href = href
	return mention
}

// Keep IDs separate through translation so the template can style them
// and escape all text normally. The separator cannot occur in UTF-8 text.
const dashboardIDSeparator = "\xff"

// A linked mention travels as href, name and short ID between four of these.
const dashboardLinkSeparator = "\xfe"

func (m dashboardMention) render(navigationLocale) (string, error) {
	d := m.names.Device(m.name, m.id)
	if m.href != "" {
		return dashboardLinkSeparator + m.href + dashboardLinkSeparator +
			strings.ToValidUTF8(d.Name, "\uFFFD") + dashboardLinkSeparator +
			d.ShortID + dashboardLinkSeparator, nil
	}
	if d.ShortID == "" {
		return d.Name, nil
	}
	return d.Name + dashboardIDSeparator + d.ShortID + dashboardIDSeparator, nil
}

func (v navigationLocaleView) DashboardParts(line localizedText) ([]attentionDevice, error) {
	text, err := v.Text(line)
	if err != nil {
		return nil, err
	}
	var parts []attentionDevice
	segments := strings.Split(text, dashboardLinkSeparator)
	for i := 0; i < len(segments); i += 4 {
		parts = appendDashboardText(parts, segments[i])
		if i+3 < len(segments) {
			parts = append(parts, attentionDevice{
				Href: segments[i+1], Name: segments[i+2], ShortID: segments[i+3],
			})
		}
	}
	return parts, nil
}

func appendDashboardText(parts []attentionDevice, text string) []attentionDevice {
	for {
		prefix, rest, found := strings.Cut(text, dashboardIDSeparator)
		id, tail, _ := strings.Cut(rest, dashboardIDSeparator)
		parts = append(parts, attentionDevice{Name: prefix, ShortID: id})
		if !found {
			return parts
		}
		text = tail
	}
}
