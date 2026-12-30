<p align="center">
  <img src="site/logo.svg" width="88" alt="AI-Intune logo">
</p>

<h1 align="center">AI-Intune</h1>

<p align="center">
  <strong>確實知道哪些 AI 機器正常運作。</strong><br>
  自行架設的控制平臺，管理執行 AI agent 與 AI coding 工具的 Linux、macOS 與 Windows 機器。
</p>

<p align="center">
  <a href="https://github.com/TED-H-com/AI-Intune/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/TED-H-com/AI-Intune/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/TED-H-com/AI-Intune/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/TED-H-com/AI-Intune"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/TED-H-com/AI-Intune"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-blue"></a>
</p>

<p align="center">
  <a href="https://ted-h-com.github.io/AI-Intune/?lang=zh-TW"><strong>專案網站</strong></a> ·
  <a href="https://ted-h-com.github.io/AI-Intune/demo/index.html?lang=zh-TW"><strong>主控台展示</strong></a> ·
  <a href="docs/README.md">文件索引</a> ·
  <a href="README.md">English</a>
</p>

<p align="center">
  <a href="https://ted-h-com.github.io/AI-Intune/demo/dashboard.zh-Hant.html"><img src="site/screenshots/dashboard.zh-Hant.png" width="880" alt="AI-Intune 儀表板，顯示十二台機器的範例機隊"></a>
</p>

## 為什麼需要 AI-Intune

AI agent 常常安靜地失敗。Process 還活著，登入卻已過期、runtime 換了，或磁碟滿了。AI-Intune 回答的是「什麼證據證明這台機器是對的？」，而不是「指令有沒有跑？」。

Hub 把每一種說法分開記錄：最後一次收到的 check-in、Agent 量到的事實、被指派的內容、每張工作單做了什麼，以及獨立 verifier 看到什麼。一台機器要同時滿足下列條件才算納管：

- Hub 收到了它的 check-in；
- 釘選的版本在機器上通過驗證；
- 這次變更寫進了稽核記錄。

## 你會得到什麼

- **機隊名冊。** 每台已註冊機器的 check-in、作業系統、AI CLI 版本與登入狀態、磁碟與 process，另有每日摘要、Prometheus 指標，以及 Telegram、Discord 或 webhook 通知。
- **待處理事項。** 一份清單列出持續五分鐘以上的健康問題，每一項都附上證據。管理員可以附上理由，確認收到最長七天，或延後處理最長 30 天。
- **註冊。** 一次性的註冊票證，每台 Linux 或 macOS 機器有專屬安裝包，Windows 電腦用一行 PowerShell 指令加入。每台機器有自己的憑證，退役時會撤銷。
- **應用程式目錄。** 在三種作業系統上釘選 Claude Code、Codex、Grok、Antigravity、Node runtime 與 OpenClaw 的精確版本，Linux 另有 Hermes Agent 與 BAT Server。每個 artifact 都以 SHA-256 與大小檢查。
- **部署。** 更新依 Canary 與 Stable 兩個更新環分批推出。Agent 在機器上驗證每個結果，更新失敗就回復。
- **獨立驗證。** 另一台主機上的 verifier 以自己的憑證檢查結果，Stable promotion 會等它的報告。
- **AI 角色。** 發布角色並指派給機器或 channel。Hub 簽署角色，policy helper 在 Linux、macOS 與 Windows 上套用它，同時保留使用者其他的 Claude Code 設定，回執則列出角色在哪些機器上已生效。
- **AI 用量。** 各機器的 Claude Code 與 OpenClaw 詞元用量，超出日預算、15 分鐘速率過高或 OpenClaw 疑似空轉時發出警示。
- **組態與合規性。** 版本化的設定原則。合規性只看 Hub 自己量到的事實；超過寬限期仍不合規的機器，可以停止派發新工作。
- **稽核。** 機隊變更都先預覽、再確認，重試也只套用一次，並與稽核記錄一起寫入。
- **Operator 存取。** 英文與繁體中文的 Web 主控台、`clawctl-hub` CLI、連到 Linux 機器的瀏覽器終端，以及給 AI operator 用的 MCP server 與 CLI `clawctl-operator`。

## 看看畫面

以下每張畫面都是[主控台展示](https://ted-h-com.github.io/AI-Intune/demo/index.html?lang=zh-TW)裡的一頁，由主控台自己的範本以範例機隊產生。

| [單一機器](https://ted-h-com.github.io/AI-Intune/demo/device.zh-Hant.html) | [部署](https://ted-h-com.github.io/AI-Intune/demo/deployment.zh-Hant.html) |
|---|---|
| <img src="site/screenshots/device.zh-Hant.png" width="430" alt="單一機器：check-in、AI CLI 版本與登入、管理模式、工作單與動作"> | <img src="site/screenshots/deployment.zh-Hant.png" width="430" alt="OpenClaw gateway 的 canary 部署，含每個目標的批次、工作單與驗證結果"> |
| [**AI 政策**](https://ted-h-com.github.io/AI-Intune/demo/ai-policy.zh-Hant.html) | [**AI 用量**](https://ted-h-com.github.io/AI-Intune/demo/usage.zh-Hant.html) |
| <img src="site/screenshots/ai-policy.zh-Hant.png" width="430" alt="AI 角色、角色的指派，以及在多少裝置上已生效"> | <img src="site/screenshots/usage.zh-Hant.png" width="430" alt="各機器的 Claude Code 與 OpenClaw 詞元用量、預算與速率"> |

## 運作方式

```mermaid
flowchart LR
  ops["管理者與 AI operator<br>瀏覽器 · clawctl-hub CLI · clawctl-operator"]
  hub["clawctl-hub<br>Web 主控台 · API · SQLite 帳本 · 稽核記錄"]
  linux["clawctl-agent<br>Linux"]
  mac["clawctl-agent<br>macOS"]
  win["clawctl-agent<br>Windows"]
  ops -->|"HTTPS：密碼加 TOTP，或 service token"| hub
  linux -->|"HTTPS，由 Agent 發起"| hub
  mac -->|HTTPS| hub
  win -->|HTTPS| hub
```

1. **架起 Hub。** 一台 Linux 伺服器用 Docker Compose 執行 `clawctl-hub`，前面是 Caddy。Hub 把帳本存在 SQLite，並提供 Web 主控台與 operator API。
2. **註冊機器。** Linux 與 macOS 機器用專屬安裝包安裝 `clawctl-agent`，Windows 電腦用一行 PowerShell 指令加入。Agent 主動以 HTTPS 連出，不開任何對內 port。
3. **指派並驗證。** 釘選 AI CLI 版本、指派 AI 角色、推出更新。Agent 執行具型別的 adapter，而不是 shell 指令，並在機器上驗證每個結果；Hub 記下結果與收到的時間。

每個平面各有自己的憑證。機器憑證不能授權 operator 請求，verifier 也使用另一組憑證。模型 API key 與 CLI 登入留在機器上，Hub 從不代理模型流量。私有部署可以改用 Tailscale 身分取代本機帳號，見 [docs/OPERATOR-AUTH.md](docs/OPERATOR-AUTH.md)。

## 快速開始

想先看看，開啟[主控台展示](https://ted-h-com.github.io/AI-Intune/demo/index.html?lang=zh-TW)。想在一台 Linux 機器上跑 Hub、不需要網域也不需要 Docker，見[在一台機器上試用](docs/AUTOPILOT.md#try-it-on-one-machine)（英文）。

建議的正式部署是 Autopilot：一台 Linux 伺服器上的 Hub，前面是 Caddy，使用本機管理員帳號、強制 TOTP 與公開 HTTPS 網域。你需要一台裝有 Docker Engine 與 Compose plugin 的 Linux 伺服器、一個指向它的 DNS 名稱，並開放 inbound TCP 80 與 443。

```bash
git clone https://github.com/TED-H-com/AI-Intune.git
cd AI-Intune
cp ops/docker/autopilot.env.example ops/docker/autopilot.env
chmod 600 ops/docker/autopilot.env
sed -i "s/^CLAWCTL_PUBLIC_HOST=.*/CLAWCTL_PUBLIC_HOST=hub.example.com/; s/^CLAWCTL_VERSION=.*/CLAWCTL_VERSION=$(git rev-parse --short HEAD)/" ops/docker/autopilot.env
docker compose -p clawctl-autopilot --env-file ops/docker/autopilot.env -f ops/docker/docker-compose.autopilot.yml up -d --build
docker compose -p clawctl-autopilot --env-file ops/docker/autopilot.env -f ops/docker/docker-compose.autopilot.yml logs hub
```

把 `hub.example.com` 換成你的 DNS 名稱。接著：

1. 開啟 `https://hub.example.com/setup`，輸入啟動 Hub 時設定的 `CLAWCTL_SETUP_CODE`。若未設定，請從最近一次啟動的 Hub 日誌取得自動產生的設定碼。
2. 建立管理員帳號，把 TOTP secret 加進驗證器 app，並保存 recovery codes。
3. 開啟 **裝置 > 註冊裝置**，登記一台機器，並從 ticket 頁面下載它專屬的 Linux 或 macOS 安裝包。
4. 在那台機器上，以之後要執行 Agent 的非 root 帳號解開安裝包，執行 `./install-agent.sh`（Mac 上執行 `./install-agent-macos.sh`）。
5. 開啟該機器頁面，確認有新的 check-in。
6. 要安裝預設的 AI CLI，先在 **應用程式 > 套件擷取** 擷取每個套件，再到 **應用程式 > 設定檔** 選 **檢閱 Default AI CLIs**，最後在 **應用程式 > 指派** 把符合該機器作業系統的設定檔指派給它。每個套件的精確版本去哪裡找，見 [Default AI CLIs profile](docs/APP-CATALOG.md#default-ai-clis-profile)（英文）。
7. 開啟機器頁面的 **工作單**。每張工作單的頁面都列出 Agent 驗證了什麼，以及 Hub 收到的時間。

完整步驟、自備 reverse proxy 的 bare Linux 安裝，以及 [Fly.io](docs/DEPLOY-FLY.md#autopilot-on-fly-recommended)、[Oracle Cloud VM](docs/DEPLOY-OCI.md) 與 [GCP](docs/DEPLOY-GCP.md) 的託管做法，見 [docs/AUTOPILOT.md](docs/AUTOPILOT.md)（英文）。Windows 機器請用 [Windows 說明](docs/WINDOWS-AGENT-VALIDATION.md#one-command-join) 的 join 指令；macOS 見 [macOS 說明](docs/MACOS-AGENT-VALIDATION.md)。只在 Tailscale 內可連的私有 Hub，見[開放部署指南](docs/DEPLOY-OSS.md)。

## 平臺與套件

| 元件 | Linux | macOS | Windows |
|---|---|---|---|
| Hub `clawctl-hub` | amd64、arm64 | — | — |
| Agent `clawctl-agent` | amd64、arm64 · 專屬安裝包 | amd64、arm64 · 專屬安裝包 | amd64、arm64 · 一行指令加入 |
| 有 typed 安裝與驗證 adapter 的套件 | Claude Code、Codex、Grok、Antigravity、Node runtime、OpenClaw、Hermes Agent、BAT Server | Claude Code、Codex、Grok、Antigravity、Node runtime、OpenClaw | Claude Code、Codex、Grok、Antigravity、Node runtime、OpenClaw |

Linux 是正式上線的路徑。每個 pull request 的 CI 都會在 GitHub 的 runner 上註冊 macOS 與 Windows Agent，透過真正的工作單安裝與移除套件，並經由 Hub 讀回結果；每一項檢查見 [macOS 說明](docs/MACOS-AGENT-VALIDATION.md)與 [Windows 說明](docs/WINDOWS-AGENT-VALIDATION.md)。Claude Code、Codex 與 Grok 的新版本會以每週的 Dependabot pull request 出現，CI 會在裡面安裝並探測它，見 [Fleet AI CLIs](docs/FLEET-AI-CLIS.md#new-upstream-releases)（英文）。Adapter 細節見 [App Catalog 說明](docs/APP-CATALOG.md)，各工作流程的現況見[功能清單](docs/FEATURE-INVENTORY.md)。

## 下載或自行建置

每個 [GitHub release](https://github.com/TED-H-com/AI-Intune/releases) 都附上預先建置的壓縮檔與簽章過的 `SHA256SUMS`：Linux 版的 Hub 與 `clawctl-operator`，以及 Linux、macOS、Windows 版的 Agent。驗證方式見 [docs/RELEASE.md](docs/RELEASE.md#verifying-downloads)（英文）。

自行建置 binary 需要 Go 1.27.5 與 `make`：

```bash
make build           # build/clawctl-hub、build/clawctl-agent、build/clawctl-operator
make agent-bundles   # Hub 提供下載的 Linux Agent bootstrap bundle
```

## 文件

- [文件索引](docs/README.md) 列出 `docs/` 底下所有文件。
- [Autopilot](docs/AUTOPILOT.md) 說明如何安裝公開 HTTPS Hub 並註冊機器。
- [Operator guide](docs/OPERATOR-GUIDE.md) 涵蓋日常主控台工作流程與對應的 CLI 指令。
- [AI policy](docs/AI-POLICY.md) 說明 AI 角色、policy helper、回執與 AI 用量。
- [Operator MCP and CLI](docs/OPERATOR-AGENT.md) 說明如何讓 AI operator 連上 Hub。
- [App Catalog 與 machine profile](docs/APP-CATALOG.md) 說明套件、profile 與工作單。
- [開放部署指南](docs/DEPLOY-OSS.md) 涵蓋儲存、備份與只走 Tailscale 的 Hub。
- [API surface](docs/API-SURFACE.md) 與[控制面契約](docs/CONTROL-PLANE-CONTRACT.md)是 route 與契約的參考。
- Operator API 的 [OpenAPI 3.1 描述](docs/openapi/operator-v1.json)由測試對照 router；執行中的 Hub 在 `/v1/operator/openapi.json` 提供同一份文件。
- [Changelog](CHANGELOG.md) 依版本記錄變更。

## 安全性

漏洞請依 [SECURITY.md](SECURITY.md) 私下回報。公開 Hub 的安全模型（密碼儲存、鎖定、session 與 MFA）在 [docs/AUTOPILOT.md](docs/AUTOPILOT.md#security-model-and-current-limits)。Secret 處理見 [docs/SECRETS.md](docs/SECRETS.md)，release 簽章見 [docs/RELEASE.md](docs/RELEASE.md)。

## 回報錯誤

用[錯誤回報表單](https://github.com/TED-H-com/AI-Intune/issues/new/choose)開一個 issue。請附上 `clawctl-hub version` 或 `clawctl-agent version` 的輸出、重現步驟與完整的錯誤訊息。貼上 log 之前先移除 token 與金鑰。漏洞請依 [SECURITY.md](SECURITY.md) 私下回報，不要開 issue。

## 參與貢獻

建置方式、CI 會跑的檢查與 pull request 規則見 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 授權

AI-Intune 採用 [Apache License 2.0](LICENSE)。
