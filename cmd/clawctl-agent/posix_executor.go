package main

import (
	"context"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

type unsupportedPlatformExecutor struct {
	kind string
	goos string
}

func (e unsupportedPlatformExecutor) Run(_ context.Context, _ model.JobResponse) ([]model.JobVerificationRequest, error) {
	return nil, fmt.Errorf("%w: %s job cannot run on %s", errUnsupported, e.kind, e.goos)
}

func executorsForGOOS(goos, hubURL, token string, now func() time.Time) (openclaw, nodeRuntime, hermes, claude, codex, grok, batServer, antigravity executor) {
	if now == nil {
		now = time.Now
	}
	openclaw = posixExecutorOrUnsupported(agentadapter.ExecutorKindOpenClaw, goos, func() executor {
		if goos == "darwin" {
			// A Mac runs OpenClaw as AI-Intune's own LaunchAgent. The Agent
			// says so with openclaw_launchd_v1 in its check-in, and the Hub
			// sends a Mac the job only when it does.
			e := defaultOpenClawLaunchdExecutor(hubURL, token)
			e.deps.now = now
			return e
		}
		if goos == "windows" {
			// Windows runs OpenClaw in the task \clawctl\openclaw-gateway
			// that the Agent installer registers. The Agent says so with
			// openclaw_scheduled_task_v1, and the Hub sends the job only
			// when the device's OpenClaw measurement also finds that task.
			e := defaultOpenClawTaskExecutor(hubURL, token)
			e.deps.now = now
			return e
		}
		e := defaultOpenClawExecutor(hubURL, token)
		e.deps.now = now
		return e
	})
	nodeRuntime = posixExecutorOrUnsupported(agentadapter.ExecutorKindNodeRuntime, goos, func() executor {
		e := defaultNodeRuntimeExecutor(hubURL, token)
		e.deps.now = now
		return e
	})
	hermes = posixExecutorOrUnsupported(agentadapter.ExecutorKindHermes, goos, func() executor {
		e := defaultHermesExecutor(hubURL, token)
		e.deps.now = now
		return e
	})
	claude = posixExecutorOrUnsupported(agentadapter.ExecutorKindClaudeCode, goos, func() executor {
		e := defaultClaudeCodeExecutor(hubURL, token)
		e.deps.now = now
		return e
	})
	codex = posixExecutorOrUnsupported(agentadapter.ExecutorKindCodex, goos, func() executor {
		e := defaultCodexExecutor(hubURL, token)
		e.deps.now = now
		return e
	})
	grok = posixExecutorOrUnsupported(agentadapter.ExecutorKindGrok, goos, func() executor {
		e := defaultGrokExecutor(hubURL, token)
		e.deps.now = now
		return e
	})
	batServer = posixExecutorOrUnsupported(agentadapter.ExecutorKindBATServer, goos, func() executor {
		e := defaultBATServerExecutor(hubURL, token)
		e.deps.now = now
		return e
	})
	antigravity = posixExecutorOrUnsupported(agentadapter.ExecutorKindAntigravity, goos, func() executor {
		e := defaultAntigravityExecutor(hubURL, token)
		e.deps.now = now
		return e
	})
	return
}

func posixExecutorOrUnsupported(kind, goos string, construct func() executor) executor {
	if agentadapter.ExecutorAvailableOnGOOS(kind, goos) {
		return construct()
	}
	return unsupportedPlatformExecutor{kind: kind, goos: goos}
}
