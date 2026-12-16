package model

import "testing"

const hermesIndex = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestParseHermesEnvironmentReadsOnlyWhatTheJobWrites(t *testing.T) {
	image, release, err := ParseHermesEnvironment("HERMES_IMAGE=docker.io/nousresearch/hermes-agent:v2026.5.16\n" +
		"HERMES_IMAGE_INDEX=" + hermesIndex + "\n")
	if err != nil || image != "docker.io/nousresearch/hermes-agent:v2026.5.16" || release != "2026.5.16" {
		t.Fatalf("ParseHermesEnvironment = %q, %q, %v", image, release, err)
	}
	for name, body := range map[string]string{
		"empty":               "",
		"no trailing newline": "HERMES_IMAGE=docker.io/nousresearch/hermes-agent:v1.2.3\nHERMES_IMAGE_INDEX=" + hermesIndex,
		"extra line":          "HERMES_IMAGE=docker.io/nousresearch/hermes-agent:v1.2.3\nHERMES_IMAGE_INDEX=" + hermesIndex + "\nX=1\n",
		"other image":         "HERMES_IMAGE=docker.io/library/busybox:v1.2.3\nHERMES_IMAGE_INDEX=" + hermesIndex + "\n",
		"latest tag":          "HERMES_IMAGE=docker.io/nousresearch/hermes-agent:latest\nHERMES_IMAGE_INDEX=" + hermesIndex + "\n",
		"leading zero":        "HERMES_IMAGE=docker.io/nousresearch/hermes-agent:v1.02.3\nHERMES_IMAGE_INDEX=" + hermesIndex + "\n",
		"option smuggled":     "HERMES_IMAGE=docker.io/nousresearch/hermes-agent:v1.2.3 --all\nHERMES_IMAGE_INDEX=" + hermesIndex + "\n",
		"uppercase index":     "HERMES_IMAGE=docker.io/nousresearch/hermes-agent:v1.2.3\nHERMES_IMAGE_INDEX=sha256:0123456789ABCDEF0123456789abcdef0123456789abcdef0123456789abcdef\n",
		"lines swapped":       "HERMES_IMAGE_INDEX=" + hermesIndex + "\nHERMES_IMAGE=docker.io/nousresearch/hermes-agent:v1.2.3\n",
	} {
		if image, release, err := ParseHermesEnvironment(body); err == nil {
			t.Errorf("%s: ParseHermesEnvironment = %q, %q; want an error", name, image, release)
		}
	}
}
