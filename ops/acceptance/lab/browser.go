//go:build linux

package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/processenv"
)

func (l *lab) startBrowser() {
	must(os.MkdirAll("out/screens", 0700))
	in, w, err := os.Pipe()
	must(err)
	out, r, err := os.Pipe()
	must(err)
	cmd := processenv.CommandContext(context.Background(), "chromium",
		"--headless", "--no-sandbox", "--disable-gpu", "--no-first-run",
		"--remote-debugging-pipe", "--user-data-dir=/acceptance/browser",
		"--disable-background-networking", "--disable-component-update",
		"--disable-dev-shm-usage", "--no-proxy-server",
		"--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE hub.example.test",
		"--lang=en-US", "about:blank")
	cmd.ExtraFiles = []*os.File{in, r}
	must(cmd.Start())
	in.Close()
	r.Close()
	b := &browser{to: w, messages: make(chan message, 64)}
	l.browser = b
	stopped := make(chan struct{})
	l.shutdown = append(l.shutdown, func() {
		close(stopped)
		w.Close()
		out.Close()
		cmd.Process.Kill()
		cmd.Wait()
	})
	go func() {
		defer close(b.messages)
		reader := bufio.NewReader(out)
		for {
			var m message
			if readFrame(reader, &m) != nil {
				return
			}
			select {
			case b.messages <- m:
			case <-stopped:
				return
			}
		}
	}()
	var version struct{ Product string }
	b.call("Browser.getVersion", nil, &version)
	l.fact("CDP %s", version.Product)
	var target struct{ TargetID string }
	b.call("Target.createTarget", object{"url": "about:blank"}, &target)
	var attached struct{ SessionID string }
	b.call("Target.attachToTarget", object{"targetId": target.TargetID, "flatten": true}, &attached)
	require(attached.SessionID != "", "missing Chromium session")
	b.session = attached.SessionID
	b.call("Page.enable", nil, nil)
	b.call("Network.enable", nil, nil)
	var tree struct {
		FrameTree struct{ Frame struct{ ID string } }
	}
	b.call("Page.getFrameTree", nil, &tree)
	b.frame = tree.FrameTree.Frame.ID
	require(b.frame != "", "missing main frame")
}

// Commands are sequential. A document response and even its load event may
// arrive before the reply to the click that initiated the navigation.
func (b *browser) receive(timer *time.Timer, what string) message {
	select {
	case <-timer.C:
		require(false, "CDP timeout %s last document HTTP %d", what, b.status)
	case m, ok := <-b.messages:
		require(ok, "Chromium pipe closed waiting for %s", what)
		if m.SessionID == b.session {
			switch m.Method {
			case "Network.responseReceived":
				var p struct {
					Type, FrameID string
					Response      struct{ Status int }
				}
				must(json.Unmarshal(m.Params, &p))
				if p.Type == "Document" && p.FrameID == b.frame {
					b.status = p.Response.Status
				}
			case "Page.loadEventFired":
				if b.status != 0 {
					b.loaded = true
				}
			}
		}
		return m
	}
	return message{}
}

func (b *browser) call(method string, params object, result any) {
	b.id++
	req := object{"id": b.id, "method": method}
	if params != nil {
		req["params"] = params
	}
	if b.session != "" {
		req["sessionId"] = b.session
	}
	must(writeFrame(b.to, req))
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		m := b.receive(timer, method)
		if m.ID != b.id {
			continue
		}
		require(len(m.Error) == 0, "CDP %s failed", method)
		if result != nil {
			must(json.Unmarshal(m.Result, result))
		}
		return
	}
}

func (b *browser) eval(expr string, value any) {
	var res struct {
		ExceptionDetails json.RawMessage
		Result           struct{ Value json.RawMessage }
	}
	b.call("Runtime.evaluate", object{"expression": expr, "returnByValue": true, "allowUnsafeEvalBlockedByCSP": false}, &res)
	require(len(res.ExceptionDetails) == 0, "page expression failed")
	must(json.Unmarshal(res.Result.Value, value))
}

func (b *browser) text(expr string) string {
	var s string
	b.eval(expr, &s)
	return s
}

// load runs action and checks the page it opens. With stepUp, the identity
// confirmation page (403) is also expected; submit continues it.
func (l *lab) load(name string, stepUp bool, action func()) {
	b := l.browser
	b.status, b.loaded = 0, false
	action()
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for !b.loaded {
		b.receive(timer, "Page.loadEventFired "+name)
	}
	l.fact("loaded %s %s HTTP %d", name, b.text("location.pathname"), b.status)
	confirm := stepUp && b.status == 403 && b.text(`document.querySelector('h1')?.innerText||''`) == "Confirm your identity"
	l.check(b.status == 200 || confirm, "%s document HTTP %d want 200", name, b.status)
	b.screen++
	for _, width := range []int{390, 768, 1440} {
		b.call("Emulation.setDeviceMetricsOverride", object{"width": width, "height": 900, "deviceScaleFactor": 1, "mobile": false}, nil)
		var v struct{ H1, Styles, Width, Inner, BadTables, Height int }
		b.eval(`({h1:document.querySelectorAll('h1').length, styles:document.querySelectorAll('[style]').length,
   width:document.documentElement.scrollWidth, inner:innerWidth, height:document.documentElement.scrollHeight,
   badTables:[...document.querySelectorAll('.table-scroll')].filter(t =>
    t.getAttribute('role')!=='region' || !(t.getAttribute('aria-label')||'').trim() || t.getAttribute('tabindex')!=='0').length})`, &v)
		l.check(v.H1 == 1 && v.Styles == 0 && v.Inner == width && v.Width <= v.Inner && v.BadTables == 0,
			"%s at %d h1=%d styles=%d scrollWidth=%d innerWidth=%d invalid tables=%d", name, width, v.H1, v.Styles, v.Width, v.Inner, v.BadTables)
		var shot struct{ Data string }
		b.call("Page.captureScreenshot", object{"format": "png", "captureBeyondViewport": true, "clip": object{"x": 0, "y": 0, "width": v.Width, "height": v.Height, "scale": 1}}, &shot)
		png, err := base64.StdEncoding.DecodeString(shot.Data)
		must(err)
		require(len(png) > 0, "empty screenshot")
		must(os.WriteFile(fmt.Sprintf("out/screens/%03d-%s-%d.png", b.screen, name, width), png, 0600))
	}
	l.fact("%s checked at 390, 768 and 1440", name)
}

func (l *lab) at(path string) {
	got := l.browser.text("location.pathname")
	require(got == path, "browser at %s want %s", got, path)
}

func (l *lab) visit(path, name string) {
	l.load(name, false, func() {
		var nav struct{ ErrorText string }
		l.browser.call("Page.navigate", object{"url": l.base + path}, &nav)
		require(nav.ErrorText == "", "navigate %s: %s", name, nav.ErrorText)
	})
	l.at(strings.Split(path, "?")[0])
}

func (l *lab) submit(path string, fields object, label, name string) {
	l.clickForm(path, fields, label, name, true)
	if l.browser.text(`document.querySelector('h1')?.innerText||''`) == "Confirm your identity" {
		l.fact("browser MFA step-up")
		l.clickForm(path, object{"password": l.password, "code": l.otp()}, "", name+"-confirmed", false)
	}
}

func (l *lab) clickForm(path string, fields object, label, name string, stepUp bool) {
	opts := string(encode(object{"path": path, "fields": fields, "label": label}))
	l.load(name, stepUp, func() {
		result := l.browser.text(`(({path,fields,label})=>{
   const f=[...document.forms].find(f=>new URL(f.action).pathname===path);
   if(!f) return "missing form";
   for (const [k,v] of Object.entries(fields||{})){
    const field=f.elements.namedItem(k);
    if(!field) return "missing field "+k;
    if(field.type==='checkbox') field.checked=v; else field.value=v;
   }
   const button=[...f.querySelectorAll('button')].find(b=>b.type==='submit' && (!label||b.innerText.trim()===label));
   if(!button||!f.checkValidity()) return "invalid form or missing button";
   button.click(); return "clicked"
  })(` + opts + `)`)
		require(result == "clicked", "submit %s %s: %s", path, label, result)
	})
}
