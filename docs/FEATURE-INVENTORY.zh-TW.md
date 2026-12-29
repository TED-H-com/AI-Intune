# Feature inventory：Intune-style workload / submenu parity

這是 2026-12-12 的繁體中文原文，之後不再更新；最新內容請看英文版 [FEATURE-INVENTORY.md](FEATURE-INVENTORY.md)。

> 這是可維護的功能與入口帳本。它回答四件事：native capability 在哪裡、
> operator API／UI／CLI 是否有 parity、是否適合由人手動觸發，以及補齊前的依賴。
> API 的安全與成功語意仍以 [API-SURFACE.md](API-SURFACE.md) 與
> [CONTROL-PLANE-CONTRACT.md](CONTROL-PLANE-CONTRACT.md) 為準。

## 狀態與邊界

- `✅`：已有可用入口；對 operator JSON API 而言，代表 stable canonical contract。
- `△`：只有部分 read/detail/preview，或仍由 Web／CLI 直接呼叫 Store。
- `—`：尚未提供。
- 「人工 action」的 `否` 是刻意的 trust boundary，不是待補按鈕。Agent callback 只能由
  per-machine bearer 呼叫；browser/operator credential 不得代替 agent claim、續租或回報結果。
- 正常 runtime 的 mutation 應收斂到 domain service + operator JSON API。Direct-Store CLI
  只應是明示、停服且受 writer fence 保護的 break-glass 路徑。

來源總錨點：machine API 註冊於 `cmd/clawctl-hub/api.go`，operator route 與權限
manifest 位於 `cmd/clawctl-hub/operator_boundary.go`，Web routes 位於
`internal/web/web.go`、`internal/web/actions.go`，CLI dispatcher 位於
`cmd/clawctl-hub/main.go`。

## 平台涵蓋

方向（2026-09-19 私人鎖文，不在這個公開倉庫）：Linux、macOS、Windows 都是一等受管平台。只有 RDP 後排。下表是本樹程式與本地測試，不是硬體驗收。

### 兩套軟體庫

| 庫 | 鎖文規則 | 本樹現況 |
|---|---|---|
| Default（always pinned） | Claude、Codex、Grok/xAI、Antigravity 四 CLI + BAT | Claude Code、Codex、Grok、Antigravity 已有官方 fetch、standard catalog 與 adapter；Linux BAT Server 也已有釘版套件路徑。Default AI CLIs 一鍵發布 `default-ai-clis-<os>`（linux、darwin、windows）釘版 profiles（Web、CLI、API）。Connect BAT 的單機連線入口與釘版 BAT Server 是不同能力 |
| Pinokio（optional） | 指派／管理時釘版；升級 check + approve；可浮動收錄 | Go catalog／adapter 沒有 `pinokio`。README 的 discovery metadata 不是已交付流程 |

收錄進 catalog ≠ 每台安裝。觀測到的 `cli_tool`（claude／codex／grok 等）是清查，不是 catalog pin。Node 的 darwin／windows 接線不代表 default 庫已交付。

### 逐 OS 矩陣

| 層 | Linux | macOS | Windows |
| --- | --- | --- | --- |
| Agent | 已出貨；linux amd64／arm64 | darwin amd64／arm64 交叉編譯通過；尚未實機驗收 | windows amd64／arm64 交叉編譯通過；原生 probe 已接線，尚未實機驗收 |
| Enrollment | systemd installer 兌換票 | installer／LaunchAgent／Hub readiness 已有 Linux fixture 驗證 | credential ACL、user scheduled task installer、Hub bootstrap 雙架構組與 fixture check-in／readiness 已接線；尚未實機 enrollment |
| Service | systemd system unit + 明確非特權 `User=`；user manager 保留 linger 供 runtime units 使用 | LaunchAgent；沒有對應的 watchdog／CPU／記憶體上限 | 安裝者帳號的 S4U scheduled task（開機與登入時啟動，結束後一分鐘內再啟動，不需有人登入）；沒有 linger／watchdog／CPU／記憶體上限 |
| Check-in | 報到、心跳與觀測在線 | XML plist 優先；binary／無法讀取時以有逾時與輸出上限的 `sw_vers` 取得身分；uptime 已接線 | NT 版本、原生架構、CPU、uptime、磁碟與記憶體接入共用 probe；credential restart 後的 check-in／readiness 已有本機 fixture；尚未實機 enrollment |
| Evidence | systemd／journal／`/proc` | 記憶體、load、boot_id、服務與日誌仍缺原生量測 | 原生資源量測、MachineGuid 候選、clawctl-agent scheduled task 狀態與 Task Scheduler 一小時記錄摘要；load／linger／boot_id 保留未知 |
| Profile | Node／OpenClaw／Hermes | Node 本地 HTTP／executor／recovery 已驗證；OpenClaw／Hermes 仍只 Linux | Node 本地 preview／apply／executor／Hub 量測證據已驗證；OpenClaw／Hermes 仍只 Linux |
| Packaging | Hub 發布／下載 Linux 必要雙架構組 | Hub 可發布／下載完整 Darwin 雙架構組，沿用既有下載 route；舊 Linux-only release 仍可讀 | Hub 可發布／下載完整 Windows 雙架構組；舊 Linux-only／Linux+Darwin release 仍可讀 |

Hub schema 已平台中立：`internal/store/schema.sql` 的 `machine_registry.os`／`arch` 是 TEXT、無 CHECK；`internal/catalog/catalog.go` 的 `Platform{OS,Arch}` 無 enum，同一個檔的 `validPlatform` 只做識別字規則，`"darwin"` 與 `"windows"` 字串都過得了。過得了字串 ≠ 有 adapter 或 installer。

[AI 角色與傳遞](AI-POLICY.md) 支援發佈不可變更的版本、按裝置或通道指派，以及查詢傳遞回條。

## 492 個 production operations 基線

此數字按 HTTP method + route 計數：38 個 non-operator operations、454 個 operator
operations；其中 217 個為 operator JSON、237 個為 HTML/BFF/CSV/download。Operator 另按 exact
capability 分成 `view=173`、`operate=54`、`admin=227`。這組數字由 route/API/service/Web/CLI
合約測試固定；492-operation surface 包含受 operator view 保護的 Agent bootstrap download、Tailnet Settings、Maintenance、Disk cleanup、Ticket usage、AI 用量報表、資料揭露面、註冊報告、每日早報預覽、註冊上限、軟體清查、每機安裝狀態、發佈與指派對照、Hub 名冊重新命名及名冊備註、管理中心導覽語言偏好、Agent credential rotation and revocation，
以及只開兩條 route 的 verifier transport；
這是 repo 的 route manifest 基線，live binary 的實機紀錄是私人工作筆記，不在這個公開倉庫，兩者在部署前本來就可能不同。
新增、移除或改 method 時，須同步更新本節與 route manifest 測試。

### Machine 與 verifier transport、telemetry（38）

| # | Method / route | Native source | 人工 action | Operator 呈現方向 |
|---:|---|---|---|---|
| 1 | `POST /v1/enrollments` | `cmd/clawctl-hub/api.go` | 否；agent 兌換一次性票券 | Enrollment 顯示票券與 machine 結果，不替 agent 兌換 |
| 2 | `POST /v1/checkins` | `cmd/clawctl-hub/api.go` | 否；agent callback | Device > Monitor 顯示 freshness、agent instance 與版本。啟用錯誤收集時，回應包含 `"error_ingest":true`。 |
| 3 | `POST /v1/observations:batch` | `cmd/clawctl-hub/api.go` | 否；agent callback | Device inventory / discovered apps / health evidence |
| 4 | `POST /v1/usage/batches` | `cmd/clawctl-hub/usage_api.go` | 否；agent callback | 按裝置儲存為 AI 用量，重送相同批次時回傳已儲存的收據 |
| 5 | `GET /v1/jobs/next` | `cmd/clawctl-hub/jobs.go` | 否；agent polling | Jobs queue 與每台 machine 的 read-only 狀態；帶 resource kind/ID 供 Agent 選定獨立 revision 水位；合規性動作生效中的機器回 `204` |
| 6 | `GET /v1/agent/readiness` | `cmd/clawctl-hub/api.go` | 否；bootstrap verification | 回傳 authenticated machine 的最新 Hub-owned check-in receipt；candidate installer 綁本次 process start、exact agent version、jobs-enabled 與 fixed `device_sync_v1` executor capability；舊 agent 該欄為 null |
| 7 | `POST /v1/jobs/{id}/claims` | `cmd/clawctl-hub/jobs.go` | 否；agent callback | Job detail 顯示 target machine 與 lease 狀態；帳本沒有另存 claimant identity |
| 8 | `POST /v1/jobs/{id}/lease:renew` | `cmd/clawctl-hub/jobs.go` | 否；agent callback | Job detail 顯示 expiry / remaining time |
| 9 | `POST /v1/jobs/{id}/events` | `cmd/clawctl-hub/jobs.go` | 否；agent callback | Job detail 顯示 phase、sequence 與時間；raw payload 不在表格中揭露 |
| 10 | `POST /v1/jobs/{id}/verifications` | `cmd/clawctl-hub/jobs.go` | 否；agent callback | Job detail 顯示 verifier evidence |
| 11 | `POST /v1/jobs/{id}/complete` | `cmd/clawctl-hub/jobs.go` | 否；agent callback | 顯示 Hub 依 evidence 收斂後的終態 |
| 12 | `POST /v1/jobs/{id}/reject` | `cmd/clawctl-hub/jobs.go` | 否；agent callback | 顯示 rejection reason；不做 operator「代拒單」 |
| 13 | `GET /v1/capabilities` | `cmd/clawctl-hub/jobs.go` | 否；protocol negotiation | Device > Monitor 顯示 protocol compatibility |
| 14 | `GET /v1/artifacts/{sha256}` | `cmd/clawctl-hub/artifacts.go` | 否；machine download | Apps > Artifacts 顯示 provenance/digest；operator fetch 另立 operation |
| 15 | `HEAD /v1/artifacts/{sha256}` | `cmd/clawctl-hub/artifacts.go` | 否；machine probe | 同上 |
| 16 | `GET /healthz` | `cmd/clawctl-hub/api.go` | 否；probe | Tenant administration > Service health |
| 17 | `POST /v1/verifications` | `cmd/clawctl-hub/verifier_api.go` | 否；獨立 verifier callback | Verifier write schema v2；通過的 `openclaw.current_release` 必須帶結構化 `observed_version`。Job evidence 的 producer 是 registry 上的 verifier，不是這台機器的 agent |
| 18 | `GET /v1/verification-assignments` | `cmd/clawctl-hub/verifier_api.go` | 否；獨立 verifier polling | 只回 operator 指派給這個 credential、工作單已終態、且這次派工尚未完成的工作；fleet peer 要同一 producer 送齊三個 exact rule ID，其他 kind 一列即可。沒有 filter、資格列舉或 Hub 下發的 rule／command／digest |
| 19 | `GET /v1/agent/terminal-link` | `cmd/clawctl-hub/agent_terminal_link.go` | 否；agent 維持終端連線 | 這台機器的 agent 以 machine bearer 接上 Hub，已開啟終端的輸入與輸出經這條連線轉送；operator 不呼叫這條 route |

Machine bearer 與 operator auth 不互相繼承；實作邊界見
`cmd/clawctl-hub/api.go`、`cmd/clawctl-hub/operator_boundary.go`。Verifier bearer 與這兩者也不互相繼承，
resolver 在 `cmd/clawctl-hub/verifier_api.go`。

| 20 | `POST /v1/disk-reports/{job_id}/chunks` | machine typed report channel | 否 | Active assigned read job, sequence/digest, 64 KiB chunks, 2 MiB total |
| 21 | `POST /v1/disk-reports/{job_id}/complete` | machine typed report channel | 否 | Canonical report digest/item-count binding; private paths never audited |

| 22 | `GET /v1/ops-manifests/{id}` | signed private disk action grant | 否；assigned machine only | Active exact job/lease/digest, consumed human approval, current policy; renewed at every mutation boundary |

| 23 | `POST /v1/disk-actions/{job_id}/results` | Machine credential | 否 | Private exact action receipts; immutable replay ledger |

| 24 | `POST /v1/channels/{id}/inbound` | Signed provider webhook | Chat commands | Disabled by default; Telegram secret / Discord signature, allowlist, canonical permissions and one-time approvals; see CHANNELS.md |
| 25 | `GET /version` | JSON | Public | Build version, commit and build time only |
| 26 | `GET /join.sh` | Embedded public script | 否 | Secret-free Linux join command |
| 27 | `POST /v1/join/start` | Join service | 否 | 回傳有效秒數 `expires_in`，限制請求頻率 |
| 28 | `POST /v1/join/poll` | Join service | 否 | Device secret body; single-use approval delivery |
| 29 | `GET /v1/join/bundle/{arch}` | Join service | 否 | Pending/approved device bearer; expires with request |
| 479 | `GET /v1/ai-policy/helper/{target}` | `internal/helperdist` | 否 | 政策輔助程式的簽署下載連結有效一小時，Hub 重新啟動後失效。 |
| 30 | `POST /v1/agent/signins` | Agent transport | No | Machine bearer; sanitized sign-in updates only |
| 31 | `GET /join.ps1` | Embedded public script | No | Secret-free Windows join; monitor-only by default |

| 32 | `POST /api/v1/machines/{id}/errors` | `cmd/clawctl-hub/errors_api.go` | 否 | 啟用收集後，使用機器 Bearer 憑證上傳該機器遮蔽後的記錄。[HTTP 400 INVALID_RECORD](ERROR_API.zh-TW.md#上傳) 會拒收整批，指出記錄位置和欄位，不含上傳值，例如 `Record 2: level must be warn or error.` |
| 33 | `GET /api/v1/errors` | `cmd/clawctl-hub/errors_api.go` | No | `errors:read`。只接受 `since`、`component`、`machine`、`limit` 各一次。[關閉收集時的回應](ERROR_API.md) |
| 34 | `GET /api/v1/errors/top` | `cmd/clawctl-hub/errors_api.go` | No | `errors:read`。錯誤統計只接受一次 `since`。 |
| 442 | `GET /api/v1/errors/limits` | `cmd/clawctl-hub/errors_api.go` | 否 | 查詢各裝置每小時的錯誤記錄限制。 |
| 384 | `POST /v1/agent/credential` | `cmd/clawctl-hub/agent_credential_api.go` | No; Agent exchanges its credential | Machine bearer; answers only while an operator-requested rotation waits (`409 CREDENTIAL_ROTATION_NOT_REQUESTED` otherwise); returns the new credential once, `no-store`; the Hub keeps only its hash and switches when the Agent first uses it |
| 481 | `GET /v1/ai-policy/restore-grants/{job_id}` | `cmd/clawctl-hub/api.go` | 否，機器權杖 | 取得執行中工作的簽署核准，回應為 `no-store`。 |

### Operator HTML/BFF 與 JSON（454）

| # | Method / route | 類型 | 人工 action | 備註 |
|---:|---|---|---|---|
| 35 | `GET /metrics` | plain text | 讀取 | Requires the operator view grant. A caller without that grant, including every managed machine, receives 403. `/healthz` stays public. |
| 36 | `GET /` | HTML | 讀取 | 「需要處理」統計尚無生效中決定的未結案項目。「異常裝置」統計降級、無法連線、尚未報到或身分衝突的裝置。 |
| 37 | `GET /machines` | HTML | 讀取 | 裝置清單。有項目需要處理時，可選取「查看發現與下一步」開啟該裝置的待處理事項。 |
| 38 | `GET /machines/enrollment` | HTML | 讀取／建立入口 | Enrollment 專頁與 Tailnet 候選對照 |
| 39 | `GET /machines/{id}` | HTML | 讀取 | Device detail；judgement、expectation/artifact/event、monitor/identity/resources/history 與 machine evidence 都由 typed bounded DTO 渲染；pending metadata 讀 dedicated typed operator service；BAT coordinates 讀 `MachineConnect` v1 typed BFF，不再有 raw Store bridge |
| 40 | `GET /jobs` | HTML | 讀取 | Global Jobs list、filters 與 keyset paging；SSR 共用 in-process operator service |
| 41 | `GET /jobs/{id}` | HTML | 讀取 | Job detail；desired/verifier evidence 與 rejection detail 改由 typed bounded evidence DTO 渲染（scrub、依欄位 `max_bytes` 截斷、agent/Hub provenance），不再有 raw Store-model bridge；獨立證據分開顯示列數與 distinct live verifier 身分數，同一 verifier 的多條規則／多次重派不冒充多雙眼睛 |
| 42 | `GET /apps` | HTML | 讀取 | Apps 的概觀／OpenClaw／Store／Profiles／Assignments／Artifacts／Fetch／Operations 八個 submenu；Profiles 每一版說出它現在穿在幾台身上與那一格是什麼，Assignments 名冊上每一台說出它現在穿著哪一版，兩頁與 `/reports/profile` 讀同一份 `ProfileReport` |
| 43 | `GET /apps/artifacts/{id}` | HTML | 讀取／完整驗證 | Artifact safe detail；完整重算 SHA-256 後才可顯示 `ready` |
| 44 | `GET /apps/artifact-fetches/{id}` | HTML | 讀取 | Durable fetch operation safe detail |
| 45 | `GET /deployments` | HTML | 讀取 | Deployment list |
| 46 | `GET /deployments/{id}` | HTML | 讀取 | Deployment detail；Previous release 區塊把上一版帶進 create preview（admin）；另一張 deployment 仍 running/paused 時改列它與下一步；targets 表加一欄跨故障域證據（每個已開單 target 的 verdict、rows、distinct 可用 producer），表頭一行數出「已開單的 N 台中有幾台被第二個 producer 回報通過」。沒開單的 target 留空，不給 verdict |
| 47 | `GET /updates` | HTML | 讀取／preview | 共用 native Updates model 的 artifacts、channel 成員、最近部署與 rollout gate |
| 48 | `GET /reports/tickets` | HTML | 讀取 | 票證使用量。期間選單、套用與匯出都保留指定的 1 至 30 天 |
| 49 | `GET /reports/tickets.csv` | CSV | 讀取／下載 | Browser export，不是 stable JSON API |
| 50 | `GET /audit` | HTML | 讀取 | 稽核記錄由新到舊，每頁 1 到 100 筆。時間軸上的個別操作員動作連結跳至篩選條件上方的指定 `audit_id`，動作選項預設收合 |
| 51 | `POST /machines/{id}/connect` | BFF | 是 | Redirect 到 BAT；Web 不代理遠端工作階段 |
| 52 | `POST /apps/artifact-fetches/preview` | HTML form | 是，preview | 固定 production registry 的 exact-version intake review |
| 53 | `POST /apps/artifact-fetches` | HTML form | 是 | typed package/version、idempotent durable enqueue 與 atomic audit |
| 54 | `POST /machines/{id}/retire` | HTML form | 是 | 穩定 Web apply route；現由 canonical lifecycle service 要求 preview/revision/typed confirmation/idempotency |
| 55 | `POST /machines/{id}/unretire` | HTML form | 是 | 穩定 Web apply route；與 retire 共用同一 atomic lifecycle writer 與完整確認 |
| 56 | `POST /enrollments/preview` | HTML form | 是，preview | 請選擇「只監控」或「受管理」。管理方式缺漏或無效時回傳 HTTP 400。 |
| 57 | `POST /enrollments` | HTML form | 是 | 確認預覽的管理方式，票券只顯示一次。管理方式缺漏或無效時回傳 HTTP 400。 |
| 58 | `POST /machines/{id}/revoke-token/preview` | HTML form | 是，preview | 顯示 exact pending-ticket identity 與固定影響 |
| 59 | `POST /machines/{id}/revoke-token` | HTML form | 是 | **只撤銷 pending enrollment ticket**，不是 active credential |
| 60 | `POST /machines/{id}/channel` | HTML form | 是 | Web adapter 呼叫 canonical channel service |
| 61 | `POST /deployments/preview` | HTML form | 是，preview | canonical create preview；固定 artifact、target snapshot、policy digest |
| 62 | `POST /deployments` | HTML form | 是 | canonical create apply；typed channel/version、idempotency、atomic audit |
| 63 | `POST /deployments/{id}/continue-preview` | HTML form | 是，preview | canonical；精確下一批或 finish outcome |
| 64 | `POST /deployments/{id}/continue` | HTML form | 是 | canonical；control revision/opened batch precondition |
| 65 | `POST /deployments/{id}/retry-preview` | HTML form | 是，preview | canonical；只列 exact terminal-failure targets |
| 66 | `POST /deployments/{id}/retry` | HTML form | 是 | canonical；建立有 lineage 的新 attempt |
| 67 | `POST /deployments/{id}/abandon-preview` | HTML form | 是，preview | canonical；列出不再開單的 targets |
| 68 | `POST /deployments/{id}/abandon` | HTML form | 是 | canonical；full-ID confirmation、terminal-job gate |
| 69 | `GET /v1/operator/machines/{id}/channel` | JSON | 讀取 | canonical；回 revision / `ETag` |
| 70 | `PUT /v1/operator/machines/{id}/channel` | JSON | 是 | canonical；typed confirmation + revision + idempotency |
| 71 | `POST /v1/operator/enrollment-tokens/preview` | JSON | 是，preview | canonical；回 policy-bound preview digest |
| 72 | `POST /v1/operator/enrollment-tokens` | JSON | 是 | canonical；明文 token 只在 fresh response 回傳一次 |
| 73 | `GET /v1/operator/machines/{id}/enrollment-token` | JSON | 讀取 | canonical；只回唯一 pending ticket metadata，不回 hash/secret；多張歧義時 fail closed |
| 74 | `POST /v1/operator/machines/{id}/enrollment-token/revocation-preview` | JSON | 是，preview | canonical；digest 綁 exact ticket 與影響 policy |
| 75 | `POST /v1/operator/machines/{id}/enrollment-token/revocations` | JSON | 是 | canonical；fresh `201`、redacted replay `200`、atomic audit |
| 76 | `GET /v1/operator/machines` | JSON | 讀取 | schema v2；safe DTO、machine/display/state/lifecycle/reporting/channel filters、1..100 paging、filter-bound registry-creation ceiling live keyset；分母只看 active/retired，legacy `expected` 不參與重數；不接受 `expected` filter |
| 77 | `GET /v1/operator/machines/{id}` | JSON | 讀取 | schema v5 typed detail；safe summary＋Hub judgement／100 findings＋最多 50 條 expectation display definitions 與 bounded artifact/event evidence＋monitor/identity/resources/check-ins/state history。保留 clocks、unknown/read-failed/invalid/truncated；artifact freshness 不讀內容、不冒充 outcome，event 只用 operator-declared enums 與 structured counts、不掃關鍵字；connect/pending excluded |
| 78 | `GET /v1/operator/jobs` | JSON | 讀取 | Jobs list read slice；filters、creation-ceiling live keyset 與 safe DTO |
| 79 | `GET /v1/operator/jobs/{id}` | JSON | 讀取 | Job safe detail；省略 desired spec、raw event payload 與 verifier command/output（typed evidence 見 85） |
| 80 | `GET /v1/operator/artifacts` | JSON | 讀取 | Metadata-only catalog list；`available_unverified` 不冒充 byte verification |
| 81 | `GET /v1/operator/artifacts/{sha256}` | JSON | 讀取／完整驗證 | Safe detail；no-follow descriptor 上完整重算 SHA-256 |
| 82 | `POST /v1/operator/artifact-fetches/preview` | JSON | 是，preview | exact OpenClaw 固定 npm origin/SHA-512/engine；exact Node runtime 固定 nodejs.org checksums 與 deterministic multiarch bundle；exact Hermes 固定 Docker Hub official image index 與完整 Linux amd64/arm64 OCI closure；exact Claude Code 固定 downloads.claude.ai manifest 與 linux／darwin／windows amd64／arm64 binary SHA-256；exact Codex 固定 releases.openai.com `release.json`、`rust-v<version>`、六份 codex-package archive 與 `codex-package_SHA256SUMS`；exact Grok 固定 registry.npmjs.org 的 `@xai-official/grok` 與六個平台套件；exact BAT Server 固定 api.github.com 的 GitHub release；exact Antigravity 固定六份 latest-pointer manifest，只接受上游目前發佈的版號 |
| 83 | `POST /v1/operator/artifact-fetches` | JSON | 是 | durable enqueue；fresh/replay 均為 `202`，replay 另有 header/body evidence；idempotency/audit 同 transaction |
| 84 | `GET /v1/operator/artifact-fetches` | JSON | 讀取 | Durable operation list；state/name/version filters |
| 85 | `GET /v1/operator/artifact-fetches/{id}` | JSON | 讀取 | Operation phase/progress/result 或 bounded failure code/detail |
| 86 | `GET /v1/operator/updates` | JSON | 讀取／preview | `schema_version=5`；Artifacts、channel members、latest deployment、rollout plan，以及逐 canary target 顯示十一種獨立證據狀態與下一步的 stable promotion gate |
| 87 | `GET /v1/operator/deployments` | JSON | 讀取 | canonical safe list；channel/state/stuck filters、live keyset cursor |
| 88 | `GET /v1/operator/deployments/{id}` | JSON | 讀取 | canonical safe detail（`schema_version=4`）；另帶 `previous_release`：同 channel、同資源、比這張早、至少一張 Hub succeeded 工作單、且版號不同的最新 deployment（`deployment_id`、`version`、`artifact_sha256`、`artifact_available`、`active_deployment_id`）；沒有就是 `null`。回到上一版就是用這三個值走一般的 create preview，同樣經過 canary 與驗證。targets、material summary、action eligibility；每個已開單 target 帶 `independent`（八種 verdict 之一／rows／distinct live_producers），未開單 target 為 `null`；另有 deployment 層 rollup（opened/passed targets、逐 target live producers 加總、八種 verdict 的 target 計數），由 targets 推導而非另一份真相；不回 raw spec/created_by |
| 89 | `POST /v1/operator/deployments/preview` | JSON | 是，preview | `schema_version=6`；create preview；重新驗 artifact bytes，固定 targets（含每台 `current_version`，計入 digest）與 promote verdict；同一資源已有 running/paused deployment 時回 `active_resource_deployment` 與 `active_deployment_id`；stable 逐台要求 active fleet peer 在最新派工後送齊三條必要規則，且 `current_release` 的結構化版號等於 canary exact version |
| 90 | `POST /v1/operator/deployments` | JSON | 是 | create apply；fresh `201`、成功 replay `200`；拒絕 replay 保留原錯誤 status/code |
| 91 | `POST /v1/operator/deployments/{id}/continuation-preview` | JSON | 是，preview | continue/finish preview |
| 92 | `POST /v1/operator/deployments/{id}/continuations` | JSON | 是 | optimistic precondition + idempotent apply |
| 93 | `POST /v1/operator/deployments/{id}/retry-preview` | JSON | 是，preview | exact terminal-failure retry scope |
| 94 | `POST /v1/operator/deployments/{id}/retries` | JSON | 是 | 新 attempt、fresh `201`、lineage receipt |
| 95 | `POST /v1/operator/deployments/{id}/abandonment-preview` | JSON | 是，preview | terminal-job gate 與 unopened impact |
| 96 | `POST /v1/operator/deployments/{id}/abandonments` | JSON | 是 | paused → finished；full-ID confirmation |
| 97 | `GET /v1/operator/audit-events` | JSON | 讀取 | Safe allowlist audit read；`audit_id` 篩選、`machine_name`、creation-ceiling cursor 與 bounded denial sampling |
| 98 | `GET /reports/changes` | HTML | 讀取 | 變更時間範圍、評估時間、筆數、涵蓋範圍與分頁。忙碌或逾時時保留導覽，按「重試」可再次執行原查詢 |
| 99 | `GET /v1/operator/changes` | JSON | 讀取 | Transition + endpoint-delta safe DTO；Hub clock、bounded filters/window/paging、retention/malformed disclosure |
| 100 | `GET /machines/lifecycle` | HTML | 讀取 | Devices > 名冊整理；與 `GET /v1/operator/stale-machines` 同一份候選與分頁；Admin 由單機頁預覽並確認退役 |
| 101 | `POST /machines/{id}/lifecycle-preview` | HTML form | 是，preview | Web adapter 呼叫 canonical lifecycle service；retire 確認另列當下開啟的終端工作階段數，並說明套用時仍開啟者會結束；restore 不顯示這項退役影響 |
| 102 | `GET /v1/operator/machines/{id}/lifecycle` | JSON | 讀取 | Safe current projection；回 `lifecycle_revision` / `ETag`，分母只由 active/retired 決定；不回 legacy `expected` 或 credential/token hash |
| 103 | `POST /v1/operator/machines/{id}/lifecycle-preview` | JSON | 是，preview | `admin`；另回不綁 digest/receipt 的 `open_agent_session_count`、`attention_items_closed`、`attention_items_quiet`、`queued_jobs_withdrawn` preview-time facts；其餘保留／存取影響綁 exact revision；退役會撤回機器還沒領取的排隊裝置動作，其他非終態 job 會阻擋 active→retired |
| 104 | `PUT /v1/operator/machines/{id}/lifecycle` | JSON | 是 | `admin`；typed name/reason、preview digest、revision、idempotency；retire 結束套用時仍開啟的終端工作階段；projection/event/receipt/audit 原子提交 |
| 105 | `GET /v1/operator/jobs/{id}/evidence` | JSON | 讀取 | `view`；`schema_version=6` typed bounded evidence：desired spec、event metadata＋payload bytes、最後一筆 rejected code/detail、verification rule/command/stdout/stderr；每欄依自報 `max_bytes` scrub/截斷（16 KiB／256／64）、每段 1..100 筆；event 與 rejection 明列 agent 或 Hub scheduler producer；新 event/verification row 明列 producer/role/authority 與 row provenance，verification 另有 Hub received_at；legacy row 明列未記錄；另有 `independent` 段：八種 verdict、verifier 的 kind／ID／display name／failure domain／撤銷狀態、`verifier_bearer` authority、兩個時鐘與 expected／observed version；digest/version match 都由 Hub 比較，stdout 不參與版號判斷；`independent_verifier` 由該單 live producer 數算出來，不是常數；不回 raw payload／lease token |
| 106 | `GET /v1/operator/machines/{id}/evidence` | JSON | 讀取 | `view`；`schema_version=6` typed bounded OpenClaw/CLI/credential/occupancy/systemd/run-summary/journal evidence；systemd unit 帶 `measured`／`reason`、CLI tool 帶 `process_scan`，把「問不到」與「確實不存在」分開；版本來源與 conflict 不合併、raw version 只顯示不解析；專用 host path／DB location／PID、credential secret/account 與 occupancy event identity 均結構性排除；各段有 clocks、truthful totals/invalid、producer/relay、redaction 差異及 strict-client coherence |
| 107 | `GET /machines/diagnostics` | HTML | 讀取／建立入口 | Devices > Diagnostics；列出名冊機器與 noop protocol drill 表單 |
| 108 | `POST /machines/{id}/diagnostic-noop-preview` | HTML form | 是，preview | `operate`；顯示 timeout、heartbeat execution 狀態、active-job occupancy、固定 impact 與 blockers |
| 109 | `POST /machines/{id}/diagnostic-noop-jobs` | HTML form | 是 | `operate`；typed machine-name confirm，成功後導向 canonical job detail |
| 110 | `POST /v1/operator/machines/{id}/diagnostic-noop-preview` | JSON | 是，preview | `operate`；固定 noop spec、machine lifecycle、最新 `jobs_enabled`、active jobs 與 preview digest；execution unknown/false 回 typed blocker |
| 111 | `POST /v1/operator/machines/{id}/diagnostic-noop-jobs` | JSON | 是 | `operate`；fresh `201`／replay `200`；atomic desired state、job、idempotency receipt 與 audit，回 Location/ETag |
| 112 | `POST /apps/store/packages/preview` | HTML form | 是，preview | `admin`；從已驗證 artifact 產生 fixed Node/OpenClaw/Hermes/Claude Code/Codex/Grok/Antigravity/Linux BAT Server manifest review |
| 113 | `POST /apps/store/packages` | HTML form | 是 | `admin`；canonical token、typed package/version confirm 與 atomic publication/audit |
| 114 | `POST /apps/profiles/preview` | HTML form | 是，preview | `admin`；選取 exact packages，顯示完整解析結果 |
| 115 | `POST /apps/profiles` | HTML form | 是 | `admin`；canonical token、typed profile/revision confirm 與 atomic publication/audit |
| 116 | `POST /apps/profile-assignments/preview` | HTML form | 是，preview | `admin`；顯示 exact machine/profile、dependency order、jobs、prerequisites 與 blockers |
| 117 | `POST /apps/profile-assignments` | HTML form | 是 | `admin`；typed machine-name confirm，atomic 建立 desired states/jobs/edges/receipt/audit |
| 118 | `GET /v1/operator/catalog-manifests` | JSON | 讀取 | `view`；safe package/kind filters 與 filter-bound keyset cursor |
| 119 | `POST /v1/operator/catalog-manifests/standard-preview` | JSON | 是，preview | `admin`；full artifact verification，固定 Node/OpenClaw/Hermes/Claude Code/Codex/Grok/Antigravity/Linux BAT Server manifest 與 exact dependency/conflict contract |
| 120 | `POST /v1/operator/catalog-manifests` | JSON | 是 | `admin`；typed package/version/digest confirmation，fresh `201`、replay/already-published `200` |
| 121 | `GET /v1/operator/machine-profiles` | JSON | 讀取 | `view`；safe profile filter 與 filter-bound keyset cursor |
| 122 | `POST /v1/operator/machine-profiles/preview` | JSON | 是，preview | `admin`；驗證 selected packages 並固定 canonical profile digest |
| 123 | `POST /v1/operator/machine-profiles` | JSON | 是 | `admin`；typed profile/revision/digest confirmation，fresh `201`、replay/already-published `200` |
| 124 | `POST /v1/operator/machines/{id}/profile-assignment-preview` | JSON | 是，preview | `admin`；解析 compatible dependency graph 與 exact job impact |
| 125 | `POST /v1/operator/machines/{id}/profile-assignments` | JSON | 是 | `admin`；fresh `201`／replay `200`；atomic desired states、dependency-ordered jobs、edges、receipt 與 audit |
| 126 | `GET /downloads/agent/{arch}` | download | 讀取／下載 | `view`；既有 `amd64`／`arm64` 與 Linux aliases、已發布的 `darwin-amd64`／`darwin-arm64`。每次下載重開 no-follow descriptor 並重驗版本、ELF／Mach-O 架構、archive layout、大小與 SHA-256 |
| 127 | `GET /settings/tailnet` | HTML | 讀取 | `view`；顯示 source observation time、stable peer identity、未納管／已忽略／在線無心跳／退役仍在線分類 |
| 128 | `POST /settings/tailnet/peer-ignore-preview` | HTML form | 是，preview | `admin`；固定 peer stable ID、目前 hostname、expiry、reason 與 revision |
| 129 | `POST /settings/tailnet/peer-ignores` | HTML form | 是 | `admin`；typed hostname confirmation、preview digest、revision、idempotency 與 atomic audit |
| 130 | `GET /v1/operator/tailnet` | JSON | 讀取 | `view`；canonical reconcile DTO；來源不可用與空清單分開，本地 active ignore rules 仍可讀取，所有 collections 非 null |
| 131 | `POST /v1/operator/tailnet/peer-ignore-preview` | JSON | 是，preview | `admin`；stable node ID identity、1..366 天 expiry 與 current rule revision |
| 132 | `PUT /v1/operator/tailnet/peer-ignores/{id}` | JSON | 是 | `admin`；fresh/replay 均為 `200`，replay header/body 一致；domain state、receipt、audit 原子提交 |
| 133 | `GET /tenant/maintenance` | HTML | 讀取 | `view`；顯示目前 retention policy、revision、上次清理與還原演練狀態 |
| 134 | `POST /tenant/maintenance/retention/prune-preview` | HTML form | 是，preview | `admin`；以目前 Hub policy 固定 evaluation time、revision、十張表的刪除／保留數與 protected newest evidence |
| 135 | `POST /tenant/maintenance/retention/prunes` | HTML form | 是 | `admin`；逐字 `DELETE N ROWS`、reason、revision、preview digest 與 idempotency；刪除、retention ledger、receipt、audit 原子提交 |
| 136 | `GET /v1/operator/maintenance/retention` | JSON | 讀取 | `view`；canonical policy、revision 與 never-run／zero-row-run 可區分的最新狀態 |
| 137 | `POST /v1/operator/maintenance/retention/prune-preview` | JSON | 是，preview | `admin`；可明示秒級 policy 與 evaluation time，回 exact boundaries/counts/confirmation/digest |
| 138 | `POST /v1/operator/maintenance/retention/prunes` | JSON | 是 | `admin`；fresh/replay 均 `200`；stale revision/scope fail closed，domain deletion 與證據原子提交 |
| 139 | `GET /tenant/maintenance/restore-drills/{id}` | HTML | 讀取 | `view`；顯示 queued/running/succeeded/failed、固定備份身分、結果或 typed failure |
| 140 | `POST /tenant/maintenance/restore-drill-preview` | HTML form | 是，preview | `admin`；固定最新 standalone backup 的 name/size/mtime/SHA-256、live expected 與 `VERIFY filename` |
| 141 | `POST /tenant/maintenance/restore-drills` | HTML form | 是 | `admin`；確認後 durable enqueue，導向 operation detail；不替換正式資料庫 |
| 142 | `POST /v1/operator/maintenance/restore-drill-preview` | JSON | 是，preview | `admin`；strict empty object，回 pinned backup identity、live expected、confirmation 與 digest |
| 143 | `POST /v1/operator/maintenance/restore-drills` | JSON | 是 | `admin`；durable async enqueue，fresh `202`／replay `200`，operation／receipt／audit 原子提交 |
| 144 | `GET /v1/operator/maintenance/restore-drills` | JSON | 讀取 | `view`；bounded newest-first durable operation ledger |
| 145 | `GET /v1/operator/maintenance/restore-drills/{id}` | JSON | 讀取 | `view`；safe operation detail，不回 run token、private reason 或 idempotency material |
| 146 | `GET /v1/operator/tickets` | JSON | 讀取 | `view`；固定 `[from,to]` Hub receive-time snapshot、1..30 天與 opaque provider filter；bounded/scrubbed provider、machine、agent、error evidence |
| 147 | `POST /v1/operator/verifiers/preview` | JSON | 是 | `admin`；純 preview，回 policy 與綁 kind／name／failure domain 的 `preview_digest`；只有 `fleet_peer_agent` 的 `grants_deployment_gate=true`；零列寫入 |
| 148 | `POST /v1/operator/verifiers` | JSON | 是 | `admin`；canonical；fresh `201` 只回一次 credential 明文，replay `200` 不含 credential 並回 `revoke_and_register` |
| 149 | `GET /v1/operator/verifiers` | JSON | 讀取 | `view`；active／revoked 計數與列數一致，沒有 credential 或 hash 欄位 |
| 150 | `GET /v1/operator/verifiers/{id}` | JSON | 讀取 | `view`；state 與 `revoked_at` 一致，`last_seen_at` 是 Hub 觀測到的寫入時間 |
| 151 | `POST /v1/operator/verifiers/{id}/revocation-preview` | JSON | 是 | `admin`；exact `{}`；固定影響：registry 列與既有證據都保留 |
| 152 | `POST /v1/operator/verifiers/{id}/revocations` | JSON | 是 | `admin`；revision CAS＋`Idempotency-Key`；憑證失效但列與證據保留，唯一 producer 的工作單轉 `producer_revoked` |
| 153 | `POST /v1/operator/verifiers/{id}/assignment-preview` | JSON | 是，preview | `operate`；exact `{"job_id":…}` 純讀；digest 綁兩邊識別與固定 policy（separation rule、kind-specific satisfied_by／gate、發單需終態、Hub 不下發指令），刻意不綁工作單狀態 |
| 154 | `POST /v1/operator/verifiers/{id}/assignments` | JSON | 是 | `operate`；preview digest＋逐字 `confirm_verifier_name`＋`Idempotency-Key`；派工列、receipt 與 audit 同 transaction；同域以 `409` 擋下。Fleet peer 要同一次派工後三條必要規則全到齊才算完成，其他 kind 一列即可 |
| 155 | `POST /jobs/{id}/verifier-assignment-preview` | HTML form | 是，preview | `operate`；工作單頁只列出 failure domain 不同的 active verifier；確認頁帶理由與 preview digest |
| 156 | `POST /jobs/{id}/verifier-assignments` | HTML form | 是 | `operate`；逐字 verifier 名稱確認交由 writer 在同一 transaction 比對；成功 303 回工作單頁，該頁即顯示待回報 |
| 157 | `GET /machines/configuration` | HTML | 讀取 | `view`；Devices > Configuration 盤面：已發佈原則、目前指派、每台的 effective settings、verdict 與最後回報時間
| 158 | `POST /machines/configuration/policy-preview` | HTML form | 是，preview | `admin`；純讀；回 current/next revision、canonical settings digest、preview digest 與影響機器數
| 159 | `POST /machines/configuration/policies` | HTML form | 是 | `admin`；typed policy-id 確認；同值重發不產生新 revision，`expected_revision` 不符回衝突
| 160 | `POST /machines/configuration/assignment-preview` | HTML form | 是，preview | `admin`；純讀；回目前生效的原則與指派後的值，原則或 revision 不存在回 `404`
| 161 | `POST /machines/configuration/assignments` | HTML form | 是 | `admin`；typed scope-id 確認；assignment、receipt 與 audit 同 transaction
| 162 | `GET /v1/operator/settings` | JSON | 讀取 | `view`；與 Web 盤面同一個 operator service；verdict 依 never_reported／unknown／mismatch／pending／applied 優先序取第一個成立者
| 163 | `POST /v1/operator/setting-policies/preview` | JSON | 是，preview | `admin`；零列寫入；`preview_digest` 綁 canonical settings
| 164 | `POST /v1/operator/setting-policies` | JSON | 是 | `admin`；fresh `201`、replay/unchanged `200`；policy row、receipt 與 audit 同 transaction
| 165 | `POST /v1/operator/setting-assignments/preview` | JSON | 是，preview | `admin`；零列寫入；回這個範圍涵蓋的機器數
| 166 | `POST /v1/operator/setting-assignments` | JSON | 是 | `admin`；scope 只接受 machine（須存在且未退役）或 channel；同 digest 不產生新 assignment revision
| 167 | `GET /machines/compliance` | HTML | 讀取 | `view`；Devices > 合規性 盤面：四個判決計數、已發佈原則與它們不符合時會做什麼、目前指派，以及每台的判決、推出它的每一條規則結果，與動作現在做到哪一步（未觸發／寬限中／生效中）；有原則帶動作時多一行被停發工作單的台數
| 168 | `POST /machines/compliance/policy-preview` | HTML form | 是，preview | `admin`；純讀；規則來自一個規則種類一列的 checkbox，動作也是一種一列（checkbox ＋寬限秒數），重複規則或重複動作在這個平面表達不出來
| 169 | `POST /machines/compliance/policies` | HTML form | 是 | `admin`；typed policy-id 確認；同一組規則與動作換順序寫仍是同一份，不產生新 revision；確認頁無條件帶回每個動作的寬限秒數，因為 0 是「判定不符合就立即生效」而不是沒填
| 170 | `POST /machines/compliance/assignment-preview` | HTML form | 是，preview | `admin`；純讀；回目前生效的原則與指派後的規則與動作，原則或 revision 不存在回 `404`
| 171 | `POST /machines/compliance/assignments` | HTML form | 是 | `admin`；typed scope-id 確認；assignment、receipt 與 audit 同 transaction
| 172 | `GET /v1/operator/compliance` | JSON | 讀取 | `view`；判決與動作狀態現算不落表，回應帶判決時間；每台連同每一條規則的 pass／fail／unmeasured 與每個動作的狀態一起回，另回被停發工作單的台數
| 173 | `POST /v1/operator/compliance-policies/preview` | JSON | 是，preview | `admin`；零列寫入；`preview_digest` 綁 canonical rules
| 174 | `POST /v1/operator/compliance-policies` | JSON | 是 | `admin`；fresh `201`、replay/unchanged `200`；policy row、receipt 與 audit 同 transaction
| 175 | `POST /v1/operator/compliance-assignments/preview` | JSON | 是，preview | `admin`；零列寫入；回這個範圍涵蓋的機器數
| 176 | `POST /v1/operator/compliance-assignments` | JSON | 是 | `admin`；scope 只接受 machine（須存在且未退役）或 channel；同 digest 不產生新 assignment revision
| 177 | `GET /v1/operator/machines/{id}/actions` | JSON | 讀取 | `view`；`schema_version=9` 的裝置動作目錄。每個動作帶一個封閉的 `surface`（`operator-api`／`web`）；`web` 的動作沒有 operator API 路徑，`method`／`path` 缺席而不是填一條做不到那件事的路徑。十四個具名動作中 retire／restore 只出現會改變狀態的一個方向，因此這台的指派使用者在 Linux 機器上最多十三列，其他人最多十二列。只有身分衝突裝置的管理員看得到 `identity_accept`。裝置最新一次 check-in 表明它的 agent 能依要求同步之前，同步裝置資料以 `device_sync_capability_unconfirmed` 擋住；表明它的 agent 能收集診斷之前，收集診斷以 `diagnostics_capability_unconfirmed` 擋住。未兌換的註冊票過期後，撤銷動作會以 `enrollment_token_expired` 標示為不可用。`connect` 與 `open_terminal` 是兩個 `surface=web` 的動作，`open_terminal` 只出現給這台機器的指派使用者，而且只出現在 Linux 機器上；每個動作的可用與否直接取自守住它寫入路徑的 preview/read contract，目錄不自己再判一次；重新命名與編輯名冊備註對 active／retired 都可用，輸入由各自專用 preview 判；只列出 principal 握有 capability 的動作
| 178 | `GET /reports` | HTML | 讀取 | `view`；報告落地頁。未設定通知目的地時，每日報告會標示傳送已關閉，可前往 `/reports/daily` 預覽內容並查看啟動設定。每一份報告在點進去之前就說出自己回答什麼、範圍多大、看得到多遠、能不能整份匯出；「看得到多遠」取現行保留期與該報告單次讀取上限的較小者；只有在範圍裡完整的報告才給匯出連結
| 179 | `GET /v1/operator/reports` | JSON | 讀取 | `view`；同一份報告清單的 canonical DTO；不接受任何 query parameter
| 180 | `GET /machines/{id}/timeline` | HTML | 讀取 | `view`；單機事件時間軸。名冊、健康判定、工作單與操作員動作由新到舊排成一條，每一列都來自那一頁自己在用的讀取器；每個來源各自交代讀到幾列與有沒有讀完。期間選單與套用都保留指定的 1 至 30 天（預設 7 天）。一天的摘要以「1 天內共」開頭。操作員動作未讀完時可連至同一裝置、同一期間的稽核記錄
| 181 | `GET /machines/{id}/timeline.csv` | CSV | 讀取／下載 | `view`；匯出所選期間的事件，每個未讀完的來源在檔尾各加一列 `incomplete` 與英文提示，操作員動作另附稽核記錄路徑。檔名包含裝置 ID。沿用票證匯出的 CSV 契約（BOM、UTC RFC 3339 奈秒時間、逐格試算表公式防護）
| 182 | `GET /v1/operator/machines/{id}/timeline` | JSON | 讀取 | `view`；同一條時間軸的 canonical DTO；窗的兩端取整秒以對齊稽核的時間篩選，只接受 `days`
| 183 | `GET /tenant/data` | HTML | 讀取 | `view`；20 類資料涵蓋 70 張存有裝置資料的表，其中 10 類會按時間清除部分或全部資料。各類列出內容、來源、自由文字、保留期、退役後的影響和查看頁面。AI 用量、磁碟清理和迴圈會分別列出不同紀錄的保留期。
| 184 | `GET /machines/{id}/data` | HTML | 讀取 | `view` 可查看單機列數，包含錯誤紀錄與每小時的超額統計。只有單一保留期的類別才列出清除界線。沒有時間的列照樣計數，不影響最舊與最新時間。
| 185 | `GET /machines/{id}/data.csv` | CSV | 讀取／下載 | `view`；匯出的就是畫面上那些類，一類不多一類不少；走與票證、時間軸同一份 CSV 契約（BOM、UTC RFC 3339 奈秒時間、逐格試算表公式防護）
| 186 | `GET /v1/operator/data-disclosure` | JSON | 讀取 | `view`；`schema_version=1` 的揭露面 canonical DTO；不接受任何 query parameter
| 187 | `GET /v1/operator/machines/{id}/data` | JSON | 讀取 | `view`；同一份單機留存量的 canonical DTO；不接受任何 query parameter
| 188 | `GET /reports/enrollment` | HTML | 讀取 | `view`；註冊報告。說好要納管的機器來了沒有；名冊每一列剛好落在一個階段（已納管／拿了憑證沒回來／等它來／票過期沒用／沒有票可以用／已退役），各自附「這是什麼」與「下一步」；還沒到的排在最上面，等最久的排最前面；不接受任何 query parameter
| 189 | `GET /reports/enrollment.csv` | CSV | 讀取／下載 | `view`；匯出的就是畫面上那些列，一列不多一列不少；走與票證、時間軸、資料揭露同一份 CSV 契約（BOM、UTC RFC 3339 奈秒時間、逐格試算表公式防護）
| 190 | `GET /v1/operator/enrollment-report` | JSON | 讀取 | `view`；`schema_version=1` 的註冊報告 canonical DTO；不接受任何 query parameter；名冊超過 2,000 列時拒絕回一份少算的分母
| 191 | `POST /machines/enrollment/limit-preview` | HTML | 是 | `admin`；改註冊上限的 review 頁。現在的上限、要改成什麼、名冊上幾台三張卡一起講；空白的台數欄位拒收，不讀成 0；比目前台數小的上限明說它退役不了任何一台
| 192 | `POST /machines/enrollment/limits` | HTML | 是 | `admin`；confirm。要求 preview digest、`expected_revision` 與 idempotency key；取消上限走同一條路，並記下是誰取消的
| 193 | `GET /v1/operator/enrollment-limit` | JSON | 讀取 | `view`；`schema_version=1` 的註冊上限 canonical DTO；算的台數與註冊報告的分母共用同一條 SQL 判準；沒有設上限回「沒有上限」而不是上限 0；不接受任何 query parameter
| 194 | `POST /v1/operator/enrollment-limit/preview` | JSON | 是 | `admin`；純 preview，驗 0..10000 台；digest 綁「要改成什麼」，不綁「現在有幾台」
| 195 | `POST /v1/operator/enrollment-limit` | JSON | 是 | `admin`；fresh/replay 均回 `200`；preview 過期回 `412`，開票撞上限回 `409`；replay 回的是今天的上限，不是當時改成什麼
| 196 | `GET /reports/software` | HTML | 讀取 | `view`；軟體清查。摘要另計沒有回報版本的工具，包含已安裝但讀不到版號的工具。機隊上裝了什麼、各是哪一版、哪幾台沒有，以及那個版號講的是不是正在跑的那一份；每一台每一個工具一格，六種互斥且窮盡的狀態（跟機隊裡最新的一樣／比機隊裡最新的舊／比不出來／裝了問不到版號／這台上沒有／沒回報過）各自附「這是什麼」與「下一步」；裝著東西的那幾格再帶第二個軸（量的就是跑的／正在跑的是另一個檔案／正在跑的那個檔案已經不在磁碟上／有 process 在跑它但說不出跑的是哪一個／process 偵測沒有跑到底／沒有找到在跑它的 process／這一筆觀測沒有講 process 的事）與它講的那兩個檔案，「正在跑的是另一個檔案」與「已經不在磁碟上」那幾格單獨列一節排在版號不一致前面；「最新」指的是機隊裡看到的最新版，那句限制留在畫面上；不接受任何 query parameter
| 197 | `GET /reports/software.csv` | CSV | 讀取／下載 | `view`；一列是「一台機器 × 一個工具」，一格不多一格不少，15 欄含「Version source」「File the version was measured on」「Running file」；走與票證、時間軸、資料揭露、註冊報告同一份 CSV 契約（BOM、UTC RFC 3339 奈秒時間、逐格試算表公式防護）
| 198 | `GET /v1/operator/software-report` | JSON | 讀取 | `view`；`schema_version=2` 的軟體清查 canonical DTO（`runtime`／`misattributed`／`runtime_states`；加欄位就要把版號 +1，strict decoder 對不認得的欄位整份拒收）；不接受任何 query parameter；分母超過 2,000 台或回報超過 200 個工具時拒絕回一份少算的清查
| 199 | `GET /reports/install` | HTML | 讀取 | `view`；每機安裝狀態。我叫哪幾台裝什麼、我在它們上面看到什麼；每一台每一個資源一格，十種互斥且窮盡的狀態（指派的跟看到的一樣／指派的比看到的新／指派的比看到的舊／比不出來／指派的那一筆沒講版號／裝了問不到版號／指派了這台上沒有／指派了看不到這個東西／指派了這台沒回報過／沒有被指派過）各自附「這是什麼」與「下一步」；「指派的」取 machine scope 與該台所在 channel scope 裡 revision 最大的那一筆，跟 agent 實際收到的是同一條規則；「指派的比看到的舊」不講成落後或失敗，那句「東西可以從指派以外的路徑裝上去」留在畫面上；這台回報說它上面有的那幾格再答「看到的那個版號量的是不是正在跑的那一份」（跟軟體清查同一份判準與同一組句子），量錯檔案的那幾格單獨一節排在「指派的跟看到的不一樣」前面、也標在資源 × 機器那張表的每一格上，摘要卡與報告那一行字都帶著那個數字；不接受任何 query parameter
| 200 | `GET /reports/install.csv` | CSV | 讀取／下載 | `view`；一列是「一台機器 × 一個資源」，一格不多一格不少；走與票證、時間軸、資料揭露、註冊報告、軟體清查同一份 CSV 契約（BOM、UTC RFC 3339 奈秒時間、逐格試算表公式防護）；`Version source`／`File the version was measured on`／`Running file` 三欄各自佔一欄，因為照 `Seen version` 排序的人只能從那兩欄看出這一列量錯了檔案
| 201 | `GET /v1/operator/install-report` | JSON | 讀取 | `view`；`schema_version=2` 的每機安裝狀態 canonical DTO（`misattributed`、`runtime_states`、每一列的 `runtime`、每一個資源的 `misattributed_on`）；不接受任何 query parameter；分母超過 2,000 台或超過 200 個資源時拒絕回一份少算的報告
| 202 | `GET /reports/profile` | HTML | 讀取 | `view`；發佈與指派。這份 profile 發佈了然後呢；每一個已發佈的 revision 四種狀態（有機器穿著／只有已退役的還穿著／已發佈到更新的版本／發佈了一台都沒指派），它點名的每一個（套件, 版本）四種狀態（指派過也看得到／指派過但沒一台回報／沒指派過但看得到／沒指派過也沒看到過）；「發佈了一台都沒指派」與「點名了一個這個 Hub 沒見過的版本」各自有自己的一節，不埋在大表裡；看得到的版號量在沒人跑的那份檔案上的格子另有一節，排在「一台都沒指派」前面，逐版表也列出其中幾台量錯；不接受任何 query parameter
| 203 | `GET /reports/profile.csv` | CSV | 讀取／下載 | `view`；一列是「一份已發佈的 revision × 它點名的一個套件版本」，一列不多一列不少——改成一台機器一列的話，一份一台都沒指派的 profile 在檔案裡一列都沒有；穿著它的機器擠在一格裡並標出已退役；`其中版號不是跑的那一份的台數` 獨立成欄，量錯檔案的機器仍算進看到幾台；走與票證、時間軸、註冊、軟體清查、安裝狀態同一條匯出管線（BOM、公式中和、UTC、那句限制當最後一欄）
| 204 | `GET /v1/operator/profile-report` | JSON | 讀取 | `view`；`schema_version=2` 的發佈與指派對照 canonical DTO；每一個已發佈的 profile revision 四種狀態，它點名的每一個（套件, 版本）四種狀態；每格的 `seen_misattributed_on` 是 `seen_on` 的子集，整份的 `seen_misattributed` 按格數計，兩者都不另造第五種狀態；有量錯檔案的那一格，下一步改成到每機安裝狀態核對執行檔與其版號；「指派過沒有」讀整條 `desired_state` 歷史，不是現行意圖；不接受任何 query parameter；分母超過 2,000 台或發佈超過 500 版時拒絕回一份少算的報告
| 205 | `POST /machines/{id}/display-name-preview` | HTML | 是，preview | `admin`；單機動作的重新命名 review。明列目前名稱、新名稱、immutable machine ID、名稱型 expectations 的 key 變更，以及 pending enrollment ticket 標籤是否一併更新；要求理由但不寫入
| 206 | `POST /machines/{id}/display-name` | HTML | 是 | `admin`；逐字確認目前名稱後經 canonical service 套用，成功仍以 machine ID 導回 detail；replay 不再次改名
| 207 | `POST /v1/operator/machines/{id}/display-name-preview` | JSON | 是，preview | `admin`；只讀、no-store；驗新名稱格式與跨名冊重複，digest 綁目前名稱與固定影響
| 208 | `PUT /v1/operator/machines/{id}/display-name` | JSON | 是 | `admin`；名冊名稱、未兌換 ticket 標籤、immutable receipt 與 audit 同 transaction；machine ID、agent credential、token/hash、hostname、channel 與 lifecycle 不變；stale preview `412`，確認缺失／不符 `428`，重複名稱 `409`
| 209 | `POST /machines/{id}/notes-preview` | HTML | 是，preview | `admin`；單機動作的名冊備註 review；顯示舊值、新值、理由與固定影響，要求理由但不寫入
| 210 | `POST /machines/{id}/notes` | HTML | 是 | `admin`；逐字確認目前 display name 後經 canonical service 套用；成功與 replay 都以 machine ID 導回動作區
| 211 | `POST /v1/operator/machines/{id}/notes-preview` | JSON | 是，preview | `admin`；只讀、no-store；空字串表示清除，其餘備註限 1000 bytes UTF-8 且不收邊界空白／digest 綁舊值與新值
| 212 | `PUT /v1/operator/machines/{id}/notes` | JSON | 是 | `admin`；備註 CAS、immutable receipt 與 audit 同 transaction；receipt/audit 不複製 free text；machine ID、機器設定與 agent 不變；stale preview `412`，preview 缺失／名稱不符 `428`
| 213 | `GET /v1/operator/daily-report` | JSON | 讀取 | `view`；`schema_version=1`；running Hub 以自己的 expectations、public URL 與還原演練章產生 exact notification body；1 秒至 30 天，預設 24 小時；不送出、不寫 notification receipt；`clawctl-hub report` 正常模式只走這條 API，明示 `--db` 才進 stopped-service fence
| 214 | `POST /preferences/navigation-language` | HTML form | 瀏覽器偏好 | `view` · 在 `en` 與 `zh-Hant` 間切換。同源表單各送出一個 `locale` 和長度受限的同站 `return_to`。GET 和 HEAD 頁面保留原網址。在預覽頁面切換語言會以 GET 返回原表單。操作結果或拒絕頁面會回到返回連結指向的頁面。切換要求無效時回傳 400，保留導覽並提供連結，返回通過驗證的頁面或 `/`。跨站 POST 回傳 `CROSS_ORIGIN_REQUEST`。選擇存於 HttpOnly、SameSite=Lax 的 cookie，不寫入資料庫或稽核記錄。沒有 cookie 時依 `Accept-Language` 選擇，預設為英文。 |
| 215 | `GET /v1/operator/machines/{id}/assigned-user` | JSON | 讀取 | `view`；使用者識別碼、登入名稱、版本與 `ETag` |
| 216 | `PUT /v1/operator/machines/{id}/assigned-user` | JSON | 是 | `admin`；核對 Tailnet 使用者名冊或啟用中的本機帳號、名稱確認、版本檢查、請求重放與稽核；`none` 取消指派 |
| 217 | `POST /machines/{id}/assigned-user-preview` | HTML form | 讀取／預覽 | `admin`；顯示目前與目標使用者，保留預期版本；要求輸入機器名稱 |
| 218 | `POST /machines/{id}/assigned-user` | HTML form | 是 | `admin`；套用指派或取消指派後回機器明細；來源不可用與空名冊分別顯示 |
| 219 | `GET /machines/{id}/terminals/{session}` | HTML | 讀取／輸入 | `operate`；這位操作員在這台機器上已開啟的終端，到達時顯示輸出並接受輸入。機器頁的「開啟終端」貼到列 204 |
| 220 | `POST /machines/{id}/terminals` | HTML | 是 | `operate`；機器頁的「開啟終端」貼到這裡，開啟這台機器的終端，成功後前往該終端頁；重送同一組開啟請求回到同一個終端 |
| 221 | `GET /machines/{id}/terminals/{session}/socket` | HTML | 讀取／輸入 | `operate`；終端連線。這位操作員的終端頁用這條連線收發這個工作階段的輸入與輸出。機器頁的「開啟終端」貼到列 204 |
| 222 | `POST /deployments/{id}/skip-failed-batch-preview` | HTML form | 是，preview | `operate`；單獨標示的 skip failed batch。空理由在進 review 前拒絕。digest 與 Continue 不同 |
| 223 | `POST /deployments/{id}/skip-failed-batch` | HTML form | 是 | `operate`；確認 channel。理由寫進稽核與 Hub event。失敗的工作單不重開。不能把最後一批收成 finished |
| 224 | `POST /v1/operator/deployments/{id}/skip-failed-batch-preview` | JSON | 是，preview | `operate`；與 HTML 同一份 eligibility。opened batch 沒有失敗終態，或沒有下一批，則不可執行 |
| 225 | `POST /v1/operator/deployments/{id}/skip-failed-batches` | JSON | 是 | `operate`；plain Continue 在失敗批次回 `DEPLOYMENT_CONTINUE_REFUSED`。MCP 不呼叫這條 |
| 226 | `GET /v1/operator/disk-clean/summaries` | JSON | 讀取 | `view`；已指派或已回報的 disk-clean 摘要。Hub 判決、過期、digest、disk_free_min_percent 與 attention。不接受 query |
| 227 | `GET /v1/operator/disk-clean/summaries/{id}` | JSON | 讀取 | `view`；單機。名冊沒有這台回 404。已註冊未指派仍回 stale |
| 228 | `POST /v1/operator/disk-clean/profile-preview` | JSON | 是，preview | `admin`；渲染 conf 與 digest，不寫 revision |
| 229 | `POST /v1/operator/disk-clean/profiles` | JSON | 是 | `admin`；expected_revision、preview_digest、Idempotency-Key。同一份 conf 不產生新 revision。fresh 201，replay 或 unchanged 200 |
| 230 | `POST /v1/operator/disk-clean/dry-run-preview` | JSON | 是，preview | `admin`；點名 dry-run 目標。blocker 不進 digest |
| 231 | `POST /v1/operator/disk-clean/dry-runs` | JSON | 是 | `admin`；每台一張可逆工作單。fresh 201，replay 200 |
| 232 | `POST /v1/operator/disk-clean/canary-preview` | JSON | 是，preview | `admin`；canary 恰好一台 |
| 233 | `POST /v1/operator/disk-clean/canaries` | JSON | 是 | `admin`；只開第一批。continue 之前不對其餘機器建立工作單 |
| 234 | `POST /v1/operator/disk-clean/continuation-preview` | JSON | 是，preview | `admin`；digest 含目前 state |
| 235 | `POST /v1/operator/disk-clean/continuations` | JSON | 是 | `admin`；paused 且 canary 成功後才打開其餘機器 |
| 236 | `POST /v1/operator/disk-clean/abandonment-preview` | JSON | 是，preview | `admin`；放棄不開新工作單 |
| 237 | `POST /v1/operator/disk-clean/abandonments` | JSON | 是 | `admin`；進行中的工作單還沒結束時拒絕。指派留著 |
| 238 | `POST /machines/{id}/keyed-installer` | download | Read / download | `admin`; verified Linux or macOS bootstrap plus Hub URL and one-time enrollment token; no redemption; no-store |

| 239 | `GET /account/security` | HTML | Read | `admin`; local sessions only; Tailscale principals receive 404 |
| 240 | `POST /account/security/totp/begin` | HTML | Mutation | `admin`; local sessions only; Tailscale principals receive 404 |
| 241 | `POST /account/security/totp/confirm` | HTML | Mutation | `admin`; local sessions only; Tailscale principals receive 404 |
| 242 | `POST /account/security/totp/disable` | HTML | Mutation | `admin`; local sessions only; Tailscale principals receive 404 |
| 243 | `POST /account/security/password` | HTML | Mutation | `admin`; local sessions only; Tailscale principals receive 404 |
| 244 | `POST /account/security/recovery-codes/regenerate` | HTML | Mutation | `admin`; local sessions only; password plus authenticator required; replaces ten codes, shown once; shared lockout and audit without codes; host alternative `regenerate-recovery-codes` |
| 245 | `GET /account/users` | HTML | Read | `admin`; active local session only; password and current TOTP for mutations |
| 246 | `POST /account/users/create` | HTML | Mutation | `admin`; active local session only; password and current TOTP for mutations |
| 247 | `POST /account/users/disable` | HTML | Mutation | `admin`; active local session only; password and current TOTP for mutations |
| 248 | `POST /account/users/enable` | HTML | Mutation | `admin`; active local session only; password and current TOTP for mutations |
| 249 | `POST /account/users/email` | HTML | Mutation | `admin`; active local session only; password and current TOTP for mutations |
| 250 | `POST /account/users/rename` | HTML | Mutation | `admin`; active local session only; password and current TOTP for mutations |
| 251 | `GET /v1/operator/script-catalog` | JSON | Read | `view`; embedded catalog metadata and closed args schema |
| 252 | `POST /v1/operator/script-runs/preview` | JSON | Preview | `operate` for read scripts; validated explicit targets and audit |
| 253 | `POST /v1/operator/script-runs` | JSON | Mutation | Matching preview digest, idempotency key; atomic catalog job fanout and audit |
| 254 | `GET /v1/operator/schedules` | JSON | Read | `view`; bounded schedule list with revision, next run, pause reason and last jobs |
| 255 | `GET /v1/operator/schedules/{id}` | JSON | Read | `view`; stored schedule configuration and run metadata |
| 256 | `POST /v1/operator/schedules/{operation}/{phase}` | JSON | Preview / Mutation | `operate` for read scripts, `admin` for write scripts; `upsert` / `set-enabled`, `preview` / `apply`; apply binds preview digest, expected revision and idempotency key; returns the next five runs |
| 257 | `POST /v1/operator/schedules/{id}/run-now` | JSON | Mutation | `operate` for read scripts, `admin` for write scripts; required Idempotency-Key, saved job-ID replay, approved hash and overlap guard |
| 258 | `GET /v1/operator/jobs-summary` | JSON | 讀取 | `view`; bounded supervision counts, latency and Hub threshold flags |
| 259 | `GET /v1/operator/approvals-summary` | JSON | 讀取 | `view`; observed approvals; disk_ops ledger counts/oldest pending age; legacy unpersisted preview metrics remain null |
| 260 | `GET /v1/operator/hub-status` | JSON | 讀取 | `view`; uptime, storage sizes, restore evidence and machine coverage; no paths or secrets |

| 261 | `GET /account/service-tokens` | HTML | Admin | Local human session and MFA; service token management |
| 262 | `POST /account/service-tokens/create` | HTML | Admin | Local human session and MFA; service token management |
| 263 | `POST /account/service-tokens/revoke` | HTML | Admin | Local human session and MFA; service token management |
| 264 | `GET /v1/operator/service-tokens/self` | JSON | Read | Service token only; own metadata, no allowlist requirement |
| 265 | `POST /v1/operator/service-tokens/rotate` | JSON | Yes | Service token only; newest chain token; 10-minute overlap |
| 266 | `GET /v1/operator/disk-ops/policies` | JSON | Read | Human view; immutable disk policy history; paths included, token-ineligible |
| 267 | `GET /v1/operator/disk-ops/policies/{id}` | JSON | Read | Human view; latest revision; token-ineligible |
| 268 | `POST /v1/operator/disk-ops/policies/preview` | JSON | Preview / Mutation | Human admin; normalized policy/revision/digest/30-minute expiry |
| 269 | `POST /v1/operator/disk-ops/policies` | JSON | Preview / Mutation | Human admin; default-off flag, preview binding, idempotency and atomic audit |
| 270 | `GET /v1/operator/disk-ops/approvals` | JSON | Read | View; path-free ledger, exact view-token allowlist eligible |
| 271 | `GET /tenant/disk-policies` | HTML | Read | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 272 | `GET /tenant/disk-policies/{id}` | HTML | Read | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 273 | `POST /tenant/disk-policies/preview` | HTML | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 274 | `POST /tenant/disk-policies/apply` | HTML | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 275 | `GET /tenant/approvals` | HTML | Read | Human view; state/machine/operation filters; decisions visible to admins only |
| 276 | `POST /tenant/approvals/preview` | HTML | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 277 | `POST /tenant/approvals/apply` | HTML | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 278 | `POST /v1/operator/disk-ops/approvals/{id}/decision/preview` | JSON | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 279 | `POST /v1/operator/disk-ops/approvals/{id}/decision` | JSON | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |

| 280 | `GET /v1/operator/disk-ops/status/{machine_id}` | JSON | Read | Human view; path-bearing status; token-ineligible |
| 281 | `GET /machines/{id}/disk` | HTML | Read | Human view; status, previews, safe cleanup and schedules |
| 282 | `POST /machines/{id}/disk/actions` | HTML | Preview / Mutation | Human admin; CSRF, preview binding, apply reauthentication and audit |

The inventory excludes six public account routes; API-SURFACE includes them.

HTML/BFF handlers 見 `internal/web/web.go`、`internal/web/actions.go`、
`internal/web/terminal_open.go`、
`internal/web/verifier_assignment_actions.go`、`internal/web/assigned_user.go`；
終端連線見 `cmd/clawctl-hub/operator_terminal_socket.go`；
216 條 operator JSON 路由（Secrets 狀態由 `internal/web/secrets.go` 提供）見 `cmd/clawctl-hub/operator_api.go`、`cmd/clawctl-hub/operator_disk_clean_api.go`、
`cmd/clawctl-hub/operator_assigned_user_api.go`、
`cmd/clawctl-hub/operator_deployment_api.go`、`cmd/clawctl-hub/operator_artifact_api.go`、
`cmd/clawctl-hub/operator_artifact_fetch_api.go`、`cmd/clawctl-hub/operator_update_api.go` 與
`cmd/clawctl-hub/operator_audit_api.go`、`cmd/clawctl-hub/operator_change_api.go`、
`cmd/clawctl-hub/operator_machine_lifecycle_api.go`、`cmd/clawctl-hub/operator_diagnostic_api.go`、
`cmd/clawctl-hub/operator_ticket_api.go`、`cmd/clawctl-hub/operator_report_api.go`、
`cmd/clawctl-hub/operator_enrollment_limit_api.go`、
`cmd/clawctl-hub/operator_machine_rename_api.go`、
`cmd/clawctl-hub/operator_catalog_api.go`、`cmd/clawctl-hub/operator_retention_api.go`、
`cmd/clawctl-hub/operator_restore_drill_api.go`、
`cmd/clawctl-hub/operator_verification_assignment_api.go`，共用
domain service 見 `internal/operator/`。

| 283 | `GET /v1/operator/disk-ops/reports` | operator.DiskReports | 否 | View; finalized summaries, no private paths |
| 284 | `GET /v1/operator/disk-ops/reports/{id}` | operator.DiskReport | 否 | View; cursor/limit <=100; sanitized display paths |
| 285 | `GET /disk-reports/{id}` | operator.DiskReportHuman | 否 | Human viewer; admin may see full paths; exact human decisions, quarantine and restore available |
| 286 | `POST /v1/operator/disk-ops/actions/preview` | JSON | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 287 | `POST /v1/operator/disk-ops/actions/decide` | JSON | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 288 | `GET /v1/operator/disk-ops/quarantine/{machine_id}` | JSON | 讀取 | P2-04 human-only quarantine / restore |
| 289 | `POST /v1/operator/disk-ops/restores/preview` | JSON | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 290 | `POST /v1/operator/disk-ops/restores` | JSON | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 291 | `POST /disk-reports/{id}/actions` | HTML form | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 292 | `POST /disk-actions/apply` | HTML form | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 293 | `GET /machines/{id}/quarantine` | HTML | 讀取 | P2-04 human-only quarantine / restore |
| 294 | `POST /machines/{id}/quarantine/restore` | HTML form | Human admin + fresh reauth | P2-04 human-only quarantine / restore |

| 295 | `GET /v1/operator/disk-ops/alerts` | JSON | No | P2-05; exact view permission; shared operator service and audited human mutations |
| 296 | `GET /v1/operator/disk-ops/ownership/{machine_id}/{scope}` | JSON | No | P2-05; exact view permission; shared operator service and audited human mutations |
| 297 | `POST /v1/operator/disk-ops/ownership/preview` | JSON | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 298 | `POST /v1/operator/disk-ops/ownership` | JSON | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 299 | `POST /v1/operator/disk-ops/alerts/ack/preview` | JSON | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 300 | `POST /v1/operator/disk-ops/alerts/ack` | JSON | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 301 | `GET /tenant/disk-alerts` | HTML | No | P2-05; exact view permission; shared operator service and audited human mutations |
| 302 | `POST /tenant/disk-alerts/ack/preview` | HTML | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 303 | `POST /tenant/disk-alerts/ack` | HTML | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 304 | `POST /machines/{id}/disk/ownership` | HTML | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 305 | `GET /tenant/schedules` | HTML | 否 | `view`；schedule list |
| 306 | `GET /tenant/schedules/new` | HTML | 否 | `operate`；new schedule form |
| 307 | `GET /tenant/schedules/{id}` | HTML | 否 | `view`；schedule detail |
| 308 | `GET /tenant/schedules/{id}/edit` | HTML | 否 | `operate`；edit schedule form |
| 309 | `POST /tenant/schedules/preview` | HTML | 是，preview | `operate`；upsert/set-enabled preview; write catalog scripts require admin |
| 310 | `POST /tenant/schedules/apply` | HTML | 是 | `operate`；digest-bound, idempotent upsert/set-enabled apply; write catalog scripts require admin |
| 311 | `POST /tenant/schedules/{id}/run-now` | HTML | 是 | `operate`；idempotent manual run; write catalog scripts require admin |
| 312 | `GET /secrets` | HTML | 讀取 | `admin`；read-only secret reference status; never values |
| 313 | `GET /v1/operator/secrets` | JSON | 讀取 | `admin`；name/ref/status only; never values |
| 314 | `GET /channels` | HTML | 讀取 | `view`；channel health and metadata bindings |
| 315 | `GET /v1/operator/channels` | JSON | 讀取 | `view`；safe channel inventory |
| 316 | `POST /channels/{operation}` | HTML | 寫入 | `admin`；save/remove/test/bind/unbind; audited and same-origin |
| 317 | `POST /secrets/test` | HTML form | 寫入 | `admin`；configured ref test fetch; audited and same-origin; status only |
| 318 | `POST /account/service-tokens/routes` | HTML form | Human admin + fresh MFA | Exact manifest route edits; per-route old-to-new audit diff |
| 319 | `GET /attention/loops` | HTML | 讀取 | `view`；loop episode list, policy, coverage and actionable empty state |
| 320 | `POST /attention/loops` | HTML form | 寫入 | `admin`；policy update and acknowledge/resolve actions |
| 321 | `GET /v1/operator/loops` | JSON | 讀取 | `view`；bounded agent-reported loop evidence; optional machine filter |
| 322 | `GET /tenant/certificates` | HTML | 是 | View; TLS evidence, empty state and next actions |
| 323 | `POST /tenant/certificates` | HTML form | 是 | Hub 會稽核管理員對憑證監控的變更與探測請求。拒絕時保留導覽，並提供返回「憑證」的連結。權限不足回傳 403，表單、天數或操作錯誤回傳 400 |
| 324 | `GET /v1/operator/certificates` | JSON | 是 | View; sorted certificate inventory |
| 325 | `GET /v1/operator/certificates/{id}` | JSON | 是 | View; certificate configuration and latest evidence |
| 326 | `POST /v1/operator/certificates` | JSON | 是 | Human Admin; create certificate monitor |
| 327 | `PUT /v1/operator/certificates/{id}` | JSON | 是 | Human Admin; revision-checked configuration replacement |
| 328 | `DELETE /v1/operator/certificates/{id}` | JSON | 是 | Human Admin; revision-checked removal |
| 329 | `POST /v1/operator/certificates/{id}/probe` | JSON | 是 | Human Admin; revision-checked queued probe |
| 330 | `GET /v1/operator/machines/{id}/oom-kills` | JSON | Read | `view`; recent typed OOM attribution; machine detail UI and MCP |
| 331 | `GET /readiness` | HTML | Read | View; grouped Needs you / Fixing itself / Done, fleet defaults and next actions |
| 332 | `POST /readiness` | HTML | Yes | Human Admin; configure machine targets or audited fleet defaults |
| 333 | `GET /v1/operator/machines/{id}/readiness` | JSON | Read | View; same checklist as UI and MCP |
| 334 | `GET /v1/operator/machines/{id}/safe` | JSON | Read | `view`; opt-in service-token route and MCP `machine_safe_detail`; recursive secret-shape/high-entropy scrub with counts and flags; machine detail Bot view renders the same projection; excluded from Hermes defaults |
| 335 | `GET /machines/join` | HTML | 讀取 | 檢視核准狀態、安裝程式最後聯絡時間與兩種 Linux 加入指令，額滿時改顯示最早到期時間 |
| 336 | `POST /machines/join/decide` | HTML form | 是 | 人類管理員須通過近期 MFA 驗證。只核准安裝程式在最近 30 秒內曾聯絡的請求，可拒絕未填名稱的請求 |
| 337 | `GET /v1/operator/joins` | JSON | 讀取 | 檢視 `last_contact_at` 和 `installer_waiting`，也可用 MCP `join_requests_list` 或 `clawctl-hub joins --json` |
| 338 | `GET /machines/host-profile` | HTML | Read | View; Linux host setup profile and status |
| 339 | `POST /machines/host-profile` | HTML form | Yes | Human Admin; audited fleet host profile |
| 340 | `GET /v1/operator/host-profile` | JSON | Read | View; same profile and host reports; MCP `host_profile_get` |
| 341 | `POST /machines/{id}/disks/approve` | HTML form | Yes | Human Admin + fresh MFA; single-use new disk setup, atomic audit |
| 342 | `POST /machines/{id}/disks/cancel` | HTML form | Yes | Human Admin + fresh MFA; pending jobs only, atomic audit |
| 343 | `GET /v1/operator/machines/{id}/disks` | JSON | Read | View; machine disk facts and setup results; read-only MCP `machine_disks` |
| 344 | `GET /signins` | HTML | Yes | View; fleet sign-in status and login panels |
| 345 | `GET /v1/operator/signins` | JSON | Yes | View。只提供中繼資料，不含登入網址或代碼。儲存的登入無效時，主機狀態為 `saved_signin_invalid`。未安裝 CLI 但已儲存的登入資訊需要處理時，`saved_signin_issue` 會標示原因，並計入 `needs`。 |
| 346 | `POST /signins/start` | HTML form | Yes | Admin + fresh MFA + CSRF; start one or several logins |
| 347 | `POST /signins/{session}/code` | HTML form | Yes | Admin + fresh MFA + CSRF; code delivered once from memory |
| 348 | `POST /signins/{session}/cancel` | HTML form | Yes | Admin + fresh MFA + CSRF; cancel login |
| 349 | `POST /signins/notifications` | HTML form | Yes | Admin + fresh MFA + CSRF; optional channel notification |
| 350 | `GET /checks` | HTML | 讀取 | `view`；機隊唯讀檢查結果。若連結指定的裝置無法執行檢查，操作員須自行選擇裝置 |
| 351 | `POST /checks/schedules/preview` | HTML form | 預覽 | `operate`；目標裝置名稱與短識別碼、五個停用排程和以頁面語言顯示的原因。目標裝置無法執行檢查時回傳 HTTP 400 |
| 352 | `GET /v1/operator/offline-alert-settings` | JSON | Read | `view`; No-store threshold and revision |
| 353 | `POST /v1/operator/offline-alert-settings/preview` | JSON | Yes | `admin`; Read-only threshold preview and digest |
| 354 | `POST /v1/operator/offline-alert-settings` | JSON | Yes | `admin`; Revision, digest, confirmation, idempotency and audit |
| 355 | `GET /tenant/offline-alerts` | HTML | Read | `view`; Current threshold and notification rules |
| 356 | `POST /tenant/offline-alerts/preview` | HTML form | Yes | `admin`; Review current and proposed threshold |
| 357 | `POST /tenant/offline-alerts/apply` | HTML form | Yes | `admin`; Canonical confirmed apply |
| 358 | `POST /machines/{id}/execution-policy/preview` | HTML form | Yes, preview | Human admin; audited profile preview |
| 359 | `POST /machines/{id}/execution-policy/apply` | HTML form | Yes | Human admin + fresh MFA; exact preview, revision, reason, confirmation and request key |
| 360 | `POST /v1/operator/schedule-jobs/{id}/cancel` | JSON | Yes | `admin` (or operator-admin service token); cancels one scheduled job that is still `not_started` and never claimed; required reason and Idempotency-Key, receipt replay and audit |
| 361 | `GET /v1/operator/stale-machines` | JSON | 讀取 | `view`；未完成註冊且從未回報的名冊候選，每頁最多 100 筆，live keyset `cursor`；MCP `stale_machines_list` |
| 362 | `POST /v1/operator/machine-profiles/default-preview` | JSON | 是，preview | `admin`；Default AI CLIs：每個 package 取 Store 最高版本 artifact，回 manifests、缺少的 packages、三份 per-OS profiles 與 preview digest |
| 363 | `POST /v1/operator/machine-profiles/defaults` | JSON | 是 | `admin`；typed `default-ai-clis` 與 digest confirmation，逐一 reviewed publish manifests 與 profiles，衍生子步驟 key、receipt 與 audit；fresh `201`、already-published/replay `200` |
| 364 | `POST /apps/profiles/default-preview` | HTML form | 是，preview | `admin`；Default AI CLIs review：packages、缺少的 artifacts、每個 OS 的 profile revision |
| 365 | `POST /apps/profiles/default` | HTML form | 是 | `admin`；typed `default-ai-clis` confirm；結果頁列出已發布 profiles 並連到 Assignments |
| 366 | `GET /tenant/disk-clean` | HTML | 讀取 | `view`；每個 scope 最新的 revision、目標與 dry-run 證據，以及最新 50 個 rollout（以下一次 reconcile 會給的狀態顯示）。讀取不寫入；admin 另有發布、dry-run、canary 表單，以及每個可繼續或放棄的 rollout 的動作 |
| 367 | `POST /tenant/disk-clean/profile-preview` | HTML form | 是，preview | `admin`；渲染 conf，凍結 preview digest 與一把 idempotency key，不寫 revision |
| 368 | `POST /tenant/disk-clean/profiles` | HTML form | 是 | `admin`；沿用預覽的 digest、expected revision 與 key。replay 回原結果，同一份 conf 不產生新 revision |
| 369 | `POST /tenant/disk-clean/dry-run-preview` | HTML form | 是，preview | `admin`；點名目標，列出每台 blocker。有 blocker 不給確認按鈕 |
| 370 | `POST /tenant/disk-clean/dry-runs` | HTML form | 是 | `admin`；每台一張可逆工作單 |
| 371 | `GET /tenant/verifiers` | HTML | 讀取 | `view`；verifier 名冊、有效／已撤銷計數；`admin` 另見註冊表單 |
| 372 | `GET /tenant/verifiers/{id}` | HTML | 讀取 | `view`；單一 verifier 的種類、故障域、報告數與是否計入 stable；`admin` 對有效者另見撤銷表單 |
| 373 | `POST /tenant/verifiers/preview` | HTML form | 是，preview | `admin`；必填理由；呼叫 `PreviewVerifier`，凍結 digest 與一把 request key |
| 374 | `POST /tenant/verifiers` | HTML form | 是 | `admin`；`RegisterVerifier`；fresh 只在這一頁顯示一次 bearer（`no-store`），replay 不含 bearer 並給撤銷後重新註冊的步驟 |
| 375 | `POST /tenant/verifiers/{id}/revocation-preview` | HTML form | 是，preview | `admin`；必填理由；列出保留的報告數與只靠這個 verifier 的工作單數 |
| 376 | `POST /tenant/verifiers/{id}/revocations` | HTML form | 是 | `admin`；逐字輸入名稱、revision CAS、digest 與 request key；replay 回原結果 |
| 377 | `POST /tenant/disk-clean/canary-preview` | HTML form | 是，preview | `admin`；canary 只能從已通過 dry-run 的機器選，恰好一台；其餘點名機器等 continue。列出每台 blocker，有 blocker 不給確認按鈕 |
| 378 | `POST /tenant/disk-clean/canaries` | HTML form | 是 | `admin`；逐字輸入 scope ID，沿用預覽的 digest 與 key；只對 canary 建立工作單，replay 回原結果 |
| 379 | `POST /tenant/disk-clean/rollouts/{id}/continuation-preview` | HTML form | 是，preview | `admin`；必填理由；只在 canary 成功且暫停時給確認頁，列出接著執行的機器數 |
| 380 | `POST /tenant/disk-clean/rollouts/{id}/continuations` | HTML form | 是 | `admin`；逐字輸入 rollout ID、expected control revision／opened batch、digest 與 key；打開其餘機器，沒有其餘機器則完成 |
| 381 | `POST /tenant/disk-clean/rollouts/{id}/abandonment-preview` | HTML form | 是，preview | `admin`；必填理由；工作單都結束後才給確認頁，列出已執行的機器與不會再執行的等待機器 |
| 382 | `POST /tenant/disk-clean/rollouts/{id}/abandonments` | HTML form | 是 | `admin`；逐字輸入 rollout ID、expected control revision／opened batch、digest 與 key；不再開工作單，指派留著 |
| 383 | `GET /v1/operator/openapi.json` | JSON | 讀取 | `view`；service-token eligible；回 [OpenAPI 3.1 描述](openapi/operator-v1.json)本身，涵蓋每一條 operator JSON route、共用錯誤 envelope 與兩種 security scheme；文件由 route 表產生，parity test 對 router 檢查；不接受任何 query parameter |
| 385 | `GET /v1/operator/machines/{id}/credential` | JSON | Read | `view`; Agent credential state, when it was issued, last rotated or revoked, and whether the Agent can rotate; never a credential or hash |
| 386 | `POST /v1/operator/machines/{id}/credential-rotation-preview` | JSON | Yes, preview | `admin`; refuses a revoked, retired or already-rotating machine; digest binds the credential state |
| 387 | `POST /v1/operator/machines/{id}/credential-rotations` | JSON | Yes | `admin`; reason, digest and Idempotency-Key; fresh `201`, replay `200`; audit in the same transaction; an Agent that cannot rotate leaves the rotation waiting |
| 388 | `POST /v1/operator/machines/{id}/credential-revocation-preview` | JSON | Yes, preview | `admin`; refuses a machine with no working credential; retired machines can still be revoked |
| 389 | `POST /v1/operator/machines/{id}/credential-revocations` | JSON | Yes | `admin`; typed display name (`428` on mismatch), reason, digest and Idempotency-Key; refuses the Agent at once; registry row and history stay |
| 390 | `POST /machines/{id}/credential-rotation-preview` | HTML form | Yes, preview | `admin`; required reason; review page with the overlap and the old-Agent warning |
| 391 | `POST /machines/{id}/credential-rotations` | HTML form | Yes | `admin`; carries the preview digest and request key; redirects to the machine's credential panel |
| 392 | `POST /machines/{id}/credential-revocation-preview` | HTML form | Yes, preview | `admin`; required reason; review page asks for the display name |
| 393 | `POST /machines/{id}/credential-revocations` | HTML form | Yes | `admin`; typed display name, digest and request key; the machine page then shows "Credential revoked" |
| 394 | `POST /v1/operator/packages/{id}/removal-preview` | JSON | 是，預覽 | 預覽移除套件。 |
| 395 | `POST /v1/operator/packages/{id}/removals` | JSON | 是 | 提交移除套件工作。 |
| 396 | `POST /apps/packages/{id}/removal-preview` | HTML form | 是，預覽 | 預覽移除套件。 |
| 397 | `POST /apps/packages/{id}/removals` | HTML form | 是 | 移除套件。 |
| 398 | `POST /channels/test` | HTML form | Write | 測試通知管道。 |
| 399 | `POST /machines/{id}/device-sync-preview` | HTML form | 是，預覽 | 預覽裝置同步。 |
| 400 | `POST /machines/{id}/device-sync-jobs` | HTML form | 是 | 排入裝置同步。 |
| 401 | `POST /v1/operator/machines/{id}/device-sync-preview` | JSON | 是，預覽 | 預覽裝置同步。 |
| 402 | `POST /v1/operator/machines/{id}/device-sync-jobs` | JSON | 是 | 排入裝置同步。 |
| 403 | `POST /machines/{id}/collect-diagnostics-preview` | HTML form | 是，預覽 | 預覽診斷資料收集。 |
| 404 | `POST /machines/{id}/collect-diagnostics-jobs` | HTML form | 是 | 排入診斷資料收集。 |
| 405 | `GET /jobs/{id}/diagnostics` | HTML | 讀取 | 讀取診斷結果。 |
| 406 | `POST /v1/operator/machines/{id}/collect-diagnostics-preview` | JSON | 是，預覽 | 預覽診斷資料收集。 |
| 407 | `POST /v1/operator/machines/{id}/collect-diagnostics-jobs` | JSON | 是 | 排入診斷資料收集。 |
| 408 | `GET /v1/operator/jobs/{id}/diagnostics` | JSON | 讀取 | 讀取診斷結果。 |
| 409 | `GET /tenant/api` | HTML | 讀取 | 查閱 API 參考。 |
| 410 | `POST /account/users/role` | HTML | Mutation | 變更本機帳戶角色。 |
| 411 | `GET /reports/daily` | HTML | 讀取 | 查閱日報。 |
| 412 | `GET /v1/operator/fleet-health` | JSON | 讀取 | 取得機隊健康狀態。 |
| 413 | `GET /v1/operator/openclaw-installs` | JSON | 讀取 | 讀取 OpenClaw 安裝清單。 |
| 414 | `GET /tenant/network` | HTML | 讀取 | 檢視網路設定。 |
| 415 | `GET /updates/rings` | HTML | 讀取 | 列出更新通道。 |
| 416 | `GET /updates/rings/{ring}` | HTML | 讀取 | 檢視更新通道。 |
| 417 | `GET /v1/operator/update-rings` | JSON | 讀取 | 列出更新通道。 |
| 418 | `GET /v1/operator/update-rings/{ring}` | JSON | 讀取 | 檢視更新通道。 |
| 419 | `POST /deployments/{id}/pause-preview` | HTML form | 是，預覽 | 預覽暫停部署。 |
| 420 | `POST /deployments/{id}/pause` | HTML form | 是 | 暫停部署。 |
| 421 | `POST /v1/operator/deployments/{id}/pause-preview` | JSON | 是，預覽 | 預覽暫停部署。 |
| 422 | `POST /v1/operator/deployments/{id}/pauses` | JSON | 是 | 暫停部署。 |
| 423 | `POST /updates/rings/{ring}/pause-preview` | HTML form | 是，預覽 | 預覽暫停更新通道。 |
| 424 | `POST /updates/rings/{ring}/pause` | HTML form | 是 | 暫停更新通道。 |
| 425 | `POST /updates/rings/{ring}/resume-preview` | HTML form | 是，預覽 | 預覽恢復更新通道。 |
| 426 | `POST /updates/rings/{ring}/resume` | HTML form | 是 | 恢復更新通道。 |
| 427 | `POST /v1/operator/update-rings/{ring}/pause-preview` | JSON | 是，預覽 | 預覽暫停更新通道。 |
| 428 | `POST /v1/operator/update-rings/{ring}/pause` | JSON | 是 | 暫停更新通道。 |
| 429 | `POST /v1/operator/update-rings/{ring}/resume-preview` | JSON | 是，預覽 | 預覽恢復更新通道。 |
| 430 | `POST /v1/operator/update-rings/{ring}/resume` | JSON | 是 | 恢復更新通道。 |
| 431 | `POST /updates/rings/{ring}/soak-preview` | HTML form | 是，預覽 | 預覽觀察期變更。 |
| 432 | `POST /updates/rings/{ring}/soak` | HTML form | 是 | 設定觀察期。 |
| 433 | `POST /v1/operator/update-rings/{ring}/soak-preview` | JSON | 是，預覽 | 預覽觀察期變更。 |
| 434 | `POST /v1/operator/update-rings/{ring}/soak` | JSON | 是 | 設定觀察期。 |
| 435 | `POST /v1/operator/deployments/expedite-preview` | JSON | 是，預覽 | 預覽加速部署。 |
| 436 | `POST /v1/operator/deployments/expedites` | JSON | 是 | 加速部署。 |
| 437 | `POST /deployments/expedite-preview` | HTML form | 是，預覽 | 預覽加速部署。 |
| 438 | `POST /deployments/expedite` | HTML form | 是 | 加速部署。 |
| 439 | `GET /v1/operator/update-report` | JSON | 讀取 | 讀取更新報告。 |
| 440 | `GET /reports/updates` | HTML | 讀取 | 檢視更新報告。 |
| 441 | `GET /reports/updates.csv` | CSV | Read / download | 下載更新報告。 |
| 443 | `POST /v1/operator/machines/{id}/identity-preview` | JSON | 讀取 | 預覽裝置身分決定。 |
| 444 | `PUT /v1/operator/machines/{id}/identity` | JSON | 是 | 確認裝置身分。 |
| 445 | `POST /machines/{id}/identity-preview` | HTML form | 讀取 | 預覽裝置身分決定。 |
| 446 | `POST /machines/{id}/identity` | HTML form | 是 | 確認裝置身分。 |
| 447 | `GET /reports/errors` | HTML | 讀取 | `view`。關閉收集時顯示啟用步驟。開啟時列出最常發生的錯誤、機器與元件統計和未儲存的記錄數。 |
| 448 | `GET /reports/errors/records` | HTML | 讀取 | `view`。每頁最多 50 筆。缺少指紋、指紋只有空白、指紋過長或查詢格式錯誤時，選「返回錯誤記錄」可回到摘要。游標無效時，選「開啟第一頁」可保留篩選條件。 |
| 449 | `GET /v1/operator/error-records/summary` | JSON | 讀取 | 開啟收集且具備 `view` 權限。`clawctl-hub report errors top` 依發生次數列出前 200 組指紋。 |
| 450 | `GET /v1/operator/error-records/devices` | JSON | 讀取 | 開啟收集且具備 `view` 權限。`clawctl-hub report errors devices` 列出前 200 組機器與元件。 |
| 451 | `GET /v1/operator/error-records/limits` | JSON | 讀取 | 開啟收集且具備 `view` 權限。`clawctl-hub report errors limits` 列出每台機器遭拒收的記錄數和最近受影響的 UTC 時段。 |
| 452 | `GET /v1/operator/error-records/records` | JSON | 讀取 | 開啟收集且具備 `view` 權限。依 Hub 接收時間由新到舊排列。`clawctl-hub report errors show --fingerprint FINGERPRINT` 或 `show --fingerprint-encoded VALUE` 的指紋至少含一個非空白字元，最多 128 位元組。[游標無效或過期](ERROR_API.zh-TW.md#重新開啟記錄清單)時，請移除 `cursor` 或 `--cursor` 後重試。 |
| 453 | `GET /v1/operator/findings` | JSON | 讀取 | 列出健康狀況。 |
| 454 | `POST /v1/operator/findings/decision-preview` | JSON | 是，預覽 | 預覽確認或延後。 |
| 455 | `POST /v1/operator/findings/decisions` | JSON | 是 | 確認或延後項目。 |
| 456 | `POST /v1/operator/findings/reopen-preview` | JSON | 是，預覽 | 預覽重新開啟。 |
| 457 | `POST /v1/operator/findings/reopens` | JSON | 是 | 重新開啟項目。 |
| 458 | `GET /attention` | HTML | 讀取 | 檢視需要注意的項目。 |
| 459 | `POST /attention/decision-preview` | HTML form | 是，預覽 | 預覽確認或延後。 |
| 460 | `POST /attention/decisions` | HTML form | 是 | 確認或延後項目。 |
| 461 | `POST /attention/reopen-preview` | HTML form | 是，預覽 | 預覽重新開啟。 |
| 462 | `POST /attention/reopens` | HTML form | 是 | 重新開啟項目。 |
| 463 | `GET /v1/operator/ai-roles` | JSON | 讀取 | `view` · 簽署狀態、目前的角色版本、固定版本的指派數與現行指派。 |
| 464 | `GET /v1/operator/ai-roles/{role}` | JSON | 讀取 | `view` · 版本記錄、文件與目標。以 `?revision=N` 選擇版本。 |
| 465 | `POST /v1/operator/ai-roles/preview` | JSON | 是，預覽 | `admin` · 驗證草稿並回傳標準文件、差異、目標、固定版本的指派數及預覽摘要。 |
| 466 | `POST /v1/operator/ai-roles` | JSON | 是 | `admin` · 以 `expected_revision`、預覽摘要和 Idempotency-Key 發佈。原有指派仍使用原版本。 |
| 467 | `POST /v1/operator/ai-role-assignments/preview` | JSON | 是，預覽 | `admin` · 逐台檢視生效角色與傳遞資格。 |
| 468 | `POST /v1/operator/ai-role-assignments` | JSON | 是 | `admin` · 以 `expected_assignment_revision`、預覽摘要和 Idempotency-Key 指派裝置或通道。 |
| 469 | `GET /v1/operator/ai-policy` | JSON | 讀取 | `view` · 生效角色與傳遞回條。以 `?machine=ID` 取得最新簽發記錄。 |
| 480 | `GET /v1/operator/ai-policy/helper-install` | JSON | 讀取 | `admin`；以 `?machine=ID` 取得該裝置的安裝指令。 |
| 470 | `GET /ai-policy` | HTML | 讀取 | `view` · 簽章狀態、角色、指派與裝置傳遞狀態。 |
| 471 | `GET /ai-policy/roles/{role}` | HTML | 讀取 | `view` · 角色文件、檔案、修訂與指派。 |
| 472 | `POST /ai-policy/role-preview` | HTML form | 是，預覽 | `admin` · 檢閱修訂、變更與檔案。 |
| 473 | `POST /ai-policy/roles` | HTML form | 是 | `admin` · 輸入角色名稱以發佈修訂。 |
| 474 | `POST /ai-policy/assignment-preview` | HTML form | 是，預覽 | `admin` · 檢閱指派前後的角色與傳遞資格。 |
| 475 | `POST /ai-policy/assignments` | HTML form | 是 | `admin` · 輸入範圍 ID 以確認指派。 |
| 476 | `GET /reports/usage` | HTML | 讀取 | `view`。按機器查看 Claude Code 與 OpenClaw 的 AI 用量和機隊總計。 |
| 477 | `GET /reports/usage.csv` | CSV | 讀取／下載 | `view`。每台機器一列，指定 `machine` 時每天一列。 |
| 478 | `GET /v1/operator/usage` | JSON | 讀取 | `view`。查詢 1 至 30 個以日界時區計算的日曆日的用量，預設 7 天。指定 `machine` 可查看每日明細。`clawctl-hub report usage`。 |
| 482 | `GET /v1/operator/ai-file-restores` | JSON | 讀取 | `view`；以 `?machine=ID` 查詢最近 20 筆核准和結果。 |
| 483 | `POST /v1/operator/ai-file-restores/preview` | JSON | 預覽 | `admin`；預覽一個檔案的還原、接管或重新建立。 |
| 484 | `POST /v1/operator/ai-file-restores` | JSON | 寫入 | `admin`；輸入機器 ID 確認並建立工作。須提供 `Idempotency-Key`。 |
| 485 | `POST /machines/{id}/ai-files/{file}/restore/preview` | HTML | 預覽 | `admin`；預覽一個檔案的還原、接管或重新建立。 |
| 486 | `POST /machines/{id}/ai-files/{file}/restore` | HTML | 寫入 | `admin`；確認機器 ID 後開啟工作頁面。 |
| 487 | `GET /v1/operator/usage-alerts` | JSON | 讀取 | `view`。查看用量門檻和日界時區。 |
| 488 | `POST /v1/operator/usage-alerts/preview` | JSON | 是，預覽 | `admin`。對照六項設定和目前的值。 |
| 489 | `POST /v1/operator/usage-alerts` | JSON | 是 | `admin`。使用 `Idempotency-Key` 套用已確認的預覽。 |
| 490 | `GET /tenant/usage-alerts` | HTML | 讀取 | `view`。查看用量燈號和通知規則。 |
| 491 | `POST /tenant/usage-alerts/preview` | HTML form | 是，預覽 | `admin`。檢查變更和理由。 |
| 492 | `POST /tenant/usage-alerts/apply` | HTML form | 是 | `admin`。輸入 `USAGE ALERTS` 確認。 |

## Workload / submenu parity matrix

### Home > Overview / Service health

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Fleet overview | `operator.Service.ListMachines`；`internal/operator` | ✅ Dashboard，SSR 共用 in-process service | ✅ Machines safe summary slice | ✅ `machines` HTTP | 讀取 | Dead signals、double agents、Hub events 等 ancillary diagnostics 仍待 typed API |
| Dead signals / double agents | `internal/store/deadsignal.go`; `internal/store/doubleagent.go` | ✅ | — | — | 讀取 | 納入 overview/alerts read API；保留 unknown 與 zero 的差別 |
| Hub events / fleet tools | `internal/store/hubevents.go`; `internal/store/fleettools.go` | ✅ | — | — | 讀取 | 建立 diagnostics read API；再做 drilldown |
| Hub health / metrics | `GET /healthz` is a public probe; `GET /metrics` requires the operator view grant and a managed machine receives 403 | △ 摘要 | view | — | 否；probe/scrape | Health submenu 僅顯示結果，不包裝成 mutation |

### Devices > All devices

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Machine list / status | `operator.Service.ListMachinesPage`；`internal/operator` | ✅ canonical filters/paging | ✅ `GET /v1/operator/machines` schema v2 | ✅ `machines` HTTP | 讀取 | machine/display/state/lifecycle/reporting/channel filters；creation-ceiling live keyset；received-at evidence cutoff；restore/VACUUM 後重開 traversal，不宣稱 atomic snapshot |
| Machine detail | `operator.Service.MachineDetail`＋`MachineEvidence`＋`MachineSafe`；`internal/operator` | ✅ typed human detail/evidence and auditable Bot view | ✅ human detail/evidence unchanged; opt-in `GET /v1/operator/machines/{id}/safe` recursively scrubs every string and reports redaction count/flags | ✅ `machines show`＋`machines evidence`; MCP `machine_safe_detail` | 讀取 | Human DTOs retain their existing bounded display text. Bot view uses a detached combined detail/evidence JSON tree and the reusable `internal/scrubguard` heuristic for credential assignments, authorization values, provider prefixes, private-key PEM, credential URLs, JWTs and high-entropy strings. The service-token editor labels it “scrubbed machine detail”; it is not in Hermes defaults. Heuristics can false-positive on long diverse path components and cannot prove all secrets absent. |
| Registry display-name rename | `ApplyOperatorMachineRename`；display-name preview + `PUT` | ✅ 單機動作 preview/confirm | ✅ | ✅ `machine rename` HTTP only | 是 | 唯一名稱、typed current-name confirmation、stale preview、idempotent replay 與 atomic registry/pending-ticket-label/receipt/audit；名稱型 expectations 改用新名稱，machine ID、agent、hostname、channel 與 lifecycle 不變 |
| 機器指派使用者 | `MachineAssignedUser/ChangeMachineAssignedUser` | ✅ 明細、Devices 欄位與預覽／確認 | ✅ `GET/PUT assigned-user` | ✅ `machine assigned-user` HTTP／資料庫；`machines show` | 是 | 使用 Tailnet 使用者識別碼或本機帳號的 `local:<UUID>`，以 `none` 取消指派。CLI 顯示已儲存的登入名稱或 `unassigned` 以及版本。支援名稱確認、版本檢查、請求重放與稽核 |
| Registry notes | `ApplyOperatorMachineNotes`；notes preview + `PUT` | ✅ 單機動作 preview/confirm | ✅ | ✅ `machine notes` HTTP only | 是 | 空字串清除、typed current-name confirmation、舊備註 CAS、stale preview、idempotent replay 與 atomic registry/receipt/audit；receipt/audit 只記錄有無與動作，不複製 free text；機器設定與 agent 不變 |
| Actual-state history | checkins/observations；`internal/store/store.go` | ✅ bounded recent history | ✅ detail v5 | ✅ `machines show` | 讀取 | 已有 source provenance、兩個 clocks 與 truthful limit/truncated；後續若需要任意 range 再另加 keyset endpoint，不把 24h/20 段冒稱完整歷史 |

### Devices > Monitor / Agent

Agent 反覆重啟時，只有 systemd 確實重啟過 Agent，Hub 才會判定為反覆崩潰（crash-loop）。缺少這項量測時，Hub 會回報「重啟原因不明」，並將裝置標示為 Degraded。量到的次數為零時只會顯示提示。

儀表板、裝置清單、裝置頁和待處理事項會以頁面語言顯示 Hub 的狀態理由。CLI、API 和每日報告使用英文。失聯理由以 UTC 列出最後一次報到時間和報到期限。每日報告會分別列出同組裝置最後報到的時間和 Hub 記錄失聯的時間。磁碟空間不足時，理由以整數百分比或二進位單位列出 Agent 可用的空間。

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Agent version / instance | `CheckinPoint`；`internal/store/store.go` | ✅ 最新值＋heartbeat strip | ✅ detail v3 | ✅ `machines show` | 讀取 | agent version、boot ID、sequence、uptime 與 distinct start/boot identities 都 typed；舊 agent 未送欄位維持 null/unknown |
| Job execution readiness | heartbeat `jobs_enabled`；`machine_checkins` | ✅ Diagnostics preview | ✅ diagnostic preview/apply | ✅ `job create --preview` | 讀取／preflight | enrollment 預設啟用；latest true 才建立 diagnostic desired state 與 job，unknown/false 回 typed blocker |
| Observation freshness | `Detail` / observations | ✅ | ✅ detail v3 | ✅ `machines show` | 讀取 | latest Hub receive time、agent measured/sent clocks、clock skew 與 absent/undecodable 分開；liveness 只採 received_at |
| Protocol capabilities | check-in `device_sync_v1`＋`GET /v1/agent/readiness`；`GET /v1/capabilities` | — | — | agent only | 否；agent negotiation | 第九個 Devices 候選已選「同步裝置資料」；fixed executor/capability receipt 與 Store-only canonical preview/apply 已落地，但尚無公開 operator create path，Devices 目錄仍不顯示。舊 agent 不從 version 猜支援 |
| Expected tools / units | `FleetTools`、machine detail resources | ✅ 部分 | — | — | 讀取 | 統一 compliance/evidence view；依賴 detail API |

### Devices > Enrollment

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Enrollment preview | canonical service；`internal/operator/service.go` | ✅ Enrollment submenu | ✅ | ✅ | 是，安全 preview | 建立註冊票、選取 Tailnet 裝置、核准加入及重新命名時，表單即時顯示名稱的 UTF-8 位元組數，限 1 至 256 位元組 |
| Enrollment ticket create | canonical service；`internal/operator/service.go` | ✅ | ✅ | ✅ | 是 | 增加 enrollment list/history read model；不保存明文 token |
| Agent redeem ticket | `POST /v1/enrollments` | 僅顯示結果 | machine API only | agent `enroll` | **否；agent callback** | 回應是版本化 authority receipt；agent 嚴格拒絕未知／重複／尾隨 JSON，machine/token/interval/settings identity 不完整時不寫設定也不啟用 deploy jobs。缺少、錯誤、已過期票券皆明確失敗；不新增 operator/browser redeem action |
| Pending ticket get | `OperatorPendingEnrollToken` | ✅ 每台唯一一張；多張 fail closed | ✅ per-machine GET | ✅ revoke preview | 讀取 | 後續再加跨 machine list、expiry/state filters |
| Pending ticket revoke | `ApplyOperatorEnrollTokenRevocation` | ✅ 裝置頁只在註冊票到期前提供預覽與確認 | ✅ | ✅ HTTP／break-glass | 是 | 已有 digest、idempotency、stale-state、atomic redacted receipt/audit |

#### Credential terminology is a security contract

`POST /machines/{id}/revoke-token` 只撤銷**尚未兌換的 enrollment ticket**，handler
透過 canonical operator service 進入同一個 transaction。它不是
「revoke agent token」。Active Agent credential 的 rotate／revoke 是另一組動作
（`rotate_credential`／`revoke_credential`，見下方 lifecycle 表）。Retire 只會因
authentication query 排除 retired machine 而停止授權，見 `internal/store/store.go`；
也不應冒充 credential rotation 或 revocation。

功能與畫面固定拆成三項：

1. Pending enrollment ticket revoke。
2. Active Agent credential rotate／revoke：rotate 在下次 check-in 換發，舊的在 Agent
   第一次用新的之後再撐 10 分鐘；revoke 立即拒絕，回來的路是新的 enrollment ticket。
3. Machine retire/unretire（名冊 lifecycle，可逆狀態）。

### Devices > 名冊整理與 lifecycle

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| 名冊整理 | `ListStaleMachineCandidates`；`GET /v1/operator/stale-machines` | ✅ `/machines/lifecycle` 分頁候選 | ✅ | ✅ `call stale_machines_list` | 讀取 | 與 `clawctl-hub machine retire-stale` 同一資格；同名裝置只作核對；逐台退役走單機頁既有預覽／確認，整批退役走 host-local `retire-stale --apply` |
| Lifecycle read | `OperatorMachineLifecycle`；`GET /v1/operator/machines/{id}/lifecycle` | ✅ machine detail entry | ✅ | ✅ `machine lifecycle` HTTP／break-glass | 讀取 | Safe projection 明列 revision、分母、channel、credential/ticket 可用性與非終態 job；不曝 secret/hash；`c91695b` 已完成 live rollout |
| Retire | `ApplyOperatorMachineLifecycle`；preview + `PUT .../lifecycle` | ✅ preview/confirm | ✅ | ✅ HTTP／break-glass | 是 | Preview 明列當下開啟的終端工作階段數；Web caveat 與 CLI preview 說明套用時仍開啟者會結束。Count 不綁 digest/receipt；其餘獨立 `lifecycle_revision`、typed name/reason、digest/idempotency、atomic event/receipt/audit、撤回未領取的排隊裝置動作與 `nonterminal_jobs` blocker 已完成合約測試 |
| Restore active | 同一 canonical lifecycle service/API | ✅ preview/confirm | ✅ | ✅ HTTP／break-glass | 是 | 保留 registry/history/channel；明列恢復後 retained bearer 可立即再驗證、未過期 pending ticket 可再兌換，不冒充 credential rotation |
| Agent credential rotate | `operator.Service.RotateAgentCredential`；preview + `POST .../credential-rotations` | ✅ machine page credential panel → review | ✅ | ✅ `machine credential --rotate` | 是 | The Hub stores only hashes. The Agent learns of the request at its next check-in, exchanges its current credential over `POST /v1/agent/credential` and writes the new one atomically; the Hub switches on first use and accepts the old one for 10 more minutes. An Agent that cannot rotate keeps working and the console shows the rotation waiting for an Agent update |
| Agent credential revoke | `operator.Service.RevokeAgentCredential`；preview + `POST .../credential-revocations` | ✅ preview, typed display name | ✅ | ✅ `machine credential --revoke --confirm-name` | 是，高風險 | Refuses the Agent at once and the machine shows "Credential revoked"; the registry row and history stay. The way back is a new enrollment ticket, which enrolls a new registry row; restoring a retired machine does not bring a revoked credential back |

### Devices > Configuration

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| 設定盤面 | `operator.SettingBoard`；`GET /v1/operator/settings` | ✅ `/machines/configuration` | ✅ | ✅ `settings list` | 讀取 | 每台的 effective settings 與它回報的 digest 並列；verdict 由 `settingpolicy.Judge` 以最差證據優先決定 |
| 發佈設定原則 | `ApplyOperatorSettingPolicy`；preview + `POST /v1/operator/setting-policies` | ✅ preview/confirm | ✅ | ✅ `settings publish` | 是 | revision 不可變、同值不生新 revision、`expected_revision` CAS、preview digest、idempotency 與 audit 同 transaction |
| 指派設定原則 | `ApplyOperatorSettingAssignment`；preview + `POST /v1/operator/setting-assignments` | ✅ preview/confirm | ✅ | ✅ `settings assign` | 是 | scope 為 machine 或 channel；machine 優先於 channel 優先於預設值；退役機器不可指派 |
| 合規性盤面 | `operator.ComplianceBoard`；`GET /v1/operator/compliance` | ✅ `/machines/compliance` | ✅ | ✅ `compliance list` | 讀取 | 每台的判決旁邊就是推出它的每一條規則結果，以及動作現在做到哪一步；判決由 `compliance.Judge`、動作由 `compliance.DecideActions` 現算，都不落表，因為它們是「現在幾點」的函數 |
| 發佈合規性原則 | `ApplyOperatorCompliancePolicy`；preview + `POST /v1/operator/compliance-policies` | ✅ preview/confirm | ✅ | ✅ `compliance publish` | 是 | 規則只能建立在 Hub 量得到的事實上；不合規動作寫在同一份原則文件裡，所以改寬限期就是新的 revision；同一組規則與動作換順序寫仍是同一份，不生新 revision；`expected_revision` CAS、preview digest、idempotency 與 audit 同 transaction |
| 指派合規性原則 | `ApplyOperatorComplianceAssignment`；preview + `POST /v1/operator/compliance-assignments` | ✅ preview/confirm | ✅ | ✅ `compliance assign` | 是 | scope 為 machine 或 channel；machine 優先於 channel；沒指派原則的機器是「未指派」而不是符合 |
| 不合規動作 | `compliance.DecideActions`；`store.ComplianceBlocksJobs`／`ComplianceBlockedMachines` | ✅ 盤面動作欄＋停發台數 | ✅ 盤面與兩個 preview | ✅ `compliance publish --block-jobs-after` | 讀取 | 唯一一種後果是停發工作單（寬限 0–86400 秒）：`GET /v1/jobs/next` 回 `204`，部署預覽也把那台排除並印「合規性停發工作單」。「連續不符合多久」靠重判寬限期那段窗裡的每一次 check-in 證明，中間有一次過就重新起算；動作不落表，恢復報到就自動解除；從未報到與量不到都不觸發動作 |
| 裝置動作目錄 | `operator.MachineActions`；`GET /v1/operator/machines/{id}/actions` | ✅ 單機頁「動作」那一節 | ✅ | ✅ `machine actions` | 讀取 | `schema_version=9`；十四個具名動作（連線、開啟終端、診斷工作單、同步裝置資料、收集診斷、重新命名、編輯名冊備註、部署通道、撤銷註冊票、退役、恢復管理、輪替 Agent credential、撤銷 Agent credential、接受身分）。`connect` 與 `open_terminal` 是兩個 `surface=web` 的動作——連線沿用不設 coordinate JSON route 的 `MachineConnect` v1 BFF，開啟終端沿用機器頁的 `POST /machines/{id}/terminals`，所以目錄不給它們 operator API 路徑。`open_terminal` 只出現給這台機器的指派使用者，而且只出現在 Linux 機器上，所以指派使用者最多十三列，其他人最多十二列。只有身分衝突裝置的管理員看得到 `identity_accept`。未兌換的註冊票過期後，「撤銷註冊票」會以 `enrollment_token_expired` 標示為不可用。每個動作的可用與否直接取自守住它寫入路徑的 preview/read contract；重新命名與名冊備註對 active／retired 都可用，各自的輸入由專用 preview 判；退役／恢復管理只列會改變狀態的方向，view-only 不顯示動作節 |
| 套用狀態 | `machine_checkins.settings_digest` | ✅ 盤面狀態欄 | ✅ board 的 `verdict` | ✅ `settings list` | 讀取 | 唯一證據是 agent 回送的 digest。不數心跳間隔、不讀 agent log —— 那是 `docs/PRODUCT.md` 地基二禁止的自證 |
| 設定集合 | `internal/settingpolicy` | ✅ | ✅ | ✅ | — | 目前只有 check-in（30s–1h）與 observation（1m–24h）兩個間隔，且 observation 不得小於 check-in。加欄位要同時提 `SchemaVersion` 並補 `Validate` |

### Devices > Channel assignments

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Channel read/change | `ApplyOperatorMachineChannel`；`internal/store/operator.go` | ✅ machine detail | ✅ GET/PUT | ✅ HTTP | 是 | 已完成 vertical slice；再加 list filter/bulk preview，不另開 direct-Store path |

### Devices > Remote assistance

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Connect BAT | `operator.Service.MachineConnect`／`RecordMachineConnectAudit`；`internal/web/actions.go` | ✅ | 不需要 proxy API | — | 是 | 保持 redirect/BFF；同一份 typed projection 決定 availability 與 audit，Web 不直接寫 Store；button audit 是 best-effort 且不涵蓋 copied URL。這是單機連線，不是 default 庫裡釘版的 BAT 套件；RDP 後排 |

### Apps > Discovered apps / OpenClaw

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Installed OpenClaw versions | `LatestOpenClawInstalls`；`internal/store/store.go` | ✅ OpenClaw submenu | — | 間接 | 讀取 | App detail、version distribution、failed/unknown drilldown；依賴 machine read API |
| Latest install result | `LatestSucceededJobForResource` | △ | — | job list | 讀取 | 關聯 deployment/job/evidence，避免只用版本字串判成功 |
| Other discovered resources | observation inventory | △ machine detail | — | — | 讀取 | 定義 resource-kind navigation；不要把未支援資源做成 action |

Apps UI 現在有「概觀、OpenClaw、Store、Profiles、Assignments、Artifacts、Fetch、
Operations」八個 submenu；OpenClaw 觀測、可部署 package/profile、machine assignment、Hub material
與非同步 intake ledger 分開呈現，見 `internal/web/templates/apps.html`。

### Apps > Store / Profiles / Assignments

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 契約 |
|---|---|---:|---:|---:|---|---|
| Standard package preview/publish | `PreviewStandardCatalogManifest/PublishStandardCatalogManifest` | ✅ Store | ✅ GET/POST preview/publish | ✅ `catalog package` HTTP | 是 | 固定 Node／OpenClaw／Hermes／Claude Code／Codex／Grok／Antigravity／Linux BAT Server manifest，重新完整驗 artifact；OpenClaw 綁 exact 已發布 Node；OpenClaw/Hermes 衝突且同屬 `primary-agent-runtime`。Pinokio 尚不在這條路徑 |
| Profile preview/publish | `PreviewMachineProfile/PublishReviewedMachineProfile` | ✅ Profiles | ✅ GET/POST preview/publish | ✅ `catalog profile` HTTP | 是 | Profile 只存 directly selected packages；publication 驗證 exact material 與 canonical digest |
| Default AI CLIs | `PreviewDefaultProfiles/ApplyDefaultProfiles` | ✅ Profiles > Default AI CLIs | ✅ POST `machine-profiles/default-preview`／`defaults` | ✅ `catalog profile default` HTTP＋recovery | 是 | 每個 package 取 Store 最高版本 artifact；`default-ai-clis-<os>` 在 linux、darwin、windows 各一份；內容不變沿用 revision，較新版本經 preview 成為下一個 revision；逐步 reviewed publish、receipt 與 audit |
| 已發佈那幾版現在怎麼樣 | `operator.Service.ProfileReport` | ✅ Profiles | ✅ `GET /v1/operator/profile-report` | ✅ `report profile` | 讀取 | 每一版帶「現在穿在幾台身上」「另有幾台已退役仍是這一版」與四種互斥狀態各自的下一步；⚠ 與 `/reports/profile` 讀同一份投影，不各自算一次 |
| Profile assignment | `PreviewMachineProfileAssignment/AssignMachineProfile` | ✅ Assignments | ✅ POST preview/apply | ✅ `catalog assign` HTTP | 是 | 選 OpenClaw 即展開 Node；選 Hermes 即綁 exact OCI；不同 profile 建立 append-only supersession；依賴順序的 desired states、jobs、edges、receipt 與 audit 同 transaction |
| 現在誰穿著哪一版 | `operator.Service.ProfileReport` 反過來讀 | ✅ Assignments | ✅ 同上 | ✅ 同上 | 讀取 | 名冊上每一台一列：現行那一份指派的 `id@revision`、指派時間與指派人；沒有的那一格講出「還沒有被指派過任何 profile」，不是留白。⚠ 一台只能穿一版（`FleetProfileAssignments` 只回 `assignment_revision` 最大的那一筆），反過來的報告當場拒絕；已退役的機器不在分母也不在表單上 |

Store 與 Profiles list 都是 bounded safe DTO 與 filter-bound keyset cursor。Web apply 攜帶 server 產生的
canonical token；CLI 每個 mutation 都依 preview 建立 private recovery receipt，同一 request 可精確重放。
⚠ Profiles 與 Assignments 兩頁的「已發佈那幾版」已改讀 `ProfileReport`，不再讀 `ListMachineProfiles`：
後者的上限是 100 版而且**靜靜截斷**，所以第 101 版發佈之後那兩頁會漏掉它而畫面上完全看不出來；
報告那一側超過 500 版是拒絕，不是截斷。

### Apps > Artifacts

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Artifact list/detail | `operator.Service.ListArtifacts/ArtifactDetail`；`internal/artifact/catalog.go` | ✅ Artifacts submenu + safe detail | ✅ `GET` list/detail | ✅ `artifact list/show` HTTP／break-glass | 讀取 | List 只做 bounded no-follow metadata inspection 並回 `available_unverified`；detail 才由已開啟的 descriptor 完整重算 SHA-256，成功後回 `ready`；detail 與 deployment preview/apply 共用單目錄限流及 caller cancellation；單筆壞 sidecar/orphan 不拖垮全 catalog |
| Official artifact fetch preview/enqueue | `PreviewArtifactFetch/ApplyArtifactFetch`；`internal/artifact/fetch.go` | ✅ Fetch review/apply | ✅ `POST` preview/create | ✅ `artifact fetch` HTTP／break-glass | 是，高風險 | 接受 exact `openclaw@semver`、`node-runtime@major.minor.patch`、`hermes-agent@major.minor.patch`、`claude-code@major.minor.patch`、`codex@major.minor.patch`、`grok@major.minor.patch`、`bat-server@major.minor.patch` 與 `antigravity@major.minor.patch`；固定 npm／nodejs.org／Docker Hub／downloads.claude.ai／releases.openai.com／Antigravity manifest／api.github.com origin。Antigravity 只接受上游目前發佈的版號。Claude Code 釘住官方 manifest 的 linux／darwin／windows amd64／arm64 六份 binary SHA-256。Codex 釘住 `release.json` 的 `rust-v<version>`、六份 `codex-package` archive 與 `codex-package_SHA256SUMS`。兩者都建成 deterministic bundle。Grok 釘住 npm 上的 `@xai-official/grok` 與六個平台套件。BAT Server 釘住 `tony1223/better-agent-terminal` 的 exact GitHub release，release asset 只在 GitHub release hosting 內手動跟最多 5 次 redirect，每一跳重新驗證。不接受 arbitrary origin、proxy、自動 redirect、Codex GitHub fallback、`latest` channel 或 request 自訂大小上限 |
| Fetch operation list/detail | `ArtifactFetchOperations/ArtifactFetchOperation`；`internal/store/artifact_fetch.go` | ✅ Operations submenu + safe detail | ✅ `GET` list/detail | ✅ `artifact fetch list/show` HTTP／break-glass | 讀取 | Durable queued/running/succeeded/failed ledger；明列 downloading/verifying/publishing/complete phase、monotonic progress、attempt 與 bounded failure |
| Machine artifact download | `GET/HEAD /v1/artifacts/{sha256}` | 僅 evidence | machine API only | agent only | **否；agent callback** | UI 不呼叫 machine route；bearer 只能下載該 machine 目前 active exact job 所綁 digest，不能列舉或換 path；由 artifact/detail 顯示 serving readiness |

Fetch enqueue、immutable idempotency receipt 與原始 structured audit 在同一 writer transaction；
同 package/version 或 material identity 同時間只允許一個 active operation。Hub 啟動時只清理 stale temp
並輪替既有 `running` authority，再對外 READY；runtime worker 才 oldest-first reclaim running work，
接著處理 durable queue。每次 claim/reclaim 都換 run token，舊 worker 的 progress/terminal write 因
fencing 失效；暫時性 terminal write 失敗留下的 running row 會由下一輪安全 reclaim。Worker-only tarball URL、run token、
idempotency key、request digest 與 private reason 不進 safe operation DTO；artifact read 也不回 filesystem
path 或 fetched-by identity。HTTP CLI 在 enqueue 前建立 fsync、`0700`/`0600`、no-clobber private
recovery receipt；ambiguous response 只可用 `--recovery-file` 原 request 重放，完整輸出後才清除。

### Updates > Overview / Artifacts / Canary / Stable

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Update read model | `operator.Service.Updates`；`internal/operator/update_read.go` | ✅ 更新概觀／Artifacts／Canary／Stable | ✅ `GET /v1/operator/updates` | —；strict Go client 已交付 | 讀取／preview | `schema_version=5`；同一 evaluation instant 組合 metadata-only artifact page、channel members、last-observed versions＋Hub receive times、latest safe deployment、rollout plan 與 stable promotion gate；stable 逐 target 帶 machine/job、十一種 gate state 與 typed next step；channel/status/version/limit/cursor filters 共用 artifact 契約，沒有 freshness threshold 時不冒稱 current |

Updates 是 read/preview composition，不是第二套 deployment writer：真正 create/promotion 仍走
Deployments 的 canonical preview/apply。Artifact list 在 Updates 仍是 metadata-only，必須點進 Apps
artifact detail 或進 deployment preview/apply 才能取得當下 bytes 的完整 hash 證明。

### Deployments > All deployments / Details

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| List/detail | `operator.Service.ListDeployments/DeploymentDetail` | ✅ 五個 submenu + safe detail | ✅ | ✅ HTTP／break-glass | 讀取 | 已共用 revision、target、batch、material 與 action eligibility safe DTO；revision 耗盡明列 blocker；list 是 filter-bound live keyset，不是 snapshot |
| Create / promotion preview | `operator.Service.PreviewDeploymentCreate` | ✅ settings → review | ✅ | ✅ HTTP／break-glass | 是，preview | `schema_version=6`；固定 targets（含每台 `current_version`）、policy digest 與已重新驗 bytes 的 artifact identity；stable promotion 要求每個 effective successful canary job 的 active fleet-peer 完整 report 與 exact release version |

### Deployments > Create / Rollout controls

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Create | `ApplyDeploymentCreate` | ✅ typed channel/version | ✅ | ✅ HTTP／break-glass | 是，高風險 | Preview digest、verified actor、idempotency receipt 與 mutation/audit 同 transaction；不可繞 promote lock |
| Continue | `ApplyDeploymentContinue` | ✅ typed channel | ✅ | ✅ HTTP／break-glass | 是 | CAS 綁 control revision/opened batch（batch 至少 1，revision 不可耗盡）；只開下一批或收尾，不重開既有失敗 job |
| Retry | `ApplyDeploymentRetry` | ✅ typed channel/version | ✅ | ✅ HTTP／break-glass | 是 | 只接受 preview 中 exact terminal-failure identities，建立可追 lineage 的新 attempt |
| Abandon | `ApplyDeploymentAbandon` | ✅ full-ID confirmation | ✅ | ✅ HTTP／break-glass | 是，高風險 | 所有已開 job 必須終態；明列未開 targets 後 paused → finished |

所有四個 mutation 共用同一個 Store transaction primitive：deployment／desired state／jobs、
hub event、idempotency receipt 與 structured audit 一起 commit。相同 key/body replay 回原 receipt，
不同 body/operation 回 conflict；replay 走持久化判決，不會因今天 artifact 已移除而偷偷重做。
Create apply 六個 planning fields 必須明列，batch/timeout 顯式 `0` 也拒絕；四種 apply 的 preview
digest 必須是 canonical lowercase `sha256:`，既有 deployment 的 opened batch 必須至少為 1；
control revision 為負或已達上限時所有需要遞增 revision 的 lifecycle writer 都 fail closed。OpenClaw spec 與 job template digest 在 initial/delayed
batch transaction 都綁同一份 material。成功 replay 只有在 canonical success receipt、
request-digest-bound 原 typed confirmations、完整 durable
deployment/job/target graph 與唯一原始 success audit 三者一致時成立；Retry 另重驗整條 ancestor
lineage。拒絕 replay 則驗 canonical rejection 與 exact failed audit，不依賴今天的 fleet state；
corrupt/orphan cache 一律 fail closed。
已開 target 另要求 `job_id` 全局單一且 machine/desired/revision 綁定正確；反向也要求
deployment `desired_id` 下每張 job 恰好連回同一 deployment 的 matching target。Desired-state
channel/resource/revision identity、target machine registry existence、known job state 與
terminal-state/`terminal_at` 對應也都屬 graph invariant。同資源被 finished/corrupt deployment
隱藏的非終態 job 在新 owner admission、UI projection 與 writer transaction 都 fail closed，不可
開新 job 或釋放 owner。會再開 job 的 delayed batch／Continue、Retry、promotion 與 cached-success
evidence 另逐張核對 linked job artifact digest 與 OpenClaw spec；fresh finish-only Continue／Abandon 不依賴已下架的
material。Promotion 另對 lineage 每一代重驗 stored batch plan，拒絕超出
batch-size blast radius 的 legacy 證據。
Web list/detail 只接收 operator safe DTO，不再把 raw desired spec 或 `created_by` 放進 template model。
正常 HTTP CLI mutation 在 apply 前自動建立 `0700`/`0600` private recovery receipt，
綁定 exact request/key/transport 且不在 terminal 顯示 private reason；ambiguous response 後以
同 action `--recovery-file` 重放，只有在結果完整寫出後才刪除。

### Devices > Jobs / Monitor

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Global job list | `operator.Service.ListJobs`；`internal/operator/job_read.go` | ✅ `/jobs` submenu | ✅ `GET /v1/operator/jobs` | ✅ `job list` HTTP | 讀取 | 支援 machine/state/deployment/resource filters 與 live keyset；creation ceiling 只擋新插入列，不凍結 mutable state |
| Job detail / desired state | `operator.Service.JobDetail`＋`JobEvidence`；`internal/operator/job_read.go`、`job_evidence.go` | ✅ safe summary＋typed evidence | ✅ `GET /v1/operator/jobs/{id}` safe detail＋`/evidence` typed disclosure | ✅ `job show`／`job evidence` HTTP | 讀取 | safe detail 只回 desired metadata；desired spec 與 rejection detail 改由 `schema_version=6` evidence DTO 揭露（scrub、依欄位 `max_bytes` 截斷、bytes/truncated/issues、code_known、event producer、八種獨立 verdict、expected／observed version、派工段） |
| Lease state | claim/renew Store methods；`internal/store/deploy.go` | ✅ status/expiry | ✅ safe status/expiry | ✅ list/show | **否；agent callback** | 只做觀測，不提供 operator claim/renew button；lease token 不進 read DTO |
| Job prerequisite graph | `job_dependencies`＋`NextJobForMachine`；`internal/store/deploy.go` | ✅ terminal state/evidence | ✅ safe job state/evidence | ✅ `job show/evidence` | **否；Hub writer** | 最多 128 條同機 immutable ordered edges；全成功才 runnable；terminal failure 由 Hub scheduler 向下收斂成 `DEPENDENCY_FAILED`；claim SQL＋DB trigger 雙層阻擋；同資源 revision 有序、不同資源依建立順序 |
| Event stream + payload | `JobEvents`; `internal/store/deploy.go` | ✅ typed metadata＋payload bytes；rejected detail 經 scrub/截斷 | ✅ safe metadata；evidence DTO 回 payload bytes 與 rejected code/detail | ✅ `job evidence` | **否；agent callback／Hub scheduler** | raw payload 永不揭露（只回 byte 數）；window 內最後一筆 rejected 事件的 code/detail 被解出並 scrub；每筆明列 executor-agent 或 dependency-graph producer |
| Verification evidence | `JobVerifications`; `internal/store/deploy.go` | ✅ typed rule/command/stdout/stderr（scrub、依欄位 `max_bytes` 截斷）＋producer/role/two clocks | ✅ safe counts；evidence DTO 回 typed rule/command/output、`reported_verified_at` 與 optional Hub `received_at` | ✅ `job evidence` | **否；agent callback** | 新 row 原子記 producer/role/authority/Hub clock；legacy 不回填不存在的 clock。Executor 段的 producer 仍是 job machine 的 executor agent |
| 跨故障域證據 | `Store.RecordIndependentVerification`＋`EvaluateIndependentVerdict`＋stable promotion gate；`internal/store/verifier.go`、`promote.go` | ✅ `/jobs/{id}` 證據段＋部署／更新 review 的逐 target gate | ✅ evidence DTO v6、deployment preview v4、updates v5 | ✅ `job evidence` 與 deployment review | **否；verifier callback** | 工作單終態仍只採 executor；stable promotion 才要求 active fleet peer 的完整三規則 report 與 exact release version。八種 evidence verdict、十一種 gate state 各有 exact 下一步 |
| 獨立 verifier registry | `Store.RegisterVerifier`／`RevokeVerifier`；`internal/store/verifier.go`、`operator_verifier.go` | ✅ Tenant administration > Verifiers：清單、詳細、註冊 preview→apply（bearer 只顯示一次）、撤銷 preview→apply | ✅ preview/apply/list/detail/revoke-preview/revoke 六條 route | ✅ `verifier list/show/register/revoke` | 是；`admin` preview→apply | agent-03 的 fleet peer 已上線；只有 `fleet_peer_agent` 授予 stable gate，撤銷保留列與證據 |
| Noop protocol drill | `operator.Service.CreateDiagnosticNoop`；`internal/store/operator_diagnostic.go` | ✅ `/machines/diagnostics` preview/apply | ✅ preview/create | ✅ `job create --kind noop` HTTP／break-glass | 是，診斷 | 固定 noop spec、不改機器設定；revision、occupancy、typed confirm、idempotency 與 atomic audit 已完成 |

`/jobs` 與 detail Web adapter 共用 canonical in-process operator service；JSON／CLI 使用明列的
safe projection，不直接序列化 Store model，也不輸出 desired spec、raw event payload、verifier
command、stdout/stderr 或 free-form detail；safe Store query 從資料庫層就不選取 raw content。
Agent event payload／verification excerpts 寫入上限為 64 KiB，verification command 為 16 KiB，
避免單列內容放大。`internal/web/templates/job.html` 不再持有 raw Store-model bridge：desired spec、
verifier rule/command/output 與從 raw payload 解出的 rejection code/detail 全部經 `operator.Service.JobEvidence`
的 `schema_version=6` typed DTO（invalid UTF-8/control/Cf scrub、每欄依自報 `max_bytes` 截斷並帶 bytes/truncated/issues、
每段 1..100 筆、rejection `code_known`／`payload_decodable`），`GET /v1/operator/jobs/{id}/evidence` 與
`job evidence` 回同一份；event/rejection producer 明確區分 executor agent 與 Hub dependency scheduler；
新 event/verification row 保存 producer ID/kind、role、authority 與 row provenance，verification 另保存 Hub
received_at，legacy row 保留 provenance 未記錄／received_at null。`independent` 段的 verdict 八選一
（`absent`／`producer_revoked`／`digest_mismatch`／`release_mismatch`／`stale`／`failed`／
`release_unreported`／`passed`）依固定優先序取第一個成立者；
每列帶第二個 producer 的 kind／verifier ID／display name／failure domain／state、`verifier_bearer` authority，
以及 verifier 自報的 `reported_verified_at` 與 Hub 的 `received_at` 兩個時鐘；`digest_matches_job` 由 Hub
比較 `observed_digest` 與工作單 digest 得出，`version_matches_job` 由 Hub 比較 desired spec 的 exact version
與 `current_release` 的 `observed_version` 得出，不採信 verifier 結論，也不解析 stdout。
`independent_verifier` 由這張單的 live producer 數計算，不是常數，也不改變完成判定。
`independent.assignments`：
每一列說明誰被指派看這張單、何時指派，以及 `reported`／`producer_revoked`／`waiting_for_job`／
`awaiting_report` 四種互斥狀態之一，讓 `absent` 分得出「沒有人被指派」與「有人被指派但還沒回報」；
狀態全部由既有事實推導，沒有可被宣告成完成的欄位。List pagination 是 **creation-ceiling live keyset**：第一頁把當時已存在
的 job 列釘成上限，後頁不納入之後才插入的列，但 state、lease、event/verification counts 等 mutable
欄位不做 snapshot；state filter 的成員資格可能在翻頁間改變，total/counts 也應讀成各頁當下判決。
Cursor 只適用同一 ledger generation 的連續 traversal；stopped maintenance、restore 或手動 `VACUUM`
後要丟棄舊 cursor、重新讀第一頁，hidden rowid 不可當 durable generation token。
Agent claim、renew、event、verification、complete、reject callbacks 仍只接受 per-machine bearer，沒有
因 operator read slice 而變成人工 action。

### Endpoint security > Tailnet

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Roster / reconcile | `operator.Service.Tailnet`; `internal/operator/tailnet.go` | ✅ Tailnet Settings＋Enrollment 摘要 | ✅ | ✅ HTTP／break-glass | 是，reconcile | Source observation time、unavailable state 與四種 reconcile 分類已固定 |
| Ignored peers list | `TailnetPeerIgnores`; `internal/store/tailnet_operator.go` | ✅ active rules | ✅ | ✅ `tailnet` | 讀取 | Stable peer ID、hostname snapshot、reason、expiry、revision |
| Ignore / unignore | `PreviewTailnetPeerIgnore`／`ApplyTailnetPeerIgnore` | ✅ preview/confirm | ✅ | ✅ HTTP／break-glass | 是 | 1..366 天 expiry、typed hostname confirm、revision、idempotency、atomic audit |

Enrollment 明確只有 ignored count/提示，見 `internal/web/templates/enrollment.html`。

### Reports > Tickets / Audit / Changes

若多台未退役的裝置共用顯示名稱，每日報告會在名稱後加上各自裝置 ID 的前八個字元，例如 `Delta · a1b2c3d4`。即使某個區段只列出其中一台裝置，也會顯示這些字元。**Scheduled checks** 區段會完整顯示裝置名稱（最長 256 個 UTF-8 位元組），涵蓋個別檢查結果及未納入任何啟用中排程的裝置。

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Tickets ledger | `operator.Service.ListTicketsContext`；`internal/operator/ticket_read.go` | ✅ Intune-style filter/table/detail/CSV | ✅ `GET /v1/operator/tickets` | ✅ HTTP-first text/JSON/CSV；明示 `--db` 才進 fenced break-glass | 讀取／export | 固定 `[from,to]` received-time snapshot、7/14/30 UI window、1..30 API bound、opaque provider filter、成本上限與 safe evidence projection 已交付 |
| AI 用量 | `operator.Service.UsageReport` | 機隊報表、機器頁面和 CSV | `GET /v1/operator/usage` | `report usage` 文字、JSON 或 CSV | 讀取／匯出 | 依機器彙總詞元，標示不完整的總計。 |
| 用量警示 | `operator.Service.UsageAlertSettings` | `/tenant/usage-alerts` | `/v1/operator/usage-alerts` | `usage-alerts` | 讀取／預覽／套用 | 每台裝置的日預算、速率和 OpenClaw 疑似空轉。 |
| Audit ledger | `operator.Service.ListAudit`；`internal/store/audit_read.go` | ✅ 完整 filters／paging | ✅ safe read | ✅ HTTP／break-glass | 讀取 | 已交付 explicit allowlist、malformed evidence、creation-ceiling keyset 與 bounded denial sampling；跨 restore/VACUUM 須重開 traversal |
| Changes typed read | `operator.Service.ListChanges`；`internal/operator/change_read.go` | ✅ `/reports/changes` | ✅ `GET /v1/operator/changes` | ✅ `report changes` HTTP；bare `report` 保留 daily preview | 讀取 | Registry/state 是逐筆 transition；observations 是 `(from,to]` endpoint delta；Hub clock、bounded paging、safe DTO 與 retention/malformed coverage 已交付 |

稽核記錄依主控台語言顯示問題名稱。「列出服務權杖」的對象為「所有服務權杖」（CLI 顯示 `all service tokens`）。
只有其他動作的對象留空才會標記 `empty_subject`。API 與 `--json` 保留問題代碼。
`audit list`、`report changes` 與 `machines list` 的文字摘要顯示筆數與時間，JSON 另含結構版本、一致性與分頁資訊。

Audit 的 action 可重複，其他 exact filters 包含稽核序號、machine、outcome、principal、capability、source kind、
correlation 與秒精度 RFC3339 時間窗。`matched_total` 是 denial 採樣前符合數；預設只納入整段
traversal 最新 50 筆 `operator-denied`，明示 `denials=all` 才不採樣。Safe DTO 將畸形時間／結果
投影為 `null` 加 `issues`，無效 UTF-8 與 Unicode control/format 字元替換並列出
`altered_fields`。Cursor 綁 filters、writer sequence 與 creation ceiling；它仍是 live keyset，且
denial ledger 有最新 1000 筆 bounded ring，不能跨 restore、VACUUM 或 ring deletion 當 durable token。

Changes 的 registry/state 記錄來自 Hub append-only transition；identity、credential、CLI、systemd、
OpenClaw 則只比較 window 兩端最新 observation。排序與 `(from,to]` membership 一律用 Hub-owned
時間，agent `measured_at` 另列且不參與判定。Opaque cursor 固定 exact filters、window/evaluation
instant 與五個 source ceilings；retention 若刪除 continuation 所依賴的 observation，舊 traversal
以 `410` 直接失效。Exact filters 下推到 Store，`total`／`matched_total` 與 kind counts 都只計篩選後
集合。單次查詢硬限 250,000 筆 observation window rows、每個 selected source 250,000 筆 malformed
timestamps、10,000 endpoint keys、10,000 transitions、32 MiB candidate metadata、32 MiB endpoint
payload、兩個並行查詢與 10 秒。查詢範圍過大回 `422`。兩筆查詢都在執行時，最多等兩秒，仍忙碌則回 `429 CHANGE_READ_BUSY`。
查詢逾時回 `503 CHANGE_READ_TIMEOUT`。忙碌與逾時的回應都包含 `Retry-After: 1`。
Safe projection 不輸出 raw payload、hostname/account、path/PID/argv/free-form text；未知 credential／
CLI／systemd subject 固定遮罩且不能 query，並把 retention、舊 ledger registry/state transition
tracking 與 malformed/unplaceable timestamp 都列入 coverage；未被 filter 選取的 source 明列
`not_applicable`。State current span 的同秒 overwrite
另由 append-only event ledger 捕捉；migration 只回填 surviving spans，不宣稱重建已遺失值。

### Tenant administration > Maintenance

| 功能 | Native source / API | UI | Operator API | CLI | 人工 action | 下一步 / 依賴 |
|---|---|---:|---:|---:|---|---|
| Retention status | `operator.Service.RetentionStatus`; `internal/store/operator_retention.go` | ✅ Maintenance＋Dashboard evidence | ✅ | ✅ preview | 讀取 | Policy、revision、never-run/zero-row-run 與上次刪除數共用 typed contract |
| Prune preview/apply | `PreviewRetentionPrune`／`ApplyRetentionPrune` | ✅ preview/confirm | ✅ | ✅ HTTP／break-glass | 是，破壞性 | Evaluation time、policy、十張表 counts、protected newest、typed `DELETE N ROWS`、revision、idempotency、atomic retention ledger/audit |
| Restore drill preview/run/status | `operator.Service`；`internal/restoredrill`；`internal/store/restore_drill.go` | ✅ preview/confirm/operation detail | ✅ preview/enqueue/list/detail | ✅ HTTP／break-glass | 是，高風險 | 固定 standalone backup 身分與 SHA-256；durable async worker/startup fence；私有副本執行 schema migration 與 SQLite quick check；只有成功才寫 completion stamp；不替換 live DB |
| Disk-clean rollout | `operator.Service` disk-clean；`internal/store/maintenance.go`；`internal/store/maintenance_board.go` | ✅ Disk cleanup board；publish、dry run、canary、continue、abandon 各有 preview/confirm | ✅ | ✅ `disk_clean_*` | 是；dry run 可逆，canary 與 continue 會刪檔（依 profile） | 五步都走同一個 operator service、preview digest 與 idempotency key；動作只在 rollout 允許時出現 |

## CLI transport debt

只有 `machines list/show/evidence`、`job list/show/evidence`、`audit [list]`、`deployment` 全組、`artifact list/show/fetch`（含
`artifact fetch list/show` operation status）、
`enroll-token` create／revoke、`machine channel`、`machine lifecycle`、`tailnet`、`prune` 與 `restore-drill` 的正常模式已走 operator HTTP API，見
`cmd/clawctl-hub/machinescmd.go`、`cmd/clawctl-hub/enrollcmd.go`、`cmd/clawctl-hub/enrollrevcmd.go`、
`cmd/clawctl-hub/machinecmd.go`、`cmd/clawctl-hub/jobreadcmd.go`、`cmd/clawctl-hub/deploymentcmd.go`、
`cmd/clawctl-hub/artifactreadcmd.go`、`cmd/clawctl-hub/artifactfetchcmd.go` 與
`cmd/clawctl-hub/auditcmd.go`、`cmd/clawctl-hub/reportchangescmd.go`、`cmd/clawctl-hub/tailnetcmd.go`、
`cmd/clawctl-hub/prunecmd.go`、`cmd/clawctl-hub/restoredrillcmd.go`。只有本機帳號 break-glass 命令
（`add-admin`、`bootstrap-admin`、`reset-admin-password`、`regenerate-recovery-codes`、`set-email`、`rename-user`、`disable-user`、`enable-user`）
以 `openExisting` 直接開 writable Store，見 `cmd/clawctl-hub/local_accounts.go`。各命令的現況如下：

`clawctl-hub machines show <name-or-id>` 和所有使用 `--machine` 的 `clawctl-hub machine` 子指令都接受裝置 ID 或完全相符的顯示名稱。透過 HTTP 查詢時，ID 或名稱以 UTF-8 編碼計算最多 256 位元組，前後不得有空白，也不得含控制字元或格式字元。同名時請以列出的其中一個 ID 取代名稱，再執行原指令。查無裝置時請執行 `clawctl-hub machines list`。

| CLI | 現有能力 | 應收斂到的 submenu/API |
|---|---|---|
| `machines` | machine list / safe detail / typed free-text evidence | Devices > All devices；`machines evidence` 支援逐 section `--limit`；預設以 deterministic discovery 走 HTTP，僅明示 `--db` 進 stopped-service break-glass |
| `enroll-token --preview` | CLI 先檢查 `--ttl`（`1m` 到 `24h` 的整秒數）。確認裝置總數與到期時間，再將指令中的 `REASON` 換成加上引號的理由。重試時保留原指令的摘要與請求金鑰。達到上限時，請將不再使用的裝置退役或提高上限，再重新預覽。 | 裝置 > 註冊 |
| `machine identity` | 預覽並接受重建或更換後的裝置身分。稽核記錄、時間軸及其 CSV 會列出身分、回報時間與次數，並標示保留的身分。若無身分衝突，預覽與套用都會指出裝置並說明沒有變更。 | 裝置動作 > 接受裝置身分 |
| `machine lifecycle`；`retire` alias | read/preview/apply active/retired | Machine detail > 生命週期；preview 每項影響各一句（裝置總數、Agent 登入、歷史、待兌換的註冊票證；retire 另列當下開啟的終端工作階段），最後一行是完整的 `Apply:` 指令；apply 只印一句（`Retired <name> (<id>).`、`Restored <name> (<id>).` 或 `No change: …`）；回應遺失的 apply 會印出完整的 `Retry:` 指令；兩方向都要 typed confirm/reason；僅明示 `--db` 進 stopped-service canonical service |
| `report`, `report changes`, `tickets` | legacy daily preview、typed Changes、typed Ticket usage text/JSON/CSV；`tickets` 預設 discovery HTTP，明示 `--db` 才進 stopped-service fenced break-glass | Reports |
| `report usage` | 查看機隊用量或指定 `--machine ID` 查看每日明細，支援文字、JSON 和 CSV | 報告 |
| `tailnet` | reconcile、stable-ID ignore/unignore；預設 HTTP，明示 `--db` 才進 stopped-service canonical service | Endpoint security > Tailnet |
| `prune` | retention preview/apply；預設 HTTP，明示 `--db` 才進 stopped-service canonical service | Tenant administration > Maintenance |
| `restore-drill` | restore preview/run/list/show；預設 HTTP，明示 `--db` 才進 stopped-service canonical service | Tenant administration > Maintenance；durable async operation/status 與 writer-fenced break-glass 已收斂 |
| `job list`, `job show`, `job evidence` | filtered global list、safe detail、typed bounded evidence（`--limit` 1..100） | Devices > Jobs；預設 deterministic discovery HTTP，僅明示 `--db` 進 stopped-service fenced break-glass |
| `audit [list]` | 稽核記錄含目前裝置名稱（`machine_name`）。使用 `--audit-id ID` 選取單筆記錄。 | Reports > Audit；預設 deterministic discovery HTTP，僅明示 `--db` 進 stopped-service fenced break-glass |
| `job create` | noop protocol drill | Devices > Diagnostics；Web、operator JSON、HTTP CLI 與 stopped-service `--db` 共用 canonical service |
| `deployment` | preview/create/list/show/continue/retry/abandon | Deployments；正常 read/preview 走 HTTP，四個 mutation 走 preview→private recovery→apply；只有明示 `--db` 才進 stopped-service canonical service |
| `artifact` | list/show/fetch；fetch list/show 為 operation status | Apps > Artifacts／Fetch／Operations；預設 deterministic discovery HTTP，只有明示 `--db` 進 stopped-service fenced break-glass；HTTP enqueue 有 private recovery receipt |
| `catalog` | package list/add、profile list/publish、machine assign/recover | Apps > Store／Profiles／Assignments；只走 deterministic discovery HTTP；每個 apply 先 preview，typed confirmation 後建立 private canonical recovery receipt；package／profile／assign／recover 完整輸出後才清除，broken pipe 保留原檔供重試 |

完整 command anchors：`cmd/clawctl-hub/main.go`、
`cmd/clawctl-hub/tickets.go`、`cmd/clawctl-hub/jobcmd.go`、`cmd/clawctl-hub/jobreadcmd.go`、
`cmd/clawctl-hub/deploymentcmd.go`、`cmd/clawctl-hub/artifactreadcmd.go`、
`cmd/clawctl-hub/artifactfetchcmd.go`、`cmd/clawctl-hub/auditcmd.go`、
`cmd/clawctl-hub/catalogcmd.go`、`cmd/clawctl-hub/catalogrecovery.go`、
`cmd/clawctl-hub/reportchangescmd.go`、`cmd/clawctl-hub/machinelifecyclecmd.go`。

## Delivery order and dependencies

| 優先 | Vertical slice | 原因 / 前置依賴 |
|---|---|---|
| Delivered | Shared list reads：Machines／Jobs／Deployments | 都有 safe DTO、共用 service、filters、bounded paging 與 creation-ceiling live keyset；都明列不是跨頁 snapshot |
| Delivered | Reports Changes typed safe read | Web／JSON／CLI 共用 operator service；Hub clock、transition/endpoint-delta 語意、safe DTO、bounded paging、retention/lifecycle/malformed coverage 已交付 |
| Delivered | Machine Lifecycle | Retire/restore 的 native read/preview/apply、獨立 revision、active-job blocker、atomic transition/idempotency/audit 及 UI/API/CLI parity 已交付；retained bearer/pending-ticket 恢復語意已明列；`c91695b` 已 live 驗收（retired→retired no-op 與 CLI/JSON replay） |
| Delivered | Noop protocol Diagnostics | Devices > Diagnostics、operator JSON 與 HTTP-first CLI 共用 fixed-spec preview/apply；revision、active-job occupancy、typed confirm、idempotency、atomic desired/job/receipt/audit 已交付；`c16d17c` 已 live 驗收 |
| Delivered | Deployment preview/create/continue/retry/abandon | 已共用 artifact provenance、target snapshot、promote lock、control revision、idempotency、audit 與 UI/API/CLI adapters；stable promotion 另逐 canary target 要求 active fleet-peer 的完整三規則 report |
| Delivered | Artifact list/detail/fetch operation + Updates read | Artifact catalog、fixed-origin async intake、durable recovery/fencing、Apps 的 Artifacts／Fetch／Operations 已具 API/UI/CLI adapters；Updates composition 已具 API/UI/strict operator client，全部共用 native services |
| Delivered | Standard Store / Profiles / Assignments | 已驗證 artifact → fixed Node/OpenClaw/Hermes/Claude Code/Codex/Grok/Antigravity/Linux BAT Server manifest → reviewed profile → dependency-expanded、可 supersede 的 machine assignment；Web、8 條 operator JSON routes、strict Go client 與 HTTP CLI 共用 native services；所有 apply 具 typed confirmation、idempotency、atomic audit 與 exact recovery |
| Delivered | Audit safe read | Reports > Audit 的 Web、JSON 與 CLI 共用 native operator service；具完整 filters、safe projection、creation-ceiling cursor 與 bounded denial sampling |
| Delivered | Jobs evidence disclosure | Web／JSON／CLI 共用 `operator.Service.JobEvidence` v6 typed bounded DTO（scrub、依欄位 `max_bytes` 截斷、1..100 筆）；HTML raw Store-model bridge 已拆；event/rejection 分辨 executor agent 與 Hub dependency scheduler，verification 保存 producer/role/authority 與 Hub received_at，legacy 明示未記錄；獨立段與派工段分開呈現，`independent_verifier` 由 live producer 證據推導 |
| Delivered | Machine systemd/run-summary/journal evidence disclosure | Web／JSON／CLI 共用 `operator.Service.MachineEvidence` v2 typed bounded DTO；systemd producer/two clocks/invalid、MainPID omission、state 非 outcome，以及文字的 producer/relay、redaction差異、read-failed/quiet/not-collected/undecodable 都明列；HTML 已拆掉 raw unit 與 free-text bridge 欄位；`ecb0175` 已 live 驗收 |
| Delivered | Machine credential/occupancy evidence disclosure | `MachineEvidence` 升為 v3；credential 六態／verification method／續期史／bounded peers 與 occupancy completed-run Hub-ledger aggregation 都有 producer、clocks、bounded text、total/truncated/invalid；active account ID、secret fields、profile/session/job/model/raw-error event details 結構性排除，HTML 的 `Store.Detail` credentials/occupancy bridge 已刪；`b5d86fc` 已 live 驗收 |
| Delivered | Machine OpenClaw/CLI evidence disclosure | `MachineEvidence` 升為 v4；OpenClaw install/runtime/DB 與 CLI tool rows 有 typed allowlist、clocks、paging/invalid、獨立版本來源/conflict 及 display-only raw version。專用 host path／DB location／PID 欄位排除，只留下 count/boolean/relationship；bounded reason/raw text 明列未做內容掃描。HTML 的 `Store.Detail.OpenClaw`／`CLITools` bridge 與 queries 已刪；`a45c022` 已 live 驗收 |
| Delivered | Machine monitor/identity/resources/recent-history typed detail | `MachineDetail` 升為 v3；24h/1000 check-ins、20 state spans、100 non-expiring identity hints 與 identity/resources observations 都有 bounded allowlist、agent/Hub clocks、unknown/invalid/truncated、machine-bearer producer 與 exclusion disclosure。Host identity/Tailscale IP 明示 included；connect/pending/expectation paths excluded；state reason display-only、不解析／不掃 path。HTML 與 human/JSON CLI 已改讀 typed sections；`12a5866` 已 live 驗收 |
| Delivered | Machine judgement/finding typed detail | `MachineDetail` 升為 v4；Hub-derived state/reason 與 100 筆 finding page 都有 bounded text、total/invalid/truncated 與明示 disclosure。Active judgement 鎖定 fleet state；retired retained diagnosis 明列 `affects_fleet_state=false`。文字不解析、不掃 path/secret，known dedicated secret fields 結構排除；HTML 與 human/JSON CLI 已改讀 typed judgement；`9a77c99` 已 live 驗收 |
| Delivered | Machine expectation/artifact/event typed detail | `MachineDetail` 升為 v5；unconfigured/read-failed/no-applicable 三態、50 條 display definitions、artifact stat 與 20-entry event enum/count pages 都有 clocks、unknown/invalid/truncated。Artifact freshness 不讀內容且不是 outcome；event failure enums 由 operator 宣告、不掃 free text，config-path 專用欄位/parser fields/raw content excluded；HTML 與 human/JSON CLI 已改讀 typed expectations；`7082e5d` 已 live 驗收 |
| Delivered | Machine pending enrollment typed HTML read | Device detail 的 pending card 改讀既有 `operator.Service.PendingEnrollToken`，與 `GET /v1/operator/machines/{id}/enrollment-token` 共用只含 identity/timestamps/expired 的 contract；token plaintext/hash 不進 page model，多張未兌換票或 malformed identity fail closed。`store.Detail.Pending` 與附帶 query 已刪；`faa0659` 已 live 驗收 |
| Delivered | Machine BAT connect typed BFF | Device detail 與 connect POST 共用 `MachineConnect` v1 typed projection；public detail v5 仍排除 coordinates，BFF 不另設 JSON route，HTTP decoded detail 也不能取得 private source。只接受 literal HTTPS IP、合法 port，以及 explicit listener 或最新 decoded identity IP；registry IP 僅展示、永不形成 URL。保留 observed/decoded/invalid、兩個 clocks、20-entry bound、bounded display text 與 producer/disclosure；credentials 排除、Hub 不做代理、invalid/unavailable fail closed。四種 button audit outcome 另由 operator service 固定 identity／shape，Web direct `RecordAudit` 為 0；audit 寫失敗不阻擋 redirect，copied URL 不在涵蓋內。HTML raw `Store.Detail` bridge 已刪；`c82de07`／`713f276` 已 live 驗收 |
| Delivered | Tailnet Settings | Web／operator JSON／strict client／HTTP-first CLI 共用 stable-ID reconcile 與 ignore preview/apply；source freshness、typed confirmation、expiry/revision、idempotency 與 atomic audit 具合約測試；`8abdd43`／`8df9d5a` 已 live 驗收 |
| Delivered | Retention Maintenance | 租戶管理 > 維護、operator JSON、strict client 與 HTTP-first `prune` 共用 policy/revision-bound preview/apply；typed destructive confirmation、protected-newest counts、idempotency，以及 delete/ledger/receipt/audit atomicity 已由合約測試固定；`320e0fb` 正式環境 read/preview 驗收完成，未為部署測試刪資料 |
| Delivered | Restore-drill Maintenance | 租戶管理 > 維護、operator JSON、strict client 與 HTTP-first `restore-drill` 共用 pinned-backup preview、durable async enqueue/list/detail；worker 在私有副本以正式 schema 驗證，startup/run-token fence、typed failure、idempotency 與 atomic operation/receipt/audit 已由合約測試固定；`b2dced9` 已正式部署並以 operation `d40a949ad11d569a45ba8f865f791c31` 完成非破壞演練與 replay 驗收 |
| Delivered | 派工（指名 verifier 驗某一張工作單）| 工作單頁面板、確認頁、operator JSON preview/apply、strict client 與 `verifier assign` 共用同一寫入契約；`verification_assignments` 沒有 claimed_at／lease／state 欄位。Fleet peer 要在最新派工後送齊三種必要規則，partial report 繼續 pending；其他 verifier kind 一列即可。Hub 不下發指令，verifier bearer 也看不到未指派的工作單 |
| Delivered | Independent actual-state verifier 與 stable promotion gate | agent-03 的 fleet-peer runner 以獨立 bearer／主機／SSH 路徑回報三條編譯在 binary 裡的規則；正常啟動的 15–20 秒 HTTP 窗口由 5 秒間隔、最多 30 秒 settling 吸收。工作單終態不等 verifier，stable 才逐 canary target 要求完整 report；`current_release` 另回結構化版號，Hub 對 canary exact version 判斷。Web／JSON／CLI 顯示十一種 gate state 與 exact 下一步 |
| Pending | Default 四 CLI＋BAT 釘版交付 | Claude Code、Codex、Grok、Antigravity 與 Linux BAT Server 已有官方 fetch、adapter、standard catalog、量測路徑與 Default AI CLIs per-OS profiles。跨平台實機驗收仍待完成 |
| Pending | Pinokio optional 庫 | 指派時釘版、升級 check + approve。本樹沒有 Pinokio catalog／adapter |
| Pending | Windows agent 最小切片 | 與 macOS 同為一等平台。本樹 Windows amd64／arm64 已可交叉編譯；credential ACL、user scheduled task installer／觀測、Task Scheduler 記錄摘要、Hub bootstrap 雙架構組與 Node runtime adapter 已接線；實機 enrollment 與 OpenClaw／Hermes 仍待完成 |
| P2 | Reports Tickets + Apps drilldowns | Tickets 的 exact upper bound、truncation/disclosure evidence 與 HTTP-first CLI 已交付；剩下統一 export/filter 與 resource/deployment linkage |

每個新的 operator mutation 在進 UI 前，都必須具備共用 validation、preview/impact、權限、
必要確認、idempotency/revision、structured audit，以及 API/UI/CLI parity tests。詳細 Definition
of Done 維持單一來源於 `docs/API-SURFACE.md`，本文件不重複實作規格。

Catalog scheduler: durable SQLite schedules and unique slot receipts; Hub ticks
at 30 seconds, skips overlap and unavailable targets, discards missed slots on
restart, and pauses changed script hashes with `script_changed`. Configuration
uses revision checks and preview/apply receipts. Scheduled jobs remain normal
`script_v1` jobs, audited as `scheduler:<name>` and attributed by schedule name.

BAT sweep report pilot: embedded `bat-sweep-report-v1`, read-only connector
calls from an admin-approved digest-pinned connector tree, structured JSON
classifications (excerpts off by default), bounded reads, fixed no-symlink mapping
and explicit unknown cleanup/Jev gates; disabled
hourly schedule example and [comparison runbook](runbooks/BAT-SWEEP-PILOT.md).

P2-01 disk policy security: JSON applies reject local-account sessions before
replay (local users apply through the reauthenticated UI); protection removals
require per-path digest-bound acknowledgement; MCP projects only path counts and
digests; sanitized decision reasons are retained on the approval ledger and audit.
See `docs/API-SURFACE.md` for the exact request fields and transport restrictions.

### P2-03 deep disk analysis

Delivered: pinned read catalog scanner, private typed chunk/complete channel,
30-day finalized / 24-hour incomplete report retention, audited conditional
minute slots, fresh strictly-above-policy pressure trigger, and shared six-hour
manual/weekly/pressure coalescing. The machine Disk UI previews/applies manual
reports and Sunday UTC templates with an explicit offset; the ranked viewer
filters the full report before pagination and uses human-readable sizes.
JSON and optional MCP `disk_report_get` expose sanitized display paths. Human
admins can inspect full paths in HTML. P2-04 adds exact human approval, rejection, quarantine and restore controls;
agent delegation remains deferred.

### P2-04 human quarantine contract

Exact manifests and consumed human approvals bind pinned quarantine/delete/restore
jobs. Human mutations require admin and fresh reauth; they are not token eligible.
MCP uses redacted projections; delegation remains deferred. Daily expiry
(`10 6 * * *` UTC) selects only due items from consumed original quarantine approvals
under the current policy. The assigned machine alone uploads private action receipts
and fetches signed grants. See [disk maintenance](MAINTENANCE-DISK-CLEAN.md#p2-04-human-decisions-quarantine-and-restore)
for routes, human UI, recovery, readiness and metrics.
### P2-05 timer handoff and disk alerts

Delivered: machine Ownership panel with local timer facts, canary agreement table,
reauthenticated handoff/rollback reviews and exact local commands; fleet Disk alerts
history and reason-bound acknowledgement; authenticated global alert banner;
MCP `disk_alerts_list`, `disk_ownership_get`; disk status and hub supervision counts.
Six JSON and four HTML operations are listed in
[API-SURFACE](API-SURFACE.md#timer-handoff-and-disk-alerts-p2-05).
Root helper is unavailable in the current adapter, so root remains local-owned.
Screenshots use generic fixture data under `docs/screenshots/phase2/p2-05/`.

## Fly self-deployment safety (ops only)

`ops/fly/deploy.sh` verifies fresh snapshots of all `clawctl_data` volumes before deployment and retries transient builder failures before fallback. This host operation adds no Hub web, API, MCP, or store contract. Human operators use the script; see [Fly deployment](DEPLOY-FLY.md) for the explicit snapshot bypass and recovery limits.

Fly post-deploy verification retries `/healthz`, `/version` (exact built commit), and `/setup` with configurable attempts/timeouts and capped backoff. Exit 2 distinguishes a completed deployment with failed verification. This changes only the existing ops workflow; no Hub UI/API/store contract changes. See [verification retries](DEPLOY-FLY.md#post-deploy-verification-retries).

## Sustained disk growth alerts

Humans configure growth thresholds on Disk policies and review critical growth
episodes on Disk alerts; machine detail and Disk pages show the top growing
mount, GB/hour, coverage, samples, and estimated hours to full. Empty states link
to configuration or explain the next agent observation. Acknowledgement,
notifications, retries, and recovery use existing disk alert flows. The operator
status API and path-digested MCP disk status expose the same evidence.

## 待處理事項

儀表板的「需要處理」列出尚無生效中決定的未結案項目。一台裝置可能有多個項目。「異常裝置」統計降級、無法連線、尚未報到或身分衝突的裝置。即使裝置顯示「在線」，只要有項目需要處理，就能從儀表板或裝置清單選取「查看發現與下一步」，開啟該裝置的佇列。若沒有使用中的裝置，可在「待處理事項」選取「註冊裝置」。

`/attention?machine=…` 可指定完整的裝置識別碼或顯示名稱。同名裝置會包含所有符合的註冊記錄，包括已退役的裝置。篩選條件無效時回傳 400，找不到裝置時回傳 404。其他佇列的數量涵蓋所有裝置。同一頁若有多台同名裝置，佇列、預覽、確認結果和收據都會在名稱後標示裝置識別碼的前八個字元。確認前請核對識別碼。預覽或提交遭拒時切換語言，會保留有效的裝置篩選條件並返回佇列。篩選條件無效時返回所有裝置的佇列。

主控台會移除理由前後的空白。確認時若項目或決定已變更，請查看各項目的目前狀態，再為仍可處理的項目選取「重新預覽」。套用後，只有執行操作的人員能看到該次收據，內容包括決定、裝置和問題或項目數量，以及恢復提醒的時間。重新開啟的項目會回到「需要處理」。再次查看收據時，若決定或期限已變更、決定已到期、項目已重新開啟或清除，或裝置已退役，收據會逐項顯示原操作時間及目前狀態。選取「在佇列中開啟」可查看該裝置的對應區段。

待處理事項依裝置列出 Hub 最近一次收到報到的時間。需要處理、已確認或延後的項目都會列出最近的同步結果與可用操作。無法取得後續步驟時，可由該項目開啟裝置頁面。儀表板、「待處理事項」及 `findings list` 頁尾會顯示正在確認的問題數量，以及最早一個問題可能列入清單的 30 秒時段，起訖時間以 UTC 顯示至秒。等待清除的項目仍列入計數。裝置退役時立即結案。每日摘要的首行和裝置名單都會計入所有未結案項目均已確認收到或延後處理的裝置。若 Hub 還在確認該裝置的新問題，摘要也會另列一行。每台裝置已確認收到或延後處理的項目數包含等待清除的項目。裝置明細列出尚未決定如何處理的原因，包括等待新證據或清除的項目。

儀表板、「檢查」（含「目標裝置」選單）和註冊報告中，同一頁有多筆同名註冊記錄時，名稱後會顯示各自裝置 ID 的前八個字元，即使記錄分屬不同區段也一樣。裝置清單中的問題與工具版本欄名、軟體清查和 `clawctl-hub report software` 的文字輸出也會以相同方式區分同名裝置，例如 `Fir · abcd1234`。

`GET /v1/operator/findings` 與 `clawctl-hub findings list --json` 列出尚未排除的問題和過去 14 天內已排除的項目。未結案的項目會列出最新證據、已知的清除時間、最近一次同步和操作人員目前可用的裝置操作。無法讀取操作時，僅該裝置的未結案項目帶有 `actions_unavailable: true`。已排除的項目沒有後續操作。未結案項目在報到時間已知時提供 `last_contact_at`，已結案項目省略此欄位及 `device_state`。找不到裝置時回傳 404 `MACHINE_NOT_FOUND`。`counts` 統計符合 `machine` 和 `code` 篩選條件的所有項目，不受 `status` 或分頁影響。`fleet_counts` 統計所有裝置。未指定裝置或問題代碼時，兩者相同。

兩者的 `confirming` 都會統計仍存在、尚未開立項目、沒有生效中決定且正在等待五分鐘確認的問題。重新啟動後仍待裝置回報的計時不列入計數。數量大於零時，`confirming_at` 是最早觀察到這些問題的時間加五分鐘（UTC）。數量為零時省略此欄位。Hub 在該時間起的 30 秒內檢查，若問題仍存在，就會列入「需要處理」。

決定包含操作人員的固定識別碼 `actor` 和顯示名稱 `actor_name`。管理員可一次選取最多 200 個項目，確認收到、延後處理或重新開啟。預覽中的 `current_decision` 和 `active_until` 顯示目前生效的決定和期限。套用結果中的這兩個欄位顯示請求完成後的決定和期限。若沒有生效中的決定（例如重新開啟後），則省略這兩個欄位。只有在請求結束了原本生效的決定時，套用結果才會在 `replaced_decision` 顯示該決定。

未結案項目會顯示該裝置最近一次的同步，除非該次同步在 Hub 首次發現問題之前就已結束。

`clawctl-hub findings list` 可用 `--machine ID|NAME` 指定裝置 ID 或完全相符的名稱。同名時會包含所有同名裝置。清單會在時間已知時以 UTC 顯示問題首次消失、最早可清除或裝置最近一次回報的時間，也會說明身分衝突造成的暫停評估。文字清單每一列都會在名稱後顯示裝置 ID 的前八個字元，例如 `Dune · a1b2c3d4`，即使該頁只有一筆也一樣。同一份預覽或收據中有多台同名裝置時，會顯示完整的裝置 ID，例如 `Dune (machine sample-device-a)`。CLI 會先檢查 `--status` 再送出要求。篩選條件或游標無效時，API 會以 400 `BAD_REQUEST` 指出需要修正的欄位。

預覽或套用決定、重新開啟項目時，400 `FINDING_NOT_OPEN`、400 `FINDING_NOT_QUIET` 和 412 `PRECONDITION_FAILED` 會依要求中的順序列出[各項目的目前狀態](API-SURFACE.zh-TW.md#問題處理決定的錯誤)。CLI 會以非零狀態碼結束。預覽時，CLI 和「待處理事項」會列出無法取得或仍需要處理的項目識別碼。只有已確認或延後處理的項目才能重新開啟。請執行 `clawctl-hub findings list --status quiet` 查看這些項目。確認時若狀態與預覽不符，會列出各項目的目前狀態。

## Agent no-progress loop episodes

| Capability | Human UI | Operator API / MCP | Coverage |
|---|---|---|---|
| Loop evidence and machine panel | Attention / Loops; machine detail | `GET /v1/operator/loops`; `loops_list` | Optional check-in activity; bundled agent reports heartbeat calls and observation-upload progress |
| Threshold and window | Admin form on Attention / Loops | Human UI only | Generic default >50 calls / 10 minutes; bounded sliding window |
| Acknowledge / resolve | Admin episode buttons | Human UI only | Ack preserves evidence; progress or manual resolution closes an episode; continued calls may reopen |

Legacy agents and uninstrumented tools have unknown coverage. The detector
excludes job-event prose from identical-call evidence. Empty states link to
machines and explain the reporting prerequisite. No process control or deployment
is performed by loop detection. See [API surface](API-SURFACE.md#loop-episodes-ui-first).

### TLS certificate expiry and SAN coverage

- **UI:** Tenant → Certificates (`/tenant/certificates`): add/edit/remove endpoint,
  concrete expected hostnames, owner/notes and warning-day thresholds; queue a
  probe; inspect issuer, SANs, missing names, verification errors, attempt and
  observation times, sorted days remaining and next action. Empty state leads to
  the add form. View reads; human Admin manages configuration.
- **Monitoring:** opt-in inventory (no default targets), hourly TLS-only probes,
  five-second timeout/four concurrent probes, system chain verification, correct
  DNS wildcard/IP SAN matching, default 30/14/7 expiry warnings, expired,
  chain-invalid, SAN-gap, probe-failed and stale evidence flags. Existing notifier
  ledger/backoff handles daily condition alerts. No certificate issuance or deploy.
- **Automation:** operator API CRUD/read and queued probes; MCP `certificate_list`
  and `certificate_get`. Shared operator service and atomic mutation auditing;
  revision checks protect edits and fence probes. See `docs/API-SURFACE.md`.
- **Tests:** generated certificates served by `httptest` TLS servers cover trust,
  expiry, wildcard depth and missing SANs; store tests cover revisions and retained
  evidence, and UI/API/MCP/client tests cover the operator workflows.

## Linux OOM kill attribution

- Human UI: machine detail **Recent OOM kills** with time, source, unit/container,
  process, optional memory pressure, and actionable missing-evidence guidance.
  Machines/fleet attention flags recent OOM evidence through a memory finding.
- Collection: bounded system journal parsing for systemd-oomd and kernel kills;
  cgroup v2 local oom_kill counter deltas after a baseline observation.
  Missing access/platform support is unknown, never proof of no kills.
- Read API: GET /v1/operator/machines/{id}/oom-kills, using the same operator
  service as the UI. Existing observation uploads remain schema-1 compatible.
- Limits: last hour, maximum 64 events, overlapping reports deduplicated;
  raw logs and command lines excluded. Counter evidence can overlap kernel
  evidence. The first counter read after agent startup establishes a baseline.
- MCP/operator-agent: read-only `machine_oom_kills` mirrors the human detail panel.

- **Host readiness:** fleet `/readiness` and machine-detail panel list pass/fail/unknown
  checks with concrete next actions and documentation links. An AI CLI that no assigned
  profile installs reads Not assigned instead of Fail. Administrators configure
  access path, scoped sudoers drop-in, and user backup service. Linux agents report
  typed facts; older agents/other OSes remain unknown. Hub derives heartbeat age and
  channel bindings. Read API: `GET /v1/operator/machines/{id}/readiness`.

## Updates and profile task guidance

- **Updates:** the overview gives humans an ordered Fetch → channel assignment →
  canary preview path. Artifact, channel, deployment, and preview empty states link
  to the prerequisite that can resolve them. New Deployment uses the same Fetch and
  Machines actions when no supported artifact candidate exists.
- **Profiles:** Apps → Profiles publishes a profile and Apps → Assignments applies it
  to a machine. Reports → 發佈與指派 is explicitly read-only and links back to both
  task pages. Empty Store/catalog/profile/assignment/operation states point to their
  next available UI action.
- These are navigation and copy contracts over existing UI/API capabilities; they do
  not add a writer or bypass preview/confirmation gates.

Readiness includes fleet expected CLIs and user units, inherited targets and
per-host counts in the read API/MCP. Linux repair is on by default when no fleet
profile has been saved; admins can save an explicit off setting in Fleet defaults.
Only listed expected user units can be acted on; an empty list does nothing.
Repair enables/starts only already-installed unmasked expected timers and
long-running user services, once per unit per hour per agent process; never
oneshot/static/indirect services, masked/not-found units, restart, sudo, system
scope or unit-file edits. Profile changes carry an atomic audit entry.

- **Host setup profile:** Machines → Configuration → Host setup profile edits
  optional Linux host choices; Admin form saves an atomic audit. A separate root
  applier consumes data from the unprivileged agent and repairs drift. The same
  profile and per-host reports are readable through the operator API and MCP
  `host_profile_get`. No managed defaults. See [HOST-PROFILE](HOST-PROFILE.md).

## One-command Linux and Windows join

Windows `amd64` and `arm64` endpoints can run `irm https://hub.example.com/join.ps1 | iex`
in an elevated PowerShell session under the intended agent account. The public
`GET /join.ps1` script templates the same HTTPS Hub URL and prints the join code,
approval page and expiry. Download it first to pass `-Hub`, `-LogFile` (default
`%ProgramData%\clawctl\join.log`) or `-JobsEnabled`. Windows defaults to
monitor-only (`jobs_enabled=false`) and installs a scheduled task that starts at boot.
It uses the approval's one-time enrollment token, verifies the approved SHA-256,
rejects archive traversal/links, and deletes temporary secrets. Windows joins
use public HTTPS without configuring Tailscale; Linux-only jobs remain blocked
at server dispatch and claim even when jobs are enabled. See the Windows
commands in [the Windows guide](WINDOWS-AGENT-VALIDATION.md#one-command-join).


有空位時，`/machines/join` 會顯示兩種 Linux 加入指令。20 個加入名額都用完時，頁面改為顯示最早的到期時間（UTC）。
頁面和 `clawctl-hub joins` 都會提示你核准或拒絕等待中的裝置，或等到請求到期。核准後，安裝程式領取核准或請求到期才會釋出名額。
輕點指令即可選取整段指令。以 agent 帳號執行
`curl -fsSL https://hub.example.com/join.sh | sudo bash`。若主機沒有 sudo，請以 root 執行
`curl -fsSL https://hub.example.com/join.sh | bash -s -- --user sample-agent`，
把 `sample-agent` 換成現有的非 root 帳號。公開的 `GET /join.sh` 使用已驗證的
HTTPS `CLAWCTL_PUBLIC_URL`，也可指定 `--hub` 與 `--user`。

檢視者可以讀取 `GET /v1/operator/joins`、唯讀 MCP 工具 `join_requests_list`
或執行 `clawctl-hub joins`（加上 `--json` 可取得相同的 API 文件）。清單不含憑證。
主控台和 `clawctl-hub joins` 顯示安裝程式最後聯絡的時間與核准狀態，包括已核准但尚未領取的請求。
`last_contact_at` 是安裝程式開始加入、下載套件或輪詢時最後一次聯絡 Hub 的時間。
Hub 重啟後，在安裝程式再次聯絡之前會省略此欄位。`installer_waiting` 表示最近
30 秒內有聯絡。兩個欄位都不影響 `preview_digest` 或決定的請求摘要。

請比對機器上的代碼。只有通過近期 MFA 驗證的人類管理員可透過
`POST /machines/join/decide` 核准或拒絕。表單不完整、未選擇裝置或未指定決定時，會回傳 HTTP 400，
保留主控台導覽並提供返回等待加入清單的連結。「核准」和「全部核准」須選擇「只監控」或「可管理」。
管理模式缺漏或無效時，主控台會回傳 HTTP 400，這次送出的裝置都不會核准。拒絕時可省略管理模式。
只有尚待核准且安裝程式在最近 30 秒內
曾聯絡 Hub 的請求才能核准。至少有兩筆符合條件時才顯示「全部核准」，並只使用這些請求的建議名稱。
建議名稱會將每個以連字號分隔的字首改成大寫。即使安裝程式已停止，也可以拒絕，
不必填寫顯示名稱。每個表單包含一次性的 `idempotency_key` 和檢視時的
`preview_digest`。Hub 會稽核決定，再次送出相同的表單會重播原結果。
請求狀態改變時會傳回 `REVISION_CONFLICT`，不再等待決定時會傳回
`JOIN_NOT_WAITING`。若安裝程式停止詢問，核准會傳回 HTTP 409
`JOIN_INSTALLER_NOT_WAITING`，不建立票券或名冊項目。請重新載入頁面，
若仍未收到詢問，請重新執行加入指令並核准新代碼。批次核准中途停止時，
先前核准的裝置仍維持核准，頁面會列出名稱。拒絕後，主控台會回到
`/machines/join?rejected=<代碼>`，列出被拒絕的代碼和它的主機。

機器使用 `POST /v1/join/start`、`POST /v1/join/poll` 和
`GET /v1/join/bundle/{arch}`。開始請求須符合 JSON 格式及大小限制，
每個來源 IP 每分鐘最多五次，整個 Hub 最多同時保留 20 筆等待或已核准的請求。
Hub 透過受信任的代理伺服器設定判斷來源 IP。代碼和 256 位元裝置密鑰有效期為
15 分鐘。開始回應的 `expires_in` 是剩餘的整秒數（新請求為 900）。
安裝程式從收到回應起計時，下載時間也算在內。輪詢無回應、收到 HTTP 429 或
5xx 時，每五秒重試一次，直到到期。收到 410 `approval_expired` 時會繼續輪詢。
核准內容只交付一次，Hub 同時將請求標為已領取。所有回應都使用 `no-store`。

若 Linux 安裝程式在送出開始請求時無法連上 Hub，會顯示
`No join code was received.`（未收到加入代碼），並以狀態碼 1 結束。
請確認這台機器能連上畫面中的 Hub 網址，再重新執行加入指令。

開始請求收到 HTTP 429 時不會建立加入代碼。來源 IP 超過上限時，
回應為 `{"error":"Too Many Requests"}` 和 `Retry-After: 60`。佇列已滿時，
回應為 `{"error":"JOIN_QUEUE_FULL"}`，`Retry-After` 為最早到期的請求
剩餘的秒數（1 到 900）。管理員可在 `/machines/join` 核准或拒絕等待中的請求。

The script downloads the bundle while pending, then checks its SHA-256 from
the approved payload before extraction. Bundle access requires the matching
pending/approved, unexpired device secret, OS and architecture; redemption ends
that authority. Secrets stay out of URLs, argv, logs and operator reads.
Windows bundle keys are `windows-amd64` and `windows-arm64`; `linux-amd64`
and `linux-arm64` select Linux, as do the legacy `amd64` and `arm64` keys.
Approval selects the digest by OS and architecture; cross-OS downloads fail.

若 Linux 裝置註冊後無法啟動 fleet applier，加入指令會以狀態碼 1 結束。
請執行 `systemctl status clawctl-fleet-apply.path clawctl-fleet-apply.timer` 檢查原因，
排除問題後[重新執行加入指令](AUTOPILOT.md#join-a-linux-machine-over-https)。
指令會啟動已停止的 applier 單元，不會要求新的加入代碼。

Enrollment tickets use the canonical operator service, are single-use and
last 600 seconds. Optional Hub-issued Tailscale keys for Linux joins are single-use,
non-ephemeral, pre-authorised, tagged (default `tag:fleet`) and last 600 seconds.
OAuth client configuration is optional; without it the machine joins without
Tailscale. Deployment env names are `CLAWCTL_TAILSCALE_OAUTH_CLIENT_ID`,
`CLAWCTL_TAILSCALE_OAUTH_CLIENT_SECRET`, and `CLAWCTL_TAILSCALE_JOIN_TAG`.
`CLAWCTL_TAILSCALE_API_BASE` is accepted only in test binaries; production
always uses the official API. The CLI reads its key using `--auth-key=file:...`.

SQLite stores only device-secret hashes and request metadata. Minted credentials
are held in process memory for at most ten minutes and deleted on redemption.

若 Hub 在交付前重啟，或核准已過期，請等安裝程式再次詢問，並在代碼到期前重新核准。
每次核准都會建立新的票券和註冊。未使用的票券會到期，原註冊會留在名冊上，直到管理員將它退役。

Join decisions and their secret-free
`join_approve` / `join_reject` audit rows commit together. Rows older than seven
days past expiry are pruned lazily on start/list, without changing ledger retention.

## New disk setup

Delivered: machine **Disks** panel, readiness count/link, human approval and
pending cancellation, Linux check-in delivery and result receipts, strict operator
read client and read-only MCP `machine_disks`. Root execution accepts only empty,
identified disks and ext4/xfs; there is no wipe, force, overwrite or reuse option.
Fixture validation does not constitute real hardware acceptance. See
[HOST-PROFILE](HOST-PROFILE.md#new-disk-setup).
