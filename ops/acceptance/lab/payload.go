package main

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	sessionID = "12345678-1234-4234-8234-123456789abc"
	nightly   = "lab-nightly"
)

func otlp(at time.Time) []byte {
	attr := func(k, v string) object { return object{"key": k, "value": object{"stringValue": v}} }
	point := object{"timeUnixNano": strconv.FormatInt(at.UnixNano(), 10), "asInt": "100",
		"attributes": []object{attr("type", "input"), attr("model", "claude-sonnet-5"), attr("session.id", sessionID)}}
	metric := object{"name": "claude_code.token.usage", "sum": object{"aggregationTemporality": 1, "dataPoints": []object{point}}}
	return encode(object{"resourceMetrics": []object{{
		"resource":     object{"attributes": []object{attr("service.name", "claude-code")}},
		"scopeMetrics": []object{{"metrics": []object{metric}}},
	}}})
}

// Match the first line of each complete notify.sh record. A concurrent
// append may still be writing the body or its link.
func notifications(data string, pattern *regexp.Regexp) []string {
	var matches []string
	for {
		body, rest, ok := strings.Cut(data, "\n---\n")
		if !ok {
			return matches
		}
		line, _, _ := strings.Cut(body, "\n")
		if pattern.MatchString(line) {
			matches = append(matches, line)
		}
		data = rest
	}
}

var (
	rateRaise     = regexp.MustCompile(` used [1-9][0-9]* AI tokens in the last 15 minutes\. Rate threshold: 1000\.$`)
	rateRecovery  = regexp.MustCompile(` AI token rate stayed below 80% of 1000 for 30 minutes\.$`)
	stallRaise    = regexp.MustCompile(` OpenClaw job [^ ]+: the last 3 runs used tokens and the last 3 failed, with no successful run in 6 hours\.$`)
	stallRecovery = regexp.MustCompile(` OpenClaw job [^ ]+ succeeded again\.$`)
	sessionRef    = regexp.MustCompile(`"hmac:[0-9a-f]{32}"`)
)

func jobRef(machine, job string) string {
	digest := sha256.Sum256([]byte(machine + "\x00" + job))
	return fmt.Sprintf("job-%x", digest[:4])
}
