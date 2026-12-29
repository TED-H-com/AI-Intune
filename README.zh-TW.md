<p align="center">
  <img src="site/logo.svg" width="88" alt="AI-Intune logo">
</p>

<h1 align="center">AI-Intune</h1>

<p align="center">
  <strong>自行架設、以證據為核心的控制平臺，管理執行 AI coding agent 的機器。</strong>
</p>

<p align="center">
  <a href="https://github.com/TED-H-com/AI-Intune/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/TED-H-com/AI-Intune/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/TED-H-com/AI-Intune/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/TED-H-com/AI-Intune"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/TED-H-com/AI-Intune"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-blue"></a>
</p>

<p align="center">
  <a href="https://ted-h-com.github.io/AI-Intune/?lang=zh-TW">專案網站</a> ·
  <a href="README.md">English</a> ·
  <a href="docs/README.md">文件索引</a>
</p>

## 這是什麼

AI-Intune 是自行架設的控制平臺，管理執行 AI coding agent（例如 Claude Code、Codex 與 OpenClaw）的 Linux、macOS 與 Windows 機器。使用者是負責讓這些機器持續可用的 operator 或平臺團隊：登入有效、版本正確，而且真的在完成工作。

AI agent 常常安靜地失敗。Process 還活著，但登入已經過期、runtime 換了，或磁碟已滿。AI-Intune 回答的是「什麼證據證明這台機器是對的？」，而不是「指令有沒有跑？」。Hub 把每一種說法分開記錄：最後一次收到的 check-in、Agent 量到的事實、被指派的內容、每張工作單做了什麼，以及獨立 verifier 看到什麼。部署只有在檢查證明端點已達到預期狀態後才算完成。

## 核心能力

- **機隊名冊。** 每台已註冊機器的具名名冊，含 check-in 歷史、作業系統資訊、版本、儲存空間、process 與 CLI 登入狀態。軟體清查報告列出哪些工具裝在哪裡、版本為何，以及哪些機器從未回報。內建 Prometheus 指標、每日摘要，以及 Telegram、Discord 或 webhook 通知。重大磁碟警示每六小時會再送一次，直到管理員確認，或空間恢復為止。開啟錯誤收集後，**報表 → 錯誤記錄** 會列出 Agent 上傳的錯誤：最常發生的錯誤、受影響的機器，以及每一筆記錄。
- **待處理事項。** 一份清單列出健康問題已持續五分鐘的機器，例如停止回報、磁碟空間快用完或身分衝突，每一項都附上證據。Operator 要求同步裝置資料後，回來查看新的證據。管理員可以附上理由，把一項問題確認收到最長七天，或延後處理最長 30 天。這兩種決定都只暫停提醒，健康判定與機隊計數不變；到期時恢復提醒，問題變嚴重時會提前恢復。儀表板顯示需要處理的項目數，每日摘要把所有未解決問題都已有決定的機器合併成一行。
- **註冊。** 一次性 enrollment ticket、每台機器專屬的 Linux 或 macOS 安裝包、Windows join code、全機隊註冊上限，以及會撤銷機器憑證的退役。機器重灌或換機後，由管理員接受新的身分；Hub 保留完整的身分歷史，之後若有另一個身分回報，會再次標示衝突。
- **[AI 角色](docs/AI-POLICY.md)。** 透過 Hub CLI 或 operator API 發布角色，將指定版本指派給機器或 channel。Hub 在機器回報時簽署原則，傳遞報表會列出哪些 Agent 已接受最新的簽署內容。
- **組態與合規性。** 可指派給機器或 channel 的版本化設定原則。只有 Agent 回報的設定 digest 與 Hub 算出的完全相同，才算已套用。合規規則只使用 Hub 自己量到的事實；機器持續不合規超過寬限期時，可以停止派發新工作。
- **應用程式目錄與部署。** 以 SHA-256 與大小驗證的內容定址 artifact、不可變的套件 manifest 與 machine profile（含依賴解析），以及會 stage、啟用、驗證與 rollback 的租約式工作單。部署依 Canary 與 Stable 兩個更新環分批推進：operator 可以暫停單一部署或整個更新環，管理員可以設定 Stable 要在 Canary 之後等多久，也可以附上理由讓某個版本略過這段等待，更新報告則列出每台機器目前的進度。一個 **Default AI CLIs** 動作會為每個作業系統發布釘版 profile：各平台都有 Claude Code、Codex、Grok 與 Antigravity，Linux 另含 BAT Server。
- **移除應用程式。** 從單一機器或一個 channel 移除 AI-Intune 安裝的應用程式。檢閱頁面會列出哪些會移除、哪些會保留（例如 OpenClaw 自己放在 `~/.openclaw` 的設定與資料）；沒有改動任何東西的工作單顯示為已拒絕，而不是完成。
- **獨立驗證。** Verifier 在另一台主機上以自己的憑證執行。Stable promotion 會等它的報告，工作單頁面把它的判決與執行者的結果分開顯示。
- **稽核與復原。** 註冊、部署、移除應用程式、原則與 profile 指派、磁碟清理、退役這類機隊變更，都經過預覽、確認與套用，帶 idempotency key，變更與稽核紀錄在同一個 transaction 寫入。帳號、密碼、MFA 與 service token 的變更，也在同一個 transaction 寫入稽核紀錄。Console 內建資料保留維護、備份還原演練與 CSV 報告匯出。
- **Operator 存取。** 本機帳號分為 admin、operator 與 viewer 三種角色。Web console、`clawctl-hub` CLI、連到每個 Agent 的瀏覽器終端，以及給 AI operator 用的 MCP server 與 CLI `clawctl-operator`。在公開 Hub 上，它以限定範圍的 service token 登入。

目前有 typed 安裝與驗證 adapter 的套件：

| 套件 | 平臺 |
|---|---|
| Claude Code、Codex、Grok、Antigravity、Node runtime、OpenClaw | Linux、macOS、Windows（`amd64`、`arm64`） |
| Hermes Agent、BAT Server | Linux（`amd64`、`arm64`） |

一份釘版檔記錄探針最近一次核對過的 Claude Code、Codex 與 Grok 版本。Dependabot 每週檢查一次，有新版本就開一個 pull request；CI 在裡面安裝這個版本（只執行釘版檔指名的安裝腳本），並確認探針與安裝檢查都讀得到它的版本。見 [Fleet AI CLIs](docs/FLEET-AI-CLIS.md#new-upstream-releases)（英文）。

Agent 支援這三種作業系統。Linux 是正式上線的路徑。每個 pull request 的 CI 都會在 GitHub 的 macOS 與 Windows runner 上註冊 Agent，並透過 Hub 讀回它們的 check-in。在 macOS 上，CI 還會用專屬安裝包安裝，並確認它的 LaunchAgent 有 check-in。在 Windows 上，CI 還會用 `install-agent-windows.ps1` 安裝，確認工作排程器在任何登入工作階段之外執行 Agent、Agent 停止後會再啟動它，並在 Agent 執行期間觀察已登入的桌面：桌面上不會出現視窗，升級也會關掉舊版安裝留下的主控台視窗。接著 Hub 在這兩種 runner 上派發真正的套件工作單：Agent 移除一個 AI CLI 與 Node runtime，並在 Hub 裝好的 Node runtime 上，用 runner 真正的 npm 安裝、升級、回復與移除一個替身 OpenClaw；它的 gateway 在 Mac 上由 launchd 執行，在 Windows 上由工作排程器執行。Adapter 細節見 [App Catalog 說明](docs/APP-CATALOG.md)，各工作流程的現況見 [功能清單](docs/FEATURE-INVENTORY.md)。

## 快速開始

建議的正式部署是 Autopilot：一台 Linux 伺服器上的 Hub，前面是 Caddy，使用本機管理員帳號、強制 TOTP 與公開 HTTPS 網域。端點主動以 HTTPS 連出，不需要開 inbound port，也不需要 VPN。

你需要一台裝有 Docker Engine 與 Compose plugin 的 Linux 伺服器、一個指向它的 DNS 名稱，並開放 inbound TCP 80 與 443。想先在一台 Linux 機器上試用、不需要網域也不需要 Docker，見 [在一台機器上試用](docs/AUTOPILOT.md#try-it-on-one-machine)（英文），可以從 release 下載或原始碼開始。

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

完整步驟、自備 reverse proxy 的 bare Linux 安裝，以及 [Fly.io](docs/DEPLOY-FLY.md#autopilot-on-fly-recommended)、[Oracle Cloud VM](docs/DEPLOY-OCI.md) 與 [GCP](docs/DEPLOY-GCP.md) 的託管做法，見 [docs/AUTOPILOT.md](docs/AUTOPILOT.md)（英文）。Windows 機器請用 [Windows 說明](docs/WINDOWS-AGENT-VALIDATION.md#one-command-join) 的 join 指令；macOS 見 [macOS 說明](docs/MACOS-AGENT-VALIDATION.md)。只在 Tailscale 內可連的私有 Hub 是進階選項，見 [開放部署指南](docs/DEPLOY-OSS.md)。

自行建置 binary 需要 Go 1.27.5 與 `make`：

```bash
make build           # build/clawctl-hub、build/clawctl-agent、build/clawctl-operator
make agent-bundles   # Hub 提供下載的 Linux Agent bootstrap bundle
```

每個 [GitHub release](https://github.com/TED-H-com/AI-Intune/releases) 都附上預先建置的壓縮檔與簽章過的 `SHA256SUMS`：Linux 版的 Hub 與 `clawctl-operator`，以及 Linux、macOS、Windows 版的 Agent。驗證方式見 [docs/RELEASE.md](docs/RELEASE.md#verifying-downloads)（英文）。不用 Go 或 Docker、直接用這些壓縮檔執行 Hub，見 [在一台機器上試用](docs/AUTOPILOT.md#try-it-on-one-machine)（英文）。

## 架構

```text
 Operator：瀏覽器、clawctl-hub CLI、clawctl-operator（MCP）
        |  HTTPS：session cookie + TOTP，或限定範圍的 service token
        v
 clawctl-hub ---- SQLite 帳本、內容定址 artifact、稽核
        ^
        |  HTTPS，由端點發起：一次性 enrollment token，之後是每台機器自己的 bearer
 每台 Linux、macOS 或 Windows 機器上的 clawctl-agent
```

- **`clawctl-hub`** 是控制帳本、Web console 與 API。帳本存在一個 SQLite 資料庫，Agent 上傳的錯誤紀錄存在旁邊的第二個；artifact 可選擇放在 R2 或 S3。
- **`clawctl-agent`** 是每個端點上的靜態 Go binary。它負責 check-in、量測機器、透過 typed adapter 執行工作單並驗證結果。所有連線都由它主動建立，所以端點不開任何控制埠。每一次失敗，它在本機錯誤紀錄裡只記一筆，歸在五種代碼之一；Hub 沒有回應的那些呼叫合併算成同一個狀況。
- **`clawctl-operator`** 是建立在 Hub operator API 上的 CLI 與 MCP server。

每個平面各有自己的憑證。機器 bearer 不能授權 operator 請求，verifier 使用另一組 bearer。模型 API key 與 CLI 登入留在端點上，Hub 從不代理模型流量。私有部署可以改用 Tailscale 身分與 capability grant 取代本機帳號，見 [docs/OPERATOR-AUTH.md](docs/OPERATOR-AUTH.md)。

## 安全性

漏洞請依 [SECURITY.md](SECURITY.md) 私下回報。公開 Hub 的安全模型（密碼儲存、鎖定、session 與 MFA）在 [docs/AUTOPILOT.md](docs/AUTOPILOT.md#security-model-and-current-limits)。Secret 處理見 [docs/SECRETS.md](docs/SECRETS.md)，release 簽章見 [docs/RELEASE.md](docs/RELEASE.md)。

## 文件

- [文件索引](docs/README.md) 列出 `docs/` 底下所有文件。
- [Autopilot](docs/AUTOPILOT.md) 說明如何安裝公開 HTTPS Hub 並註冊機器。
- [Operator guide](docs/OPERATOR-GUIDE.md) 涵蓋日常 console 工作流程與對應的 CLI 指令。
- [Operator MCP and CLI](docs/OPERATOR-AGENT.md) 說明如何讓 AI operator 連上 Hub。
- [App Catalog 與 machine profile](docs/APP-CATALOG.md) 說明套件、profile 與工作單。
- [開放部署指南](docs/DEPLOY-OSS.md) 涵蓋儲存、備份與只走 Tailscale 的 Hub。
- [API surface](docs/API-SURFACE.md) 與 [控制面契約](docs/CONTROL-PLANE-CONTRACT.md) 是 route 與契約的參考。
- Operator API 的 [OpenAPI 3.1 描述](docs/openapi/operator-v1.json)由測試對照 router；執行中的 Hub 在 `/v1/operator/openapi.json` 提供同一份文件。
- [Changelog](CHANGELOG.md) 依版本記錄變更。

## 回報錯誤

用 [錯誤回報表單](https://github.com/TED-H-com/AI-Intune/issues/new/choose) 開一個 issue。請附上 `clawctl-hub version` 或 `clawctl-agent version` 的輸出、重現步驟與完整的錯誤訊息。貼上 log 之前先移除 token 與金鑰。漏洞請依 [SECURITY.md](SECURITY.md) 私下回報，不要開 issue。

## 參與貢獻

建置方式、CI 會跑的檢查與 pull request 規則見 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 授權

AI-Intune 採用 [Apache License 2.0](LICENSE)。
