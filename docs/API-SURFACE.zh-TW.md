# API / UI / CLI 能力盤點

這是 2026-12-12 的繁體中文原文，之後不再更新；最新內容請看英文版 [API-SURFACE.md](API-SURFACE.md)。

> 這是控制面 parity 的帳本，不是行銷功能表。只要正常操作仍只有 CLI，
> 就留在「缺口」欄；高風險不是把入口藏起來，而是補 RBAC、preview、確認、
> 冪等與 audit。共同成功語意見 [CONTROL-PLANE-CONTRACT.md](CONTROL-PLANE-CONTRACT.md)。
> 逐一對照 498 個 HTTP operations（44 non-operator＋454 operator；217 條 operator JSON）、
> native Store、UI／CLI 與 Intune-style submenu 的完整清單，
> 見 [FEATURE-INVENTORY.md](FEATURE-INVENTORY.md)。

The [OpenAPI 3.1 description of the operator API](openapi/operator-v1.json) covers every
operator JSON route: parameters, request bodies, success responses, the shared error
envelope, and the service-token and local-session security schemes. It is generated from
the route table and Go types by `TestOperatorOpenAPIDocumentIsGenerated`, and
`TestOperatorOpenAPIDocumentMatchesRouter` fails when the router and the document disagree.
`TestOperatorOpenAPIFullSchemasMatchHubResponses` validates full read schemas, including audit events, against
responses from a store-backed Hub and rejects fields the document does not list.
A running Hub serves the same document at `GET /v1/operator/openapi.json`.

操作人員與代理程式送出的 JSON 欄位型別錯誤時，HTTP 400 `BAD_REQUEST` 會指出該改哪個欄位。例如 `{"item_ids":["x"]}` 會收到 `Set item_ids.0 to a whole number.`，陣列位置從零開始。內容不是單一 JSON 物件或不完整時，訊息為 `Send the request body as one valid JSON object.`。讀取失敗時，訊息為 `The request body could not be read. Send the request again.`。

The additional provider-authenticated `POST /v1/channels/{id}/inbound` operation
is off by default and uses its own signature/secret boundary. See [CHANNELS.md](CHANNELS.md).

## Public local-account routes (Autopilot)

這六項操作已計入上方的 498 項操作（44 項 non-operator、454 項 operator）。功能清單與控制面合約排除這六項公開帳號操作，共計 492 項。在 `tailscale` 模式下，帳號路由回傳 404。在 `local` 或 `both` 模式下，這些路由將 Host 限定為 `CLAWCTL_PUBLIC_URL`，使用鎖定的安全標頭和 Go CrossOriginProtection，無須既有的操作人員工作階段。

| Method | Route | Authority / behavior |
|---|---|---|
| `GET`, `POST` | `/setup` | First account only; POST requires setup code, username and password, creates a session, and redirects to automatic TOTP enrollment. Returns 404 after an admin exists. |
| `GET`, `POST` | `/login` | Form and password authentication; creates a local session, or a five-minute source-bound pending login when MFA is enabled. Login/setup POSTs share resolved client-key limit 10/minute, burst 5. |
| `POST` | `/login/mfa` | Requires pending login cookie plus authenticator or unused recovery code; same resolved client-key limiter and per-(account, client key) lockout as password login. 10 consecutive second-factor failures across all client keys lock authenticator codes for the account for one hour; recovery codes still complete login. |
| `POST` | `/logout` | Revokes the presented session, clears cookie, redirects to login. |

| Method | Operator download route | Authority / behavior |
|---|---|---|
| `POST` | `/machines/{id}/keyed-installer` | 需有 Admin 權限，套用鎖定的瀏覽器安全設定與 CSRF 檢查。表單提供 `token` 和套件鍵 `arch`（Linux 使用 `amd64` / `arm64`，macOS 使用 `darwin-amd64` / `darwin-arm64`）。回傳禁止快取的封裝檔，內含 Hub URL 和待兌換的一次性權杖。下載時不兌換權杖。已計入上方的 operator 總數。 |

In local mode operator routes use a local admin session, including `/metrics`; in `both`, sessions precede eligible WhoIs fallback. Forwarded identity headers and machine/verifier bearers never authorize operators. The Tailscale-specific explanations below describe the advanced mode. See [Autopilot](AUTOPILOT.md) for setup, expiry, lockout and recovery.

## 1. 四個 plane 不混權限

| Plane | 呼叫者 | 目前邊界 | 用途 |
|---|---|---|---|
| Agent transport | endpoint `clawctl-agent` | enroll 之後使用 per-machine bearer | 心跳、觀測、領單、lease、event、verification、artifact |
| Operator | Web、CLI、automation | direct tailnet + LocalAPI `WhoIsForIP` + exact grants app capability；browser write 再經 stdlib CSRF | console read、desired state 與編排寫入 |
| Verifier transport | 獨立 verifier（external job runner／fleet peer／hub prober）| 註冊時一次性發放的 per-verifier bearer；與 machine bearer 是不同表、不同 hash namespace | 只寫跨故障域驗證證據 |
| Read / telemetry | Prometheus、deadman | `GET /metrics` requires the operator `view` grant; a managed machine receives 403. `GET /healthz` stays a content-free public probe | health、metrics |

Machine bearer、verifier bearer 與 operator credential 三者互不承認：machine bearer 送到 `POST /v1/verifications` 回 401，verifier bearer 送到 `POST /v1/jobs/{id}/verifications` 也回 401，兩個 bearer 都不能當 operator credential。Operator route 不解析 `Authorization`，
而是逐 request 問 tailscaled 並驗 route manifest 對應的 `view`／`operate`／`admin`
fixed capability。四者沒有程式內繼承。typed display name 仍是防誤觸，不是登入；
Tailscale 證明 node 與登入該 node 的 owner，不是 fresh keyboard/MFA assertion。
完整契約見 [OPERATOR-AUTH.md](OPERATOR-AUTH.md)。

Operator auth boundary、Tailscale grant、deterministic CLI discovery 與 writer fence 已由
`bf39c04` 上線；enroll-token slice 亦由 `88fb5ff` 在 live Hub 驗收。部署證據的最新實機紀錄是私人工作筆記，不在這個公開倉庫。

## 2. 現有 JSON HTTP surface

### Agent transport

| Method | Route | Authority | 語意 |
|---|---|---|---|
| `POST` | `/v1/enrollments` | one-time enroll token | 建立 machine credential |
| `POST` | `/v1/checkins` | machine bearer | 心跳與 agent instance。啟用錯誤收集時，回應包含 `"error_ingest":true`。 |
| `POST` | `/v1/observations:batch` | machine bearer | append actual-state observation |
| `POST` | `/v1/usage/batches` | machine bearer | 追加 Claude Code 用量時段 |
| `GET` | `/v1/ai-policy/helper/{target}` | `expires`, `sig` | 下載指定平台的政策輔助程式。簽署連結有效一小時，Hub 重新啟動後失效。 |
| `GET` | `/v1/ai-policy/restore-grants/{job_id}` | machine bearer | 取得執行中工作的簽署核准，回應為 `no-store`。 |
| `POST` | `/api/v1/machines/{id}/errors` | 機器 Bearer 憑證 | 開啟收集後，欄位無效時會[拒收整批記錄](ERROR_API.zh-TW.md#上傳)，回傳 HTTP 400 `INVALID_RECORD`，列出從 1 起算的記錄位置和欄位規則，例如 `Record 2: ts is required.` |
| `GET` | `/v1/jobs/next` | machine bearer | 只取自己的下一張單；回應帶 resource kind/ID、revision、spec 與 artifact digest；合規性動作生效中的機器回 `204`，停發解除後即可再次領取 |
| `POST` | `/v1/agent/credential` | machine bearer, current credential only | Exchange the current credential for a new one, only while an operator-requested rotation waits; a replaced credential inside its 10-minute overlap, an unused new one, or no waiting rotation gets `409 CREDENTIAL_ROTATION_NOT_REQUESTED`. Strict `{"schema_version":1}` body; the new credential is returned once with `no-store`, and the Hub keeps only its hash. Asking again before the Agent uses it replaces the unused one |
| `GET` | `/v1/agent/readiness` | machine bearer | 回傳這個 credential 對應 machine ID 的最新 Hub-owned check-in receipt，以及最新 agent-measured identity evidence 的 `identity_received_at`（Hub 時鐘）、`identity_measured_at`（agent 時鐘）、OS、arch，四欄來自同筆已存證據；macOS bootstrap 用 agent 量測時間與本機啟動時間比較，確認新證據已落帳且解析為執行中 binary 的 darwin/arch、同時 exact process 與 fixed sync executor capability 已回讀後成功；缺少量測時間時仍待證據；舊 agent 的 capability 保持未回報 |
| `POST` | `/v1/jobs/{id}/claims` | machine bearer + lease rules | 認領工作單 |
| `POST` | `/v1/jobs/{id}/lease:renew` | machine bearer + fencing token | 續租 |
| `POST` | `/v1/jobs/{id}/events` | machine bearer + fencing token | append executor event；同 seq 不同 canonical body 回 `409 JOB_EVENT_CONFLICT` |
| `POST` | `/v1/jobs/{id}/verifications` | machine bearer + fencing token | append verification evidence |
| `POST` | `/v1/jobs/{id}/complete` | machine bearer + fencing token | 要求 Hub 依 evidence 收終態 |
| `POST` | `/v1/jobs/{id}/reject` | machine bearer + fencing token | activation 前拒單 |
| `GET` | `/v1/capabilities` | machine bearer | 協定能力協商 |
| `GET`, `HEAD` | `/v1/artifacts/{sha256}` | machine bearer + active exact job/digest binding | 只下載該 machine 當前 active job 綁定的 Hub artifact；不提供 catalog enumeration 或 path substitution |
| `GET` | `/v1/ops-manifests/{id}` | assigned machine bearer; running exact job, live lease, manifest digest, consumed approval and current policy | Strict `job_id`/`digest` query. No-store signed private grant; helper verifies independently pinned local public key and renews before every mutation. Default signing authority is absent. |

### Verifier transport

| Method | Route | Authority | 語意 |
|---|---|---|---|
| `POST` | `/v1/verifications` | verifier bearer | append 跨故障域驗證證據。Verifier write `schema_version=2`；通過的 `openclaw.current_release` 必須帶結構化 `observed_version`，失敗列與其他 rule 禁帶。INSERT…SELECT 內以 `verifiers.failure_domain <> jobs.machine_id` 為條件，同故障域或憑證已撤銷都回 `403 VERIFIER_NOT_ELIGIBLE` 且零列寫入；不收 lease token，也不改 lease、不參與 `Store.CompleteJob` 的完成判定 |
| `GET` | `/v1/verification-assignments` | verifier bearer | 只回 operator 明確指派給這個 credential、且工作單已終態、尚未有自己證據的派工。沒有 filter 參數，也沒有「我有資格驗哪些」的列舉：separation rule 允許的範圍是整個機隊少一台，那正是這個平面不該提供的枚舉。回應只帶 assignment/job/machine 識別與指派時間，沒有 rule、command 或 artifact digest |

Verifier bearer 只開這兩條 route。它不能領單、不能續租、不能報 event、不能收終態，
也不能讀任何 operator 讀模型，更不會從 Hub 收到要執行的指令 —— 一個會跑 Hub 下發指令的
verifier 不是第二個判斷，是一條用單一 bearer 控管的遠端執行管道。Hub 主機已入冊時，`hub_prober` 的 failure domain 必須等於
它在同一份 registry 的 machine ID，因此「peer 驗自己」與「hub prober 驗 Hub 自己」是同一個比較，
不是兩條特例；只有 Hub 主機完全不在名冊上時才接受字面值 `hub`。

### Operator

執行 `clawctl-hub job create` 時，請以 `--machine <machine-id>` 指定從 `clawctl-hub machines list` 查到的裝置 ID。使用 `--db` 時也可指定唯一的顯示名稱。

noop、裝置同步與收集診斷的預覽，在裝置依裝置頁的同一規則超過報到期限時，回傳 `not_reporting_since`（裝置最後一次報到時間）。工作單在裝置下次向 Hub 詢問工作時開始，逾時從開始時起算。裝置仍在報到時沒有這個欄位；它不屬於 `preview_digest`。合規性原則正在停發這台裝置的工作單時，同樣的預覽回傳 `compliance_hold`，內含 `policy_id`、`policy_revision` 與 `unmet`。`unmet` 只列出未通過且會觸發停發的規則。工作單等到停發解除後才開始。沒有停發時沒有這個欄位，它也不屬於 `preview_digest`。

`clawctl-hub machines show <name-or-id>` 和所有使用 `--machine` 的 `clawctl-hub machine` 子指令都接受裝置 ID 或完全相符的顯示名稱。透過 HTTP 查詢時，ID 或名稱以 UTF-8 編碼計算最多 256 位元組，前後不得有空白，也不得含控制字元或格式字元。ID 優先。透過 HTTP 查名稱需要 `view` 權限。同名時會列出所有相符的 ID（含已退場的裝置）。在原指令中以其中一個 ID 取代名稱，例如 `machines show <id>` 或 `machine timeline --machine <id>`。查無裝置時，請執行 `clawctl-hub machines list`。確認身分時，`machine identity` 先顯示結果，只有可以重試的失敗才會顯示重試指示。
接受身分後，稽核記錄、事件時間軸及匯出的時間軸 CSV 會列出每個身分首次與最後回報的時間（UTC）、回報次數，並標示保留的身分。
若裝置沒有身分衝突，預覽與套用的 API 都會傳回 HTTP 409 `IDENTITY_NO_CONFLICT`。CLI 顯示 `<裝置名稱> has no identity conflict. Nothing changed.`。若無法取得名稱，則顯示 `--machine` 指定的值。

| Method | Route | UI | CLI transport | 現況 |
|---|---|---|---|---|
| `GET` | `/v1/operator/machines` | All devices 與 Dashboard SSR 直接共用 in-process operator service | `machines` 預設由 explicit URL → env → `operator.json` discovery 走 HTTP；`--db` 僅 stopped-service break-glass，且 workload policy identity 必須與 Hub 最後發布值一致 | `schema_version=2`；exact machine/display、repeatable state、lifecycle/reporting/channel、1..100 limit 與 filter-bound cursor；registry creation ceiling + live health，不是 snapshot；safe presentation DTO；分母只看 active/retired，頂層 legacy `expected` 數必須等於 `active`，逐列 legacy `expected` 不參與重數；不接受沒有可管理 producer 的 `expected` filter |
| `GET` | `/v1/operator/stale-machines` | Devices > 名冊整理（`/machines/lifecycle`）共用同一 operator service | `clawctl-operator call stale_machines_list`／MCP `stale_machines_list`；整批退役用 host-local `clawctl-hub machine retire-stale` | `view`；只讀、`Cache-Control: no-store`。沿用 `store.StaleMachineCandidates` 的資格（未完成註冊、從未 check-in、建立滿 1 小時、無有效 ticket／pending join，且同名有回報的 active 裝置或建立滿 24 小時）；每頁最多 100 筆、`created_at`＋`machine_id` live keyset `cursor`／`next_cursor`；同名裝置 ID 每筆最多 100 個，以 `related_truncated` 標示。不退役、不刪除 |
| `GET` | `/v1/operator/machines/{id}` | machine detail SSR 的 judgement、expectations/artifact/event evidence、monitor、identity、resources、check-in/state history 直接共用 in-process typed service；pending card 另讀 dedicated typed operator service，BAT connect 另讀 coordinate-bearing `MachineConnect` v1 BFF projection；不再有 raw Store bridge | `machines show <name-or-id>`（也可用 `machine show`） 預設走 discovery HTTP，human／JSON 都讀同一 DTO | `schema_version=6` explicit bounded allowlist（v6：resources 的記憶體與負載改成 typed absence —— `mem_measured` 由 Hub 從「總量為 0 不可能是量測結果」推導，`load_1m` 可為 null 因為 0.00 是合法的已量到值）：Hub judgement 含 4 KiB reason 與最多 100 筆 findings；expectations 分開保留 unconfigured／config read failure／configured-but-no-applicable-rules，最多 50 條 display definitions。Artifact observation 明列 observed/decoded/invalid/read_failed/exists/mtime 與 agent/Hub clocks；event evidence 最多各 20 個 operator-declared failure enums、declared／undeclared counts，另保留 partial coverage、malformed、unknown 與 truthful total/invalid/truncated。Artifact freshness probe 不讀內容且不等於 work outcome；event observer 只解析人宣告的結構化 enum 欄位，不掃 free text 關鍵字，raw content 不進 DTO。Config path 專用欄位與 parser 欄位結構性 excluded，但 artifact path 與 bounded why/error 是 display-only、可能含嵌入路徑，不做 path/secret 掃描／遮罩；known dedicated secret fields 仍由結構排除。Active judgement 須與 fleet state 相等；retired 保留 diagnosis 但 `affects_fleet_state=false`。心跳固定 24h／1000 筆、狀態歷史 20 段、identity hints 100 筆；producer 是 machine-bearer observer agent、非獨立 verifier，存活只採 Hub received_at。monitor 的 `checkin_interval_seconds` 是 Hub 判定這台用的報到間隔；`unreachable_at` 是再沒有報到就判定失聯的時間，和 judgement 用同一個期限，第一次報到前不出現。BAT URL/argv/listener 與 pending enrollment 仍 excluded；HTML 的 pending metadata 改由 `/enrollment-token` 同一 service contract 提供、不回 token/hash；BAT HTML 另用不設 HTTP route 的 `MachineConnect` v1，保留 observed/decoded/invalid、agent/Hub clocks、20 個 listener 上限、bounded argv/why、producer 與 coordinate source；URL 只從 explicit non-loopback listener 或最新 decoded identity Tailscale IP 形成，永不 fallback 到 enrollment-time registry IP |
| `GET` | `/v1/operator/machines/{id}/evidence` | machine detail 的 OpenClaw、CLI tools、credentials、occupancy、systemd observations、run summaries／journals 由同一 in-process service 的 typed evidence 渲染，不再經 `Store.Detail` raw 欄位 | `machines evidence <machine-id>` 預設走 discovery HTTP；`--db` 僅 stopped-service break-glass | `schema_version=6` typed bounded disclosure；OpenClaw/CLI 分開保留 CLI/gateway/upstream/running/package sources 與 source conflict，不折成單一版本；unsupported raw version 只顯示、不解析。專用 host path、DB location 與 process ID 欄位結構性排除，只公開 observed/count/boolean 及由 agent 路徑座標推導的 `same|different` relationship；CLI tool 另帶 `process_scan`（`complete`／`restricted`／`unavailable`／空字串＝舊 agent）說出這一輪的 process 掃描本身有沒有跑完，掃描沒跑完時 `running_reason` 不得被讀成「沒有在跑」；bounded reason/raw text 不做 path/PID/secret 掃描或遮罩。Credentials 明列六態、驗證方法、續期史／bounded peers 與 agent/Hub clocks，但 status 不等於 session validity，active account ID／secret fields 結構性排除；occupancy 只由完成回合的 append-only Hub ledger 聚合，保留上游 provider/source、不用 process、不分類 error，profile/session/job/model/raw error 等 event details 結構性排除，另列 latest scan 的 rows_seen／rows_without_provider 與 clocks。Systemd unit/name/state/restart/two clocks 與 summary/journal 各段同樣有 1..100 筆、truthful total/truncated/invalid；volatile MainPID 排除且 `active/running` 不是 work outcome。所有文字逐欄 scrub/截斷並帶 bytes/truncated/issues；另分 observed/decoded/db_observed、read_failed/quiet/not-collected/undecodable，固定揭露 producer/relay、machine-bearer authority、非獨立驗證及各段 redaction 差異 |
| `GET` | `/v1/operator/machines/{id}/safe` | machine detail 的 **Bot view** 直接渲染同一份 JSON projection，讓人先稽核 bot 將看到的內容 | MCP/operator-agent `machine_safe_detail` | `view`；`Cache-Control: no-store`；不接受 query。把上述 detail 與 evidence DTO 組成 detached JSON tree，再遞迴 scrub 每一個 string value；遮罩 credential assignment、Authorization/Bearer、常見 provider token prefix、PEM private key、userinfo URL、JWT 與長度至少 20、Shannon entropy 至少 4 bits/byte 的 token。回 `redactions` replacement count、`redacted`、sorted unique `redaction_flags` 與 `scrubber_version`。這是 heuristic defense-in-depth，不是無 secret 證明；長而多樣的 path component 可能 false positive，普通 path、UUID、hex SHA-256 fixture 保留。Route 在 service-token manifest 可明示 opt in，**不在 Hermes default preset**；原 human detail/evidence 不變。 |
| `GET` | `/v1/operator/jobs` | `/jobs` SSR 直接共用 in-process operator service | `job list` 預設由 explicit URL → env → `operator.json` discovery 走 HTTP；`--db` 僅 stopped-service break-glass | machine/state/deployment/resource filters、1..100 limit、opaque cursor；safe DTO 與 creation-ceiling live keyset |
| `GET` | `/v1/operator/jobs/{id}` | `/jobs/{id}` SSR 共用同一 in-process service 的 safe detail | `job show <job-id>` 預設走 discovery HTTP | safe detail 只回 desired/event/verification metadata，不回 raw evidence |
| `GET` | `/v1/operator/jobs/{id}/evidence` | `/jobs/{id}` SSR 以同一 in-process service 的 typed evidence 渲染，不再有 raw Store-model bridge | `job evidence <job-id>` 預設走 discovery HTTP；`--db` 僅 stopped-service break-glass | `schema_version=6` typed、bounded disclosure：desired spec、event metadata＋payload byte 數、window 內最後一筆 rejected 的 code/detail、verification rule/command/stdout/stderr；每欄經 invalid UTF-8/control/Cf scrub，並以該欄自報的 `max_bytes` 截斷（spec/command/stdout/stderr 16 KiB、rule_id 256、reported_phase 與 rejection code 64），帶 bytes/truncated/issues；`disclosure.max_field_bytes` 是各欄上限的最大值，不是逐欄承諾；每段 1..100 筆並標 total/truncated。Event producer 可為 machine-bearer `executor_agent`，或依賴失敗時的 `hub_scheduler`／`dependency_graph`；rejection 連同同一 producer projection。新 event/verification row 保存 producer ID/kind、evidence role、authority 與 `provenance_recorded=true`，verification 另存 Hub `received_at`；legacy row 保留 `provenance_recorded=false`，legacy verification 的 `received_at=null`。Executor 段的 verification role 仍只有 executor。`independent` 是獨立的第二段：verdict 是 absent／producer_revoked／digest_mismatch／release_mismatch／stale／failed／release_unreported／passed 八選一，依此優先序取第一個成立者；每列帶 producer 的 kind／verifier ID／display name／failure domain／state、`verifier_bearer` authority 與 `independent_verifier` role，並同時保留 verifier 自報的 `reported_verified_at` 與 Hub 的 `received_at`。`observed_digest` 與工作單 digest 的比較只由 Hub 計算成 `digest_matches_job`；`observed_version` 只綁通過的 `openclaw.current_release`，並由 Hub 對 desired spec 的 exact OpenClaw 版號算出 `version_matches_job`，兩者都不採信 verifier 的結論，也不解析 stdout。`total` 是證據列數，`live_producers` 是仍有效的 distinct verifier 身分數；同一 verifier 的多條規則或多次派工不會膨脹 producer 數。`disclosure.independent_verifier` 由這張單的 live producer 數計算，不是常數；它為 true 也不改變工作單完成 gate——`Store.CompleteJob` 仍只採 executor 證據；stable promotion 另用 fleet-peer 完整 report 與 exact version 判斷。`independent.assignments` 每一列說明誰被指派、何時指派、以及四種互斥狀態之一（`reported`／`producer_revoked`／`waiting_for_job`／`awaiting_report`），讓 `absent` 這個 verdict 分得出「沒有人被指派」與「有人被指派但還沒回報」。Fleet peer 要該次派工後三個必要 rule ID 全到齊才是 reported；狀態由既有事實推導，沒有 state 欄位可以被宣告成完成。不回 raw payload、lease token 或 `created_by` |
| `POST` | `/v1/operator/machines/{id}/diagnostic-noop-preview` | Devices > Diagnostics 的確認頁 | `job create --kind noop --machine <id> --preview` | `operate`；綁 machine lifecycle、最新 heartbeat 的 `jobs_enabled`、active-job occupancy、timeout 與固定 noop spec；execution 未回報或未啟用時回 typed blocker |
| `POST` | `/v1/operator/machines/{id}/diagnostic-noop-jobs` | typed machine-name confirm 後建立並導向 job detail | `job create --kind noop --machine <id> --confirm-name <name> --reason <reason>` | `operate`；desired state、job、immutable receipt 與 audit 同一 transaction；fresh `201`、replay `200`，回 Location 與 revision ETag |
| `GET` | `/v1/operator/artifacts` | Apps > Artifacts；Updates 亦消費同一 read model | `artifact list` 預設走 discovery HTTP；`--db` 僅 stopped-service break-glass | status/version/limit/filter-bound cursor；bounded no-follow metadata-only scan，list 的 `available_unverified` 不代表本 request 已 hash bytes |
| `GET` | `/v1/operator/artifacts/{artifact_id}` | Artifact detail | `artifact show <artifact-id>` 預設走 discovery HTTP | canonical identity 可為 64 位小寫 SHA-256，或 isolated malformed evidence 的 `invalid-<64hex>`；以已開啟的 no-follow descriptor 檢查，可信材料完整重算 SHA-256 且相符才回 `ready`／`verified_at`，並與 deployment preview/apply 共用單目錄限流及 request cancellation；safe DTO 不回 URL、path 或 fetched-by identity |
| `GET` | `/v1/operator/catalog-manifests` | Apps > Store package list | `catalog package list` | `view`；package/kind/limit/filter-bound cursor；public DTO 只回 canonical manifest、digest 與 publication time |
| `POST` | `/v1/operator/catalog-manifests/standard-preview` | Store package settings → review | `catalog package add --preview` | `admin`；從已驗證 artifact 產生固定 Node/OpenClaw/Hermes/Claude Code/Codex/Grok/Antigravity/Linux BAT Server manifest；OpenClaw 綁 exact 已發布 Node；OpenClaw/Hermes 固定互斥且同屬 `primary-agent-runtime` exclusive group |
| `POST` | `/v1/operator/catalog-manifests` | Store typed package/version confirm | `catalog package add` preview→private recovery→apply | `admin`；重新完整驗證 artifact；manifest、immutable receipt 與 audit 同 transaction；fresh `201`，replay/already-published `200` |
| `GET` | `/v1/operator/machine-profiles` | Apps > Profiles list | `catalog profile list` | `view`；profile/limit/filter-bound cursor；只回 public profile、digest 與 publication time |
| `POST` | `/v1/operator/machine-profiles/preview` | Profile settings → review | `catalog profile publish --preview` | `admin`；完整驗證所選 packages 並回 canonical profile/digest |
| `POST` | `/v1/operator/machine-profiles` | typed profile/revision confirm | `catalog profile publish` preview→private recovery→apply | `admin`；profile、immutable receipt 與 audit 同 transaction；fresh `201`，replay/already-published `200` |
| `POST` | `/v1/operator/machine-profiles/default-preview` | Apps > Profiles > Default AI CLIs → review | `catalog profile default --preview` | `admin`；body `{}`；每個 package 取 Store 最高數字版本的 artifact，完整驗證後回 manifests、缺少的 packages、`default-ai-clis-<os>`（linux、darwin、windows）profiles 與 preview digest；內容不變時 revision 與 digest 不變，較新版本只會成為下一個 revision |
| `POST` | `/v1/operator/machine-profiles/defaults` | typed `default-ai-clis` confirm | `catalog profile default` preview→private recovery→apply；`catalog recover` 以原 key/request 回放 | `admin`；body `confirm_profile_set`、`preview_digest`、`reason`＋`Idempotency-Key`；每個 manifest 與 profile 走各自 reviewed publish、receipt 與 audit，子步驟 key 由 request key 衍生；缺 artifact `400 CATALOG_ARTIFACT_UNAVAILABLE`、預覽過期 `412`、確認不符 `428`；有新 profile `201`，全部已發布或 replay `200` |
| `POST` | `/v1/operator/machines/{id}/profile-assignment-preview` | Apps > Assignments settings → review | `catalog assign --preview` | `admin`；綁 exact active machine/platform/profile，解析完整 dependency order、prerequisites、job 數與 blockers |
| `POST` | `/v1/operator/machines/{id}/profile-assignments` | typed machine-name confirm | `catalog assign` preview→private recovery→apply；`catalog recover --recovery-file` 以原 key/request 回放，不重新 preview；完整輸出後才清除 recovery，輸出中斷保留原檔 | `admin`；一個 transaction 建立 dependency-ordered desired states、jobs、edges、receipt 與 audit；fresh `201`、already assigned／replay `200`；過期預覽 `412`，拒絕回放保留原 code；空 `prerequisite_packages` 回 `[]` |
| `POST` | `/v1/operator/artifact-fetches/preview` | Apps > Fetch settings → review | `artifact fetch PACKAGE@VERSION --preview` | `admin`；OpenClaw 綁 npm tarball SHA-512／engine；Node runtime 綁 nodejs.org checksums 與 deterministic multiarch bundle；Hermes 綁 Docker Hub official image index、完整 Linux amd64/arm64 OCI descriptor closure 與 deterministic bundle policy；Claude Code 綁 downloads.claude.ai manifest；Codex 綁 releases.openai.com `release.json`；Grok 綁 registry.npmjs.org 的 `@xai-official/grok`；Antigravity 綁官方 manifest origin；BAT Server 綁 api.github.com 的 GitHub release |
| `POST` | `/v1/operator/artifact-fetches` | typed package/version confirm | `artifact fetch` preview→private recovery→enqueue；可 `--wait` | `admin`；durable async enqueue，fresh/replay success 均為 `202`，replay 另有 header/body evidence；operation、immutable idempotency receipt 與原始 audit 同 transaction |
| `GET` | `/v1/operator/artifact-fetches` | Apps > Operations | `artifact fetch list` 預設走 discovery HTTP | state/name/version filters；safe durable operation ledger，不回 tarball URL、run token、idempotency key、request digest 或 private reason |
| `GET` | `/v1/operator/artifact-fetches/{id}` | Fetch operation detail | `artifact fetch show <operation-id>` 預設走 discovery HTTP | queued/running/succeeded/failed、phase、monotonic progress、attempt、result digest/size 或 bounded failure |
| `GET` | `/v1/operator/updates` | Updates 的概觀／Artifacts／Canary／Stable 共用 in-process service | —；strict Go operator client 已交付 | `schema_version=5`；channel/status/version/limit/cursor；同一 evaluation instant 組合 metadata-only artifacts、safe members、`last_observed_version`＋Hub-trusted `last_observation_received_at`、latest deployment、rollout plan 與 stable promotion gate。Stable 的 promotion 帶 `independent_required`、通過 target 數，以及每台 machine 與 job 的十一種 typed state 與下一步；不把沒有 freshness threshold 的歷史 evidence 稱為 current |
| `GET` | `/v1/operator/deployments` | All／Active／Paused-Stuck／Finished ledger submenu 共用 in-process operator service；New 另做 isolated metadata-only catalog scan，只列 `available_unverified` 且具有可信 record 的候選材料 | `deployment list` 預設走 discovery HTTP；`--db` 僅 stopped-service break-glass | channel/state/stuck filters、1..100 limit、filter-bound live keyset cursor；safe summary；真正 deployment preview/apply 仍完整驗 artifact bytes。`schema_version` 與 detail 共用（現為 4），cursor 綁這個版本：升版前拿到的 cursor 回 `400 BAD_REQUEST`，從第一頁重新列 |
| `GET` | `/v1/operator/deployments/{id}` | Deployment detail 共用 safe DTO | `deployment show` 預設走 discovery HTTP | `schema_version=4`；另帶 `previous_release`：同 channel、同資源、比這張早、至少一張 Hub succeeded 工作單、且版號不同的最新 deployment（`deployment_id`、`version`、`artifact_sha256`、`artifact_available`、`active_deployment_id`）；沒有就是 `null`。回到上一版就是用這三個值走一般的 create preview，同樣經過 canary 與驗證；`active_deployment_id` 非 `null` 時那張 running/paused deployment 仍占著資源，要先 Abandon 或 Continue 到結束。targets、material summary、batch/revision 與三個 action eligibility；revision 耗盡會明列 blocker。每個已開單 target 帶 `independent`（八種 verdict 之一、rows、live_producers），其中 `live_producers` 對該 target 的工作單按 distinct verifier 身分計數，不按規則列或重派次數；沒有開單的 target 為 `null`——沒有工作單就沒有東西可驗，與「有工作單但沒人驗」是兩件事，後者是 `absent`。另有 deployment 層的 `independent` rollup：`opened_targets`、`passed_targets`、逐 target 的 `live_producers` 加總與固定列出全部八種 verdict 的 target 計數，全部由 targets 推導，strict client 對不上就拒收整個回應。這個 rollup 只描述該 deployment；stable promotion 另依 latest canary lineage、派工、完整規則組與 exact release version 計算 gate。不回 raw spec/created_by |
| `POST` | `/v1/operator/deployments/preview` | 新增部署 settings → review | `deployment preview` 與 create 前自動 preview | `schema_version=6`；重新驗 artifact bytes，固定 target snapshot、promotion decision 與 `preview_digest`。同一資源已有 running/paused deployment 時回 blocker `active_resource_deployment` 與 `active_deployment_id`（否則 `null`），`create_allowed=false`。每台 target 帶 `current_version`（Hub 在 20 分鐘（`state.ObservationStale`）內收到的觀測裡正在跑的 OpenClaw 版號；沒有新鮮觀測或版號格式不合為 `null`，不擋其他 target），並計入 `preview_digest`：預覽後任一台版本變了，套用回 `412 DEPLOYMENT_PREVIEW_STALE`，要重新預覽。機器回報的 `node_version` 格式不合時該台為 `null`、以 `unknown_node` 排除，不擋其他 target。Stable promotion 逐台回 `independent_targets`（machine/job、十一種 state、typed next step）及通過數；任一 effective successful canary target 未通過便 fail closed |
| `POST` | `/v1/operator/deployments` | typed channel/version confirm | `deployment create` preview→apply | `admin`；fresh `201`、成功 replay `200`；拒絕 replay 保留原錯誤 status；artifact/policy stale 與 idempotency conflict 明確分開 |
| `POST` | `/v1/operator/deployments/{id}/continuation-preview` | detail → Continue review | continue 前自動 preview | `operate`；`schema_version=4`；精確下一批或 finish outcome，回 control/opened-batch precondition；若含 stable promotion，使用與 create preview 相同的 typed 獨立證據 gate |
| `POST` | `/v1/operator/deployments/{id}/continuations` | typed channel confirm | `deployment continue` preview→apply | `operate`；只開下一批或收尾。失敗批次回 `DEPLOYMENT_CONTINUE_REFUSED`，不把失敗 target 當 retry |
| `POST` | `/v1/operator/deployments/{id}/skip-failed-batch-preview` | detail → skip failed batch review | 失敗批次的單獨 preview | `operate`；digest 與 Continue 不同；opened batch 必須有失敗終態，且還有下一批 |
| `POST` | `/v1/operator/deployments/{id}/skip-failed-batches` | typed channel confirm plus a reason | deployment page `skip failed batch` | `operate`；理由寫進稽核與 Hub event。MCP 沒有這條工具。不收成 finished |
| `POST` | `/v1/operator/deployments/{id}/retry-preview` | detail → Retry review | retry 前自動 preview | `operate`；只列 exact terminal-failure identities，排除 silent/nonterminal targets |
| `POST` | `/v1/operator/deployments/{id}/retries` | typed channel/version confirm | `deployment retry` preview→apply | `operate`；建立有 `retry_of` lineage 的新 attempt，fresh `201` |
| `POST` | `/v1/operator/deployments/{id}/abandonment-preview` | detail → Abandon review | abandon 前自動 preview | `admin`；明列不再開單 targets，要求已開 jobs 全終態 |
| `POST` | `/v1/operator/deployments/{id}/abandonments` | full deployment ID confirm | `deployment abandon` preview→apply | `admin`；paused → finished，保留原 jobs/evidence |
| `GET` | `/v1/operator/machines/{id}/channel` | machine detail | `machine channel` 正常模式在 PUT 前先讀 | 回 display name、channel、revision 與 `ETag`；CLI 不得拿 display name 自動代填 typed confirmation |
| `PUT` | `/v1/operator/machines/{id}/channel` | machine detail form | 預設由 explicit URL → env → `operator.json` discovery 走真實 HTTP；`--db` 僅 stopped-service break-glass | 要求 JSON、`Idempotency-Key`、typed name、`expected_revision`；持久化 success / rejection replay。裝置已退役、尚未回報觀測資料或仍有未完成的工作時，動作目錄會擋下通道變更。工作尚未完成時，指定目前通道的請求仍會成功，且不變更修訂版號。 |
| `GET` | `/v1/operator/machines/{id}/assigned-user` | 機器明細與 Devices 指派使用者欄 | `machine assigned-user` 寫入前讀取；`machines show` 顯示指派使用者 | `view`；回使用者識別碼、登入名稱與版本；`ETag` 為 `"assigned-user-revision-N"`；未指派顯示「未指派」 |
| `PUT` | `/v1/operator/machines/{id}/assigned-user` | `admin` 預覽指派後輸入機器名稱確認 | `machine assigned-user --machine <name-or-id> --user USER_ID或none --confirm-name NAME`；可指定 `--hub-url` 或 `--db` | `admin`；JSON 欄位 `user_id`、`expected_revision`、`confirm_display_name`，要求 `Idempotency-Key`。請使用 Tailnet 的十進位正整數 ID 或 `local:<UUID>`（啟用中的本機帳號的小寫 UUIDv4）。`none` 取消指派。CLI 顯示已儲存的登入名稱或 `unassigned` 以及版本；重放帶 `Idempotency-Replayed: true`；來源不可用為 `503 TAILNET_SOURCE_UNAVAILABLE`，使用者不在名冊為 `400 ASSIGNED_USER_NOT_IN_ROSTER`，輸入無效為 `400 BAD_ASSIGNED_USER` |
| `GET` | `/v1/operator/machines/{id}/actions` | 裝置的「動作」表格只會連到可用動作的表單，只監控的裝置也一樣 | `machine actions --machine <name-or-id>`（`--json` 出同一份 DTO） | `view`；`schema_version=9` 的裝置動作目錄，十四個具名動作中 retire／restore 只出現會改變狀態的方向，所以這台的指派使用者在 Linux 機器上最多十三列，其他人最多十二列。只有身分衝突裝置的管理員看得到 `identity_accept`。裝置最新一次 check-in 表明它的 agent 能依要求同步之前，同步裝置資料以 `device_sync_capability_unconfirmed` 擋住；表明它的 agent 能收集診斷之前，收集診斷以 `diagnostics_capability_unconfirmed` 擋住。未兌換的註冊票過期後，`revoke_enrollment_token` 會以 `enrollment_token_expired` 標示為不可用，並以 UTC 顯示到期時間。每個 action 的 available 直接取自守住它寫入路徑的 preview／read contract；重新命名與編輯名冊備註對 active／retired 都可用，輸入與 stale 由各自的專用 preview 判斷。被擋的動作回 typed blocker、現況與下一步；沒有下一步的 blocker 不硬編一句。只列出 principal 握有 capability 的動作，view-only 拿到空清單而不是按不動的按鈕。每個動作帶封閉的 `surface`：`operator-api` 的動作必須指到一條真的註冊過、是 JSON、是 operator API、而且要求同一個 capability 的路由；`surface=web`（`connect` 與 `open_terminal`）沒有 operator API 路徑，`method`／`path` 缺席。`open_terminal` 只出現給這台機器的指派使用者，而且只出現在 Linux 機器上。這條由 `TestEveryOperatorAPIMachineActionMatchesItsRegisteredRoute` 對著路由表守住 |
| `POST` | `/v1/operator/machines/{id}/display-name-preview` | machine detail 的「重新命名」review 頁 | `machine rename --machine <name-or-id> --set <name> --preview`；apply 未帶 replay coordinates 時也會先呼叫 | `admin`；只讀、`Cache-Control: no-store`。驗 1..256 bytes、UTF-8、邊界空白／控制字元與跨名冊重複；digest 綁 machine ID、目前名稱、新名稱與固定影響。回應明列 machine ID、agent、機器 hostname 不變，名稱型 expectations 改用新名稱，以及 pending enrollment ticket 標籤是否會更新 |
| `PUT` | `/v1/operator/machines/{id}/display-name` | review typed-confirm 後套用，完成後仍以 immutable machine ID 導回 detail | `machine rename --machine <name-or-id> --set <name> --confirm-name <current> --reason <reason>`，只走 HTTP operator API | `admin`；要求 JSON、`Idempotency-Key`、目前名稱確認、reason 與 preview digest。套用時重驗目前名稱與唯一性；名冊名稱、所有未兌換 ticket 的標籤、immutable receipt 與 audit 同 transaction。machine ID、agent credential、token/hash、hostname 與 lifecycle 不變；名稱型 expectations 自此以新名稱匹配。成功／拒絕 replay 都回原判決，不再次改名 |
| `POST` | `/v1/operator/machines/{id}/notes-preview` | machine detail 的「名冊備註」review 頁 | `machine notes --machine <name-or-id> --set <notes> --preview`；apply 未帶 replay coordinates 時也會先呼叫 | `admin`；只讀、`Cache-Control: no-store`。備註可為空字串（清除），其餘要求 UTF-8、最多 1000 bytes，不接受邊界空白、控制字元或 format control；digest 綁 machine ID、目前名稱、舊備註、新備註與固定影響 |
| `PUT` | `/v1/operator/machines/{id}/notes` | review typed-confirm 後套用，完成後導回單機動作 | `machine notes --machine <name-or-id> --set <notes> --confirm-name <current> --reason <reason>`；`--set ''` 清除，只走 HTTP operator API | `admin`；要求 JSON、`Idempotency-Key`、目前名稱確認、reason 與 preview digest。以目前名稱／舊備註 CAS 寫回名冊，receipt 只記錄變更前後是否有備註，audit detail 只記錄更新或清除，兩者都不複製備註內容。machine ID、機器設定與 agent 不變；active／retired 都可更新，成功／拒絕 replay 不再寫入 |
| `GET` | `/v1/operator/machines/{id}/lifecycle` | Machine detail 生命週期動作的原生狀態來源 | `machine lifecycle --machine <name-or-id>` 預設走 discovery HTTP | 回 `active|retired`、獨立 `lifecycle_revision` / `ETag`、由 lifecycle 唯一決定的分母、保留 credential/pending-ticket 存在性、當前驗證／兌換是否允許及非終態 job 數；不回 legacy `expected` 或任何 secret/hash |
| `POST` | `/v1/operator/machines/{id}/lifecycle-preview` | Machine detail → 確認頁 | `machine lifecycle --set active|retired --preview` 或 apply 前自動預覽 | `admin`；綁 exact machine/revision/state、分母 delta、channel/history 保留、bearer 驗證與 pending-ticket 兌換前後影響；另回 preview-time `open_agent_session_count`、`attention_items_closed`（退役會關閉的待處理事項數）與 `attention_items_quiet`（其中已確認或延後處理的數量），都不綁 preview digest；恢復時兩個待處理事項數都是 0；`queued_jobs_withdrawn` 是這台機器還沒領取的排隊裝置動作數（同步裝置資料、收集診斷資料、診斷工作單），退役會把它們結束為 `rejected`，恢復時是 0；退役遇其他非終態 job 回 `nonterminal_jobs` blocker |
| `PUT` | `/v1/operator/machines/{id}/lifecycle` | 原 `retire` / `unretire` Web routes 皆改為 canonical apply adapter | `machine lifecycle --set ... --confirm-name ... --reason ...`；`--db` 僅 stopped-service break-glass | `admin`；兩方向都要 exact display-name、reason、preview digest、expected lifecycle revision 與 `Idempotency-Key`；退役會結束套用時仍開啟的終端工作階段；projection＋transition event＋immutable receipt＋audit 同 transaction，fresh/replay 均回 `200`，apply response／receipt 不帶 preview-time session count |
| `POST` | `/v1/operator/machines/{id}/diagnostic-noop-preview` | Devices > Diagnostics → confirmation | `job create --kind noop --machine <id> --preview` 或 apply 前自動預覽 | `operate`；固定 noop spec，綁 machine lifecycle、最新 heartbeat 的 `jobs_enabled`、active-job occupancy、timeout 與 preview digest；unknown/false 不建立工作單 |
| `POST` | `/v1/operator/machines/{id}/diagnostic-noop-jobs` | typed machine-name confirm；成功後導向 job detail | `job create --kind noop --machine <id> --confirm-name ... --reason ...`；`--db` 僅 stopped-service break-glass | `operate`；fresh `201`／replay `200`，desired state、job、idempotency receipt 與 audit 同 transaction；回 job Location 與 revision ETag |
| `POST` | `/v1/operator/enrollment-tokens/preview` | Machines > Enrollment 的 review 頁 | `enroll-token` create 前或 `--preview` | 檢查裝置名稱及 60 至 86400 整秒的有效期。傳回預計到期時間、尚未退役的裝置數、上限狀態及綁定原則的 `preview_digest`。預覽不會建立裝置、權杖或收據 |
| `POST` | `/v1/operator/enrollment-tokens` | review confirm | `enroll-token` 正常模式由 discovery 走 HTTP；`--db` 僅 stopped-service break-glass | 要求 preview digest 與 `Idempotency-Key`；fresh `201` 只在該 response 回一次明文，replay `200` 只回 redacted receipt；復原時，若原票仍有效，請先撤銷。將未報到的註冊退役，再建立新的註冊與票 |
| `GET` | `/v1/operator/machines/{id}/enrollment-token` | machine detail 的 pending-ticket 狀態 | —；revoke CLI 直接取較完整的 revocation preview | 只回這台 machine 唯一一張尚未兌換的 enrollment ticket 與到期狀態；不存在、已用、已撤銷或多張歧義狀態都不冒充 active credential／成功結果 |
| `POST` | `/v1/operator/machines/{id}/enrollment-token/revocation-preview` | revoke review | `enroll-token revoke --preview` 或 mutation 前自動呼叫 | exact `{}` 純讀 preview；digest 綁 ticket identity 與固定影響：registry 保留、分母變化 0、active agent credential 不受影響 |
| `POST` | `/v1/operator/machines/{id}/enrollment-token/revocations` | revoke confirm | `enroll-token revoke` 正常模式走 HTTP；`--db` 僅 stopped-service break-glass | 要求 preview digest 與 `Idempotency-Key`；fresh `201`、redacted replay `200`，刪除 exact pending ticket 並將 receipt、idempotency、audit 同 transaction commit |
| `GET` | `/v1/operator/machines/{id}/credential` | machine page credential panel | `machine credential --machine <name-or-id>` (`--json` for the same DTO) | `view`; state (`none`, `active`, `rotation_waiting_agent`, `rotation_requested`, `rotation_issued`, `revoked`), issued, last rotated, rotation requested, previous credential valid until, revoked, and whether the latest check-in came from an Agent that can rotate. Never a credential or hash |
| `POST` | `/v1/operator/machines/{id}/credential-rotation-preview` | rotate review | `machine credential --rotate --preview`, or called before the apply | `admin`; exact `{}`; refuses revoked (`409 AGENT_CREDENTIAL_UNAVAILABLE`), retired (`409 MACHINE_RETIRED`) and already-rotating (`409 AGENT_CREDENTIAL_ROTATION_PENDING`) machines; digest binds the credential state |
| `POST` | `/v1/operator/machines/{id}/credential-rotations` | rotate confirm | `machine credential --rotate --reason R` | `admin`; `{preview_digest, reason}` and `Idempotency-Key`; fresh `201`, replay `200` with `Idempotency-Replayed: true`; request, receipt and audit in one transaction. State becomes `rotation_requested`, or `rotation_waiting_agent` when the latest check-in came from an Agent that cannot rotate |
| `POST` | `/v1/operator/machines/{id}/credential-revocation-preview` | revoke review | `machine credential --revoke --preview` | `admin`; exact `{}`; refuses a machine with no working credential; a retired machine can still be revoked |
| `POST` | `/v1/operator/machines/{id}/credential-revocations` | revoke confirm | `machine credential --revoke --reason R --confirm-name NAME` | `admin`; `{confirm_display_name, preview_digest, reason}` and `Idempotency-Key`; wrong name `428 AGENT_CREDENTIAL_CONFIRMATION_MISMATCH`; clears every credential at once, and an open terminal link closes within 5 seconds |
| `GET` | `/v1/operator/audit-events` | `/audit` SSR 共用同一 operator service | `audit [list] [--audit-id ID]` 預設由 deterministic discovery 走 HTTP；`--db` 僅 stopped-service break-glass | `machine_name` 為裝置目前名稱，查無裝置時為 `null`。`audit_id`（正整數）與 machine/action/outcome/principal/capability/source-kind/correlation/time/denials filters、1..100 limit 與 filter-bound cursor；explicit safe allowlist、creation-ceiling live keyset 與 bounded denial sampling |
| `GET` | `/v1/operator/reports` | `/reports` 落地頁共用同一 operator service | `report list`（`--json` 出同一份 DTO） | `view`；`schema_version=7` 的報告清單。每一份報告說出自己回答什麼、範圍多大、看得到多遠、能不能整份匯出。「看得到多遠」讀的是這台 Hub 現行的保留期，並取它與該報告單次讀取上限的較小者；不接受任何 query parameter |
| `GET` | `/v1/operator/daily-report` | — | `report` 預設由 deterministic discovery 走 HTTP；`--db` 僅 stopped-service break-glass | `view`；`schema_version=1` 的每日報告本文預覽。`since_seconds` 只接受 canonical 整數 1..2592000，預設 86400；回 Hub 的整秒評估時刻、窗起點、秒數與 exact notification body。GET 不送出通知也不寫推播紀錄；官方 client 重驗時間窗、64 KiB 本文上限、UTF-8、結尾換行與終端控制字元 |
| `GET` | `/v1/operator/machines/{id}/timeline` | machine detail 的「事件時間軸」 | `machine timeline --machine <name-or-id>`（`--json`／`--csv`） | `view`；`schema_version=1`、1..30 天（預設 7）的單機事件時間軸。名冊、健康判定、工作單與操作員動作由新到舊排成一條，每一列都來自該頁自己在用的讀取器，不另外重查；每一個來源各自交代讀到幾列與有沒有讀完這段期間；窗的兩端取整秒以對齊稽核的時間篩選。操作員動作的 `href` 依 `audit_id` 選取單筆記錄，保留裝置與期間，並以 `#audit-<id>` 跳至該列。期間選單、套用與匯出都保留指定天數。每個未讀完的來源在 CSV 檔尾各有一列 `incomplete` 與英文提示。操作員動作未讀完時，網頁與 CSV 都會連至同一裝置、同一期間的所有稽核記錄 |
| `GET` | `/v1/operator/data-disclosure` | `/tenant/data` 揭露面共用同一 operator catalogue | `data`（`--json` 出同一份 DTO） | `view`；`schema_version=1` 的資料揭露面。20 類資料涵蓋 70 張存有裝置資料的表，其中 10 類會按時間清除部分或全部資料。每類列出內容、來源、自由文字、保留期、退役後的影響和查看頁面。`timed` 包含 AI 用量、磁碟清理和迴圈。Hub 會列出目前的迴圈視窗秒數。不接受查詢參數 |
| `GET` | `/v1/operator/openapi.json` | — | Any HTTP client or code generator | `view`；service-token eligible；`Cache-Control: no-store`；不接受 query。Returns the [OpenAPI 3.1 description](openapi/operator-v1.json) embedded in the Hub binary, byte for byte the file in the repository |
| `GET` | `/v1/operator/machines/{id}/data` | machine detail 的「資料」 | `machine data --machine <name-or-id>`（`--json`／`--csv`） | `view`；同一份目錄加上這台裝置的實際列數，包含錯誤紀錄與每小時的超額統計。最舊與最新時間採用 Hub 時鐘。沒有時間的列照樣計數，不影響最舊與最新時間。只有單一保留期的類別才列出清除界線。不接受任何 query parameter |
| `GET` | `/v1/operator/enrollment-report` | `/reports/enrollment` 與 `/reports/enrollment.csv` | `report enrollment`（`--json`／`--csv`） | `view`；`schema_version=1` 的註冊報告。名冊就是分母，每一列剛好落在一個階段，各自附「這是什麼」與「下一步」。「報到過沒有」讀機隊清單那一份投影，「票過期了沒有」讀單機頁在用的同一條 SQL 判準；離開分母只有一條路：退役。名冊超過 2,000 列時拒絕回一份少算的分母；不接受任何 query parameter |
| `GET` | `/v1/operator/software-report` | `/reports/software` 與 `/reports/software.csv`，總覽的「工具版本」也讀同一份 | `report software`（`--json`／`--csv`） | `view`；`schema_version=2` 的軟體清查。`headline` 會另計 `spread=0` 的工具，即使 `installed_on` 大於零也一樣。只有 `spread=1` 才表示回報了一種版本。每一台每一個工具一格，六種互斥且窮盡的狀態各自附「這是什麼」與「下一步」；「沒回報過」與「這台上沒有」是兩件事，不併成一個「沒有」。分母與註冊報告共用同一份名冊投影，退役的機器不出現也不決定「最新是哪一版」，只有退役那台有過的工具整列都不在。「最新」指的是這個機隊裡看到的最新版，不是上游發布的最新版——這個 Hub 沒有上游版本來源，所以那句限制隨報告一起送出。版號用點分數字比大小，比不出來的既不當基準也不被講成落後。⚠ 裝著東西的那幾格還帶第二個軸 `runtime`：那個版號講的是不是正在跑的那一份，七種互斥且窮盡（量的就是跑的／正在跑的是另一個檔案／正在跑的那個檔案已經不在磁碟上／有 process 在跑它但說不出跑的是哪一個檔案／process 偵測沒有跑到底／沒有找到在跑它的 process／這一筆觀測沒有講 process 的事），各自附「這是什麼」「下一步」與它講的那兩個檔案。它跟 `shadowed` 是兩個獨立的軸，不合成一個布林。只有中間那兩種算進 `misattributed`——「我不知道」不是發現，算進去機隊上每一格都會變成待辦事項；`misattributed` 在摘要與下一步裡都排在版號不一致前面，因為那幾格的版號量的是沒在跑的那一份，拿它們比「誰比較新」比的是沒有人在用的檔案。`running_exe` 對 node CLI 一律是解譯器，所以對不上安裝路徑的 exe 算「說不出來」，不算「另一個檔案」。這一軸不回答「哪一份是 Hub 放的」——agent 還沒把那件事講進觀測裡，由 Hub 比對路徑長相等於猜。分母超過 2,000 台或回報超過 200 個工具時拒絕回一份少算的清查；不接受任何 query parameter |
| `GET` | `/v1/operator/install-report` | `/reports/install` 與 `/reports/install.csv` | `report install`（`--json`／`--csv`） | `view`；`schema_version=2` 的每機安裝狀態。每一台每一個資源一格，十種互斥且窮盡的狀態各自附「這是什麼」與「下一步」。「指派的」是這台最後真的收到的那一筆安裝意圖：machine scope 與它所在 channel 的 scope 合起來取 revision 最大的一筆——revision 的計數器 key 是**資源**不是 scope，所以兩種 scope 永遠比得出先後，agent 用來擋跨 scope 降版的 `MaxSeen` 走的是同一條規則，這一頁不會跟機器實際收到的那一筆不一致。`{"kind":"noop"}` 的診斷單不是安裝意圖，它不會蓋掉它前面那一筆真的指派。對不起來的情況拆成五種不同的答案而不是一個「未知」：指派那一筆沒講版號、東西在但問不到版號、機器回報說它上面沒有、機器有回報但回報裡沒有這個東西、機器從來沒回報過——五種各自有各自的下一步。「指派的比看到的舊」不講成落後也不講成安裝失敗：機器上的東西可以從指派以外的路徑裝上去，那句限制隨報告一起送出，每一個平面都印。這台回報說它上面有的那幾格再答第二個問題：**看到的那個版號量的是不是正在跑的那一份**——`runtime` 帶著軟體清查那一份 `ToolRuntimeOf` 的同一個判準與同一組句子（`other_file`／`gone_file`／`same_file`／`unattributed`／`unscanned`／`idle`／`unstated`），以及量版號的那個檔案與正在跑的那個檔案。只有 `other_file` 與 `gone_file` 算在 `misattributed`／`misattributed_on` 裡；那個數字在整份報告的那一行字與下一步上都**排在「指派的跟看到的不一樣」前面**，因為那幾格的版號量在一個沒有人在跑的檔案上，比方向比的是一個沒有人在用的檔案——正式庫 2026-09-12 hub-01 就是這一格，照「指派的比看到的舊」動手會把一台其實沒事的機器部署回舊版。`misattributed_on` 跟 `matching_on`／`differing_on` 是兩個獨立的軸：一台「指派的跟看到的一樣」也可以是量錯了檔案。「沒有被指派過」是一種正面狀態，不是空白。分母與註冊報告共用同一份名冊投影，退役的機器不出現。分母超過 2,000 台或超過 200 個資源時拒絕回一份少算的報告；不接受任何 query parameter |
| `GET` | `/v1/operator/profile-report` | `/reports/profile` 與 `/reports/profile.csv` | `report profile`（`--json`／`--csv`） | `view`；`schema_version=2` 的發佈與指派對照。它回答的是每機安裝狀態問不到的那一半：一份發佈了卻一台都沒指派的 profile，在那一頁上不存在，因為那一頁的分母是機器。每一個已發佈的 profile revision 一列，四種互斥且窮盡的狀態各自附「這是什麼」與「下一步」：機隊上有機器穿著這一版／只有已退役的機器身上還是這一版／這個 profile 已經發佈到更新的版本／發佈了一台都沒指派。後兩種刻意分開——前者是舊 revision 的預期樣子，後者才是要被看見的那一列。每一列再把它點名的每一個（套件, 版本）拆成四種狀態：指派過也看得到／指派過但沒有一台回報它／沒有指派過但看得到／沒有指派過也沒有看到過。「指派過沒有」與「看到過沒有」是兩個獨立的軸，不併成一個「有沒有」：前者是工作單那一側的事，後者是有人從指派以外的路徑裝上去的。每一格的 `seen_misattributed_on` 另數 `seen_on` 裡有幾台量到的版號不是正在跑的那一份，整份的 `seen_misattributed` 數這種格子；量錯檔案的機器仍算看得到，這一軸不改四種狀態。有量錯檔案的那一格，下一步改成到每機安裝狀態核對執行檔與其版號（`operator.ProfilePackageNextStep`，Hub 與用戶端共用同一條規則）；摘要那一列的下一步仍是狀態那一句。⚠「指派過沒有」讀的是整條 `desired_state` 的歷史（`FleetIntentVersions`），不是現行意圖——拿「現在沒有人被叫去裝它」回答「從來沒有人被叫去裝它」，會讓一版指派過後來被蓋掉的套件顯示成從來沒有指派過。沒講版號的意圖不算一版。分母與註冊報告、每機安裝狀態共用同一份名冊投影；退役機器的觀測不算「機隊上看得到」，但它身上的指派照樣列出來。這個 Hub 沒有上游版本來源，所以它不講「那一版是不是最新」，那句限制隨報告一起送出。分母超過 2,000 台或發佈超過 500 版 profile 時拒絕回一份少算的報告；不接受任何 query parameter |
| `GET` | `/v1/operator/error-records/summary` | `/reports/errors` | `report errors top` | 啟用收集後，具備 `view` 權限可依發生次數查看前 200 組指紋和最近一筆記錄的預覽。 |
| `GET` | `/v1/operator/error-records/devices` | `/reports/errors` | `report errors devices` | 啟用收集後，具備 `view` 權限可查看最多 200 組機器與元件的記錄數、發生次數及最後接收時間。 |
| `GET` | `/v1/operator/error-records/limits` | `/reports/errors` | `report errors limits` | 啟用收集後，具備 `view` 權限可查看各機器遭拒收的記錄數、發生次數和最近受影響的 UTC 時段。 |
| `GET` | `/v1/operator/error-records/records` | `/reports/errors/records` | `report errors show --fingerprint FINGERPRINT` 或 `show --fingerprint-encoded VALUE` | 啟用收集後，具備 `view` 權限可依完整指紋查詢，每頁最多 50 筆。指紋至少含一個非空白字元，最多 128 位元組。[400 BAD_REQUEST](ERROR_API.zh-TW.md#重新開啟記錄清單) 會指出缺少指紋、指紋過長或游標無效。移除 `cursor` 或 `--cursor` 可保留篩選條件並重新開啟第一頁。 |
| `GET` | `/v1/operator/enrollment-limit` | `/machines/enrollment` 的「註冊上限」那一節 | `enrollment-limit`（`--json` 出同一份 DTO） | `view`；`schema_version=1` 的註冊上限。有沒有設上限、上限幾台、名冊上幾台、還可以再納管幾台，以及到了上限要再納管該做什麼。算的台數與註冊報告的分母共用同一條 SQL 判準與同一個 Go 投影，不各自算一次；沒有設上限回的是「沒有上限」，不是上限 0；不接受任何 query parameter |
| `POST` | `/v1/operator/enrollment-limit/preview` | 改上限的 review 頁 | `enrollment-limit --set N --preview` 或 `--clear --preview`，apply 前自動呼叫 | `admin`；純 preview，驗 0..10000 的台數，回現在的上限、要改成什麼、名冊上幾台、會不會立刻擋住開票，以及一個比目前台數還小的上限退役不了任何一台。digest 綁「要改成什麼」，不綁「現在有幾台」——後者是機隊隨時在動的事實，放進去會讓一份沒有問題的確認在有機器報到時失效 |
| `POST` | `/v1/operator/enrollment-limit` | review confirm | `enrollment-limit --set N --reason R` 或 `--clear --reason R` | `admin`；要求 preview digest、`expected_revision` 與 `Idempotency-Key`，fresh/replay 均回 `200`。取消上限是把 `limit_set` 寫成 0 的一次 upsert，不是刪列：`revision` 只往前走，才不會在設了又取消之後把一份過期的預覽重新變成有效的；replay 回的是今天的上限，不是當時改成什麼。preview 過期回 `412`，開票撞上限回 `409`——那是機隊現在的事實，不是送錯的 request |
| `GET` | `/v1/operator/changes` | `/reports/changes` SSR 共用同一 operator service | `report changes` 預設由 deterministic discovery 走 HTTP；`--db` 僅 stopped-service break-glass | exact machine/repeatable kind/subject、`(from,to]` 秒精度 window、1..100 limit 與 filter-bound cursor；transition + endpoint-delta typed safe DTO，明列 retention/malformed/registry/state coverage |
| `GET` | `/v1/operator/tickets` | `/reports/tickets` 與 CSV 匯出共用同一 operator service | `tickets` 預設由 deterministic discovery 走 HTTP；支援 text/JSON/CSV，`--db` 僅 stopped-service break-glass | 1..30 天固定 `[from,to]` Hub received-time snapshot、opaque provider filter、100 providers 與 per-field evidence bounds、250,000 rows／32 MiB candidate budget；completed 與 verified 分開 |
| `GET` | `/v1/operator/usage` | `/reports/usage`、`/reports/usage.csv` 和機器頁面的「AI 用量」 | `report usage`，可加 `--json` 或 `--csv` | `view`，可用服務權杖。依機器彙總 Claude Code 與 OpenClaw 用量。可用 `days` 選擇含今天的 1 至 30 個以日界時區計算的日曆日，預設 7 天。指定 `machine` 可查看單機每日明細。 |
| `GET` | `/v1/operator/usage-alerts` | `/tenant/usage-alerts` | `usage-alerts` | `view`。目前日界時區、門檻和修訂。僅供登入的操作員使用。 |
| `POST` | `/v1/operator/usage-alerts/preview` | `/tenant/usage-alerts/preview` | `usage-alerts --preview` 加上設定值 | `admin`。預覽六項設定並取得摘要。僅供登入的操作員使用。 |
| `POST` | `/v1/operator/usage-alerts` | `/tenant/usage-alerts/apply` | `usage-alerts` 加上理由和確認文字 | `admin`。使用預覽修訂、摘要、理由、`USAGE ALERTS` 和 `Idempotency-Key` 套用。僅供登入的操作員使用。 |
| `GET` | `/v1/operator/tailnet` | `/settings/tailnet` SSR 共用同一 in-process operator service | `tailnet` 預設由 deterministic discovery 走 HTTP；`--db` 僅 stopped-service break-glass | `view`；stable node ID、source observation time、peer count、未納管／在線無心跳／退役仍在線與 active ignore rules；來源不可用不冒充空清單，且仍回傳可管理的本地 ignore rules |
| `POST` | `/v1/operator/tailnet/peer-ignore-preview` | Tailnet Settings ignore/unignore review | `tailnet ignore|unignore --preview` 或 apply 前自動預覽 | `admin`；固定 stable peer ID、hostname snapshot、目前/套用後狀態、1..366 天 expiry、reason、revision 與 digest |
| `PUT` | `/v1/operator/tailnet/peer-ignores/{id}` | typed hostname confirm | `tailnet ignore|unignore --confirm-hostname ... --reason ...`；`--db` 僅 stopped-service break-glass | `admin`；expected revision、preview digest 與 `Idempotency-Key`；rule、immutable receipt、structured audit 同 transaction，fresh/replay 均回 `200` |
| `GET` | `/v1/operator/settings` | Devices > Configuration 的盤面 | `settings list` 預設走 discovery HTTP | `view`；一次回已發佈原則、目前指派、每台的 effective settings、verdict 與最後回報時間，以及 Hub 預設值；verdict 依 never_reported／unknown／mismatch／pending／applied 的優先序取第一個成立者，量不到的機器永遠不會是 applied |
| `POST` | `/v1/operator/setting-policies/preview` | 發佈設定原則 → review | `settings publish --preview` | `admin`；純讀；回 current/next revision、canonical settings digest、preview digest、是否 unchanged，以及今天解析到這個原則的機器數 |
| `POST` | `/v1/operator/setting-policies` | typed policy-id confirm | `settings publish --reason ...` | `admin`；`expected_revision` 不符回 `409`，preview digest 不符回 `412`；同值重發不產生新 revision；policy row、idempotency receipt 與 audit 同 transaction，fresh `201`、replay/unchanged `200` |
| `POST` | `/v1/operator/setting-assignments/preview` | 指派設定原則 → review | `settings assign --preview` | `admin`；純讀；回目前生效的原則與 revision、指派後的值、preview digest 與這個範圍涵蓋的機器數；原則或 revision 不存在回 `404`；`scope=machine` 時，`scope_id` 不是已登記的機器 ID 回 `404 MACHINE_NOT_FOUND`，已退役的機器回 `409 MACHINE_RETIRED`，與指派本身相同 |
| `POST` | `/v1/operator/setting-assignments` | typed scope-id confirm | `settings assign --reason ...` | `admin`；scope 只接受 machine（須存在且未退役）或 channel（canary／stable）；指派同一 digest 不產生新 assignment revision；assignment、receipt 與 audit 同 transaction，fresh `201`、replay/unchanged `200` |
| `GET` | `/v1/operator/compliance` | Devices > 合規性 的盤面 | `compliance list` 預設走 discovery HTTP | `view`；一次回已發佈的合規性原則、目前指派、每台的判決與推出那個判決的每一條規則結果（每一條帶型別化的 `finding` 代碼、規則本身與比對值 `observed`／`reported_version`，主控台用它們以瀏覽器語言寫出結果）、原則的不合規動作對每一台做到哪一步（未觸發／寬限中／生效中），以及被停發工作單的台數與判決時間；判決與動作狀態都現算不落表，因為它們是「現在幾點」的函數 |
| `GET` | `/v1/operator/ai-roles` | `/ai-policy` | `ai-role list` | `view` · 簽署狀態、目前的角色版本、固定版本的指派數與現行指派。 |
| `GET` | `/v1/operator/ai-roles/{role}` | `/ai-policy/roles/{role}` | `ai-role show ROLE` | `view` · 版本記錄、文件與目標。以 `?revision=N` 選擇版本。 |
| `POST` | `/v1/operator/ai-roles/preview` | `/ai-policy/role-preview` | `ai-role publish` | `admin` · 驗證草稿並回傳標準文件、差異、目標、固定版本的指派數及預覽摘要。 |
| `POST` | `/v1/operator/ai-roles` | `/ai-policy/roles` | `ai-role publish` | `admin` · 以 `expected_revision`、預覽摘要和 Idempotency-Key 發佈。原有指派仍使用原版本。 |
| `POST` | `/v1/operator/ai-role-assignments/preview` | `/ai-policy/assignment-preview` | `ai-role assign` | `admin` · 逐台檢視生效角色與傳遞資格。 |
| `POST` | `/v1/operator/ai-role-assignments` | `/ai-policy/assignments` | `ai-role assign` | `admin` · 以 `expected_assignment_revision`、預覽摘要和 Idempotency-Key 指派裝置或通道。 |
| `GET` | `/v1/operator/ai-policy` | `/ai-policy`, `/machines/{id}` | `ai-policy report` | `view` · 生效角色與傳遞回條。以 `?machine=ID` 取得最新簽發記錄。 |
| `GET` | `/v1/operator/ai-policy/helper-install` | `/machines/{id}` | `ai-policy helper-install --machine ID` | `admin` 以 `?machine=ID` 取得安裝指令、SHA-256 與簽署下載連結。不接受服務權杖。 |
| `POST` | `/v1/operator/ai-file-restores/preview` | `/machines/{id}/ai-files/{file}/restore/preview` | `ai-policy restore` | `admin` 預覽一個檔案的還原、接管或重新建立。 |
| `POST` | `/v1/operator/ai-file-restores` | `/machines/{id}/ai-files/{file}/restore` | `ai-policy restore --confirm ID` | `admin` 輸入機器 ID 確認並建立工作。須提供 `Idempotency-Key`。 |
| `GET` | `/v1/operator/ai-file-restores` | `/machines/{id}` | `ai-policy restores` | `view` 以 `?machine=ID` 查詢最近 20 筆核准和結果。 |
| `POST` | `/v1/operator/compliance-policies/preview` | 發佈合規性原則 → review | `compliance publish --preview` | `admin`；純讀；回 current/next revision、canonical rules digest、preview digest、是否 unchanged、不合規動作各自會做什麼與寬限期怎麼算的說明，以及今天由這個原則判決的機器數 |
| `POST` | `/v1/operator/compliance-policies` | typed policy-id confirm | `compliance publish --reason ...` | `admin`；`expected_revision` 不符回 `409`，preview digest 不符回 `412`；`actions[]` 寫在原則文件裡（目前唯一一種是 `block_jobs`，`grace_seconds` 0–86400），所以換寬限期或拿掉動作都是新的 revision；`block_jobs` 至少需要一條可觸發停發的規則，否則預覽與發佈都會被拒絕。同一組規則與動作換順序寫仍是同一份，不產生新 revision；policy row、idempotency receipt 與 audit 同 transaction，fresh `201`、replay/unchanged `200` |
| `POST` | `/v1/operator/compliance-assignments/preview` | 指派合規性原則 → review | `compliance assign --preview` | `admin`；純讀；回目前生效的原則與 revision、指派後的規則與不合規動作、preview digest 與這個範圍涵蓋的機器數；原則或 revision 不存在回 `404`；`scope=machine` 時，`scope_id` 不是已登記的機器 ID 回 `404 MACHINE_NOT_FOUND`，已退役的機器回 `409 MACHINE_RETIRED`，與指派本身相同 |
| `POST` | `/v1/operator/compliance-assignments` | typed scope-id confirm | `compliance assign --reason ...` | `admin`；scope 只接受 machine（須存在且未退役）或 channel（canary／stable）；指派同一 digest 不產生新 assignment revision；assignment、receipt 與 audit 同 transaction，fresh `201`、replay/unchanged `200` |
| `GET` | `/v1/operator/disk-clean/summaries` | 維護頁的磁碟清理一節 | `clawctl-operator call disk_clean_summaries` | `view`；不接受 query。回已指派或已回報的機器。每列含 Hub 判決、是否過期、config_digest 是否等於指派的 revision、Hub 自己的 disk_free_min_percent 評估，以及腳本的 attention。摘要裡的 root 物件只讀 |
| `GET` | `/v1/operator/disk-clean/summaries/{id}` | 同上，單機 | `clawctl-operator call disk_clean_summary` | `view`；名冊沒有這台回 `404`。已註冊但尚未指派的機器仍回一列，判決是 stale |
| `POST` | `/v1/operator/disk-clean/profile-preview` | 磁碟清理頁發布預覽 | `disk_clean_profile_preview` | `admin`；純讀。封閉的 profile 文件，未知鍵拒絕。回渲染後的 conf、config_digest 與 preview_digest。不承諾下一個 revision 號碼 |
| `POST` | `/v1/operator/disk-clean/profiles` | 磁碟清理頁發布確認 | `disk_clean_profile_publish` | `admin`；`expected_revision` 是這個 scope 目前的 revision（沒有則 0）。不符回 `409`，preview digest 不符回 `412`。同一份 conf 不產生新 revision。fresh `201`，replay 或 unchanged `200`。Idempotency-Key 與 audit 同 transaction |
| `POST` | `/v1/operator/disk-clean/dry-run-preview` | 磁碟清理頁預覽執行檢視 | `disk_clean_dry_run_preview` | `admin`；純讀。點名要跑可逆 dry-run 的機器。capability、jobs 與進行中的工作單是 blocker，不進 digest |
| `POST` | `/v1/operator/disk-clean/dry-runs` | 磁碟清理頁開始預覽執行 | `disk_clean_dry_run_apply` | `admin`；每台一張可逆工作單，並寫下指派。blocker 在 apply 回 `409`，不是 `412`。fresh `201`，replay `200` |
| `POST` | `/v1/operator/disk-clean/canary-preview` | 磁碟清理頁金絲雀檢視 | `disk_clean_canary_preview` | `admin`；純讀。canary 恰好一台，而且必須在 machine_ids 裡。其餘機器要等 continue |
| `POST` | `/v1/operator/disk-clean/canaries` | 磁碟清理頁開始金絲雀（逐字輸入範圍 ID） | `disk_clean_canary_apply` | `admin`；只開第一批，恰好那一台。每一台目標都必須已有這份 revision 的成功 dry-run。fresh `201`，replay `200`。不會在 continue 之前對其餘機器建立工作單 |
| `POST` | `/v1/operator/disk-clean/continuation-preview` | 磁碟清理頁部署的繼續檢視 | `disk_clean_continue_preview` | `admin`；純讀。digest 含 rollout 目前的 state，所以 preview 和 apply 之間若 reconcile 改變了狀態，apply 回 `412` |
| `POST` | `/v1/operator/disk-clean/continuations` | 磁碟清理頁繼續確認（逐字輸入部署 ID） | `disk_clean_continue_apply` | `admin`；要求 preview_digest、expected_control_revision 與 expected_opened_batch。只在 canary 成功且狀態是 paused 時打開其餘機器。沒有其餘機器則直接 finished，不建工作單 |
| `POST` | `/v1/operator/disk-clean/abandonment-preview` | 磁碟清理頁部署的放棄檢視 | `disk_clean_abandon_preview` | `admin`；純讀。放棄不會再開工作單 |
| `POST` | `/v1/operator/disk-clean/abandonments` | 磁碟清理頁放棄確認（逐字輸入部署 ID） | `disk_clean_abandon_apply` | `admin`；進行中的工作單還沒結束時拒絕。指派留著。fresh `201`，replay `200` |
| `GET` | `/v1/operator/maintenance/retention` | Tenant administration > Maintenance | `prune` 的 policy/status 契約 | `view`；回 canonical 秒級 policy、revision、never-run/zero-row-run 可區分的最新清理時間與刪除數 |
| `POST` | `/v1/operator/maintenance/retention/prune-preview` | Maintenance 清理 review | `prune` 或 apply 前自動預覽 | `admin`；固定 evaluation time、policy、revision、十張表 exact boundary／deleted／protected-newest counts、`DELETE N ROWS` 與 digest；zero-row 不建立 apply request |
| `POST` | `/v1/operator/maintenance/retention/prunes` | typed `DELETE N ROWS` confirm | `prune --apply --reason ... --confirm ...`；ambiguous retry 重用原 key、評估時間、revision、digest 與三個 policy 值；`--db` 僅 stopped-service break-glass | `admin`；revision/scope stale fail closed，`Idempotency-Key` 綁 canonical request；delete、八筆 retention log、immutable receipt 與 structured audit 同 transaction，fresh/replay 均回 `200` |
| `POST` | `/v1/operator/maintenance/restore-drill-preview` | Maintenance 還原演練 review | `restore-drill preview` 或 run 前自動預覽 | `admin`；固定最新 standalone backup 的 name/size/mtime/SHA-256、live expected、`VERIFY filename` 與 digest；不開 operation |
| `POST` | `/v1/operator/maintenance/restore-drills` | typed `VERIFY filename` confirm | `restore-drill run --reason ... --confirm ...`；ambiguous retry 同時重用原 key 與 preview digest；`--db` 僅 stopped-service break-glass | `admin`；durable async enqueue，operation、immutable receipt 與 structured audit 同 transaction；fresh `202`、replay `200` |
| `GET` | `/v1/operator/maintenance/restore-drills` | Maintenance recent operations | `restore-drill list` | `view`；1..100 bounded newest-first ledger，回 queued/running/succeeded/failed 與 safe evidence |
| `GET` | `/v1/operator/maintenance/restore-drills/{id}` | Restore-drill operation detail | `restore-drill show <operation-id>` | `view`；固定備份身分、attempt/timestamps、成功 counts 或 typed failure；不回 run token、private reason、request digest 或 idempotency key |
| `POST` | `/v1/operator/verifiers/preview` | Tenant administration > Verifiers 的註冊表單→確認頁 | `verifier register --preview` 或 apply 前自動呼叫 | `admin`；純 preview，驗 kind、display name 與 failure domain（`fleet_peer_agent`／`hub_prober` 的 domain 必須是名冊上未退役的 machine ID），回固定 policy（separation rule、`first-response-only`、撤銷保留列，以及只有 `fleet_peer_agent` 的 `grants_deployment_gate=true`）與綁住三者的 `preview_digest`；不寫 `verifiers`、`operator_idempotency`、`audit_log` |
| `POST` | `/v1/operator/verifiers` | 註冊確認頁；bearer 只在下一頁顯示一次 | `verifier register` preview→apply | `admin`；要求 preview digest 與 `Idempotency-Key`；registry row、redacted receipt 與 audit 同一 transaction；fresh `201` 只在該 response 回一次 credential 明文，replay `200` 完全不含 credential 欄位並回 `revoke_and_register`——沒有 reissue |
| `GET` | `/v1/operator/verifiers` | `/tenant/verifiers` | `verifier list` | `view`；active 與 revoked 兩段計數相加等於列數，id 與 display name 都不重複；只回 registry projection，沒有 credential 或 hash 欄位 |
| `GET` | `/v1/operator/verifiers/{id}` | `/tenant/verifiers/{id}` | `verifier show <verifier-id>` | `view`；state 與 `revoked_at` 必須一致，時鐘一律 UTC；`last_seen_at` 是 Hub 收到該 verifier 最後一次寫入的時間，不是它自己宣告的 |
| `POST` | `/v1/operator/verifiers/{id}/revocation-preview` | `/tenant/verifiers/{id}` 的撤銷表單→確認頁 | `verifier revoke --preview` 或 apply 前自動呼叫 | `admin`；exact `{}` 純讀 preview；digest 綁 verifier identity 與固定影響：registry 列保留、既有證據列保留、失去唯一 producer 的工作單數不超過受影響證據列數 |
| `POST` | `/v1/operator/verifiers/{id}/revocations` | 撤銷確認頁（逐字輸入名稱） | `verifier revoke` preview→apply，retry 需帶 `--expected-revision` | `admin`；要求 preview digest、`Idempotency-Key` 與 revision CAS；憑證即刻失效，列與證據都不刪，該 verifier 為唯一 producer 的工作單 verdict 轉為 `producer_revoked`，display name 仍占用 |
| `POST` | `/v1/operator/verifiers/{id}/assignment-preview` | `/jobs/{id}` 的派工面板 | `verifier assign --preview` 或 apply 前自動呼叫 | `operate`；exact `{"job_id":…}` 純讀 preview；回兩邊識別、工作單目前狀態與固定 policy（separation rule、發單需終態、Hub 不下發指令，以及只有 `fleet_peer_agent` 授予部署閘）。Fleet peer 的 `satisfied_by` 是同一次派工後三個 exact rule ID 全到齊；其他 kind 維持一列證據即可。Digest 綁 verifier／failure domain／job／machine＋policy；刻意不綁工作單狀態，因為預覽到套用之間工作單結束是預期，不是 stale |
| `POST` | `/v1/operator/verifiers/{id}/assignments` | `/jobs/{id}` 的派工面板 | `verifier assign` preview→apply | `operate`；要求 preview digest、逐字相同的 `confirm_verifier_name` 與 `Idempotency-Key`；派工列、receipt 與 audit 同一 transaction。同一組 verifier＋job 可再派一次；fleet peer 要等該次派工後三條必要規則全到齊才不再出現在 polling 清單。派工永遠不決定工作單成敗；只有完成的 fleet-peer report 參與 stable promotion |

Machines list/detail/evidence 由 Web SSR 直接呼叫同一個 in-process operator service，不 hairpin 回自己的
JSON route。List 的 cursor 綁全部 filters 與首頁 registry insertion ceiling，後頁排除之後才建立的
machine；`matched_total` 與 ceiling 內 global totals 分開。這仍是 **live keyset**：既有列的 health、
channel、retire/unretire 與 filter membership 可在頁間改變。每次 response 的 evidence query
以該次 `evaluated_at` 的 Hub `received_at` 為上限，但不保證跨 query/table 的 atomic snapshot；restore、
`VACUUM` 或 stopped maintenance 後須丟棄 cursor。DTO 對 display name 做 invalid UTF-8/control/Cf
safe projection 並保留 issues/altered-fields，也不包含會夾帶 path／agent error 的 free-form reason 或
agent 自報版本；這些 evidence 必須等獨立 disclosure contract。
Jobs list/detail 也由 Web、JSON 與 CLI 共用 operator service。List 的 opaque cursor 綁住 filter 與
第一頁取得的 per-traversal creation ceiling，所以後頁不會混入之後才建立的 job；它仍是 **live
keyset**，不是 snapshot：既有 job 的 state、lease、event/verification counts 可以在翻頁間改變，
使用 state filter 時，成員甚至可能跨頁進出，total/state counts 也只是該次 evaluation 的讀值。
Cursor 只對同一 ledger generation 的連續 traversal 有效；stopped maintenance、restore 或手動
`VACUUM` 後必須丟棄舊 cursor 並重讀第一頁，server 不把 hidden rowid 當 durable generation token。
工作單可保存最多 128 條同機、immutable、ordered prerequisite edges。`/v1/jobs/next` 只回全部
prerequisites 已成功且同資源沒有較低 nonterminal revision 的 runnable head；不同資源的 revision
互不比較，以建立順序挑選。任一 prerequisite 進入 failed/rejected/lease_expired/manual_intervention，
Hub scheduler 會在同一交易把所有仍未開始的 descendants 收成 rejected，並各留一筆
`DEPENDENCY_FAILED` event；claim SQL 與 DB trigger 都會擋住依賴未滿足的 child。
JSON safe projection 省略 desired spec、raw event payload、verifier command、stdout/stderr 與
free-form detail；safe Store query 也不選取這些 raw content 欄位，事件／驗證只回受限 metadata
和 counts。Agent event payload／verification excerpts 的寫入上限是 64 KiB，verification command
是 16 KiB。HTML job detail 不再有 raw Store-model bridge：`/jobs/{id}`、`GET /v1/operator/jobs/{id}/evidence`
與 `job evidence` 共用 `operator.Service.JobEvidence` 的 typed disclosure contract（`schema_version=5`）。
desired spec、verifier rule/command/stdout/stderr 與 window 內最後一筆 rejected 事件解出的 code/detail
都經 invalid UTF-8/control/Cf scrub，並以各欄自報的 `max_bytes` 截斷（spec 與 verifier command/stdout/stderr 16 KiB、
rule_id 256 bytes、reported_phase 與 rejection code 64 bytes），帶 bytes/truncated/issues；`disclosure.max_field_bytes`
只是各欄上限的最大值，不是逐欄承諾；raw event payload 只回
byte 數；每段 1..100 筆並標 total/truncated；rejection code 另標是否屬於協定已知集合。每筆 event
明列 producer：agent callback 是該 job machine 的 `executor_agent`／machine bearer，依賴圖判決是
`hub_scheduler`／`dependency_graph`；rejection projection 必須與原 event producer 相同。
Verification 固定 `independent_verifier=false`。新 event/verification row 原子保存
producer/role/authority，verification 另存 Hub `received_at`；升級前 row 明列
`provenance_recorded=false`，legacy verification 的 `received_at=null`。
Verification 仍由執行工作的同一支 client agent 產生，尚未形成 executor 之外的 failure domain；
保存 provenance 只是為之後接獨立 verifier 建立邊界，不是雙觀測。

Audit Web、JSON 與 CLI 同樣只走 `operator.Service.ListAudit`。Action 可重複，其他 exact filters
包含 machine、outcome、principal、capability、source kind、correlation 與秒精度 RFC3339 時間窗；
cursor 綁住全部 filters、最後一筆 writer sequence 與第一頁 creation ceiling。`matched_total` 是
denial sampling 前的符合數，`total` 是採樣後整段 traversal 的可見總數；預設只納入全 traversal 最新 50 筆
`operator-denied`，`denials=all` 才不採樣。這仍是 live keyset，不是 snapshot；unsafe denial 本身
另受最新 1000 筆 bounded ring 保護，restore、VACUUM 或 ring deletion 後舊 cursor 不具 durable
generation 保證。Safe projection 不直接序列化 ledger row：畸形時間／結果改為 `null` 並附 `issues`，
無效 UTF-8、Unicode control/format 字元會替換且列入 `altered_fields`。

API 與 CLI 的 `--json` 保留 `schema_version`、`consistency`，以及稽核與裝置清單的 `creation_ceiling` 或變更記錄的 `creation_ceilings`。
主控台和 CLI 的摘要顯示筆數與時間。`service-token-list` 的 `subject` 留空表示所有服務權杖，`issues` 不含 `empty_subject`。
其他動作若 `subject` 留空，`issues` 必須包含 `empty_subject`，主控台顯示「缺少對象」。

Changes Web、JSON 與 CLI 只走 `operator.Service.ListChanges`。名冊建立／retire／unretire 與 Hub
state history 是逐筆 durable transition；identity、credential、CLI、systemd 與 OpenClaw 則只比較
window 起點與終點的最新 Hub-received observation，不能被稱為完整事件流。Window 固定為 `(from,to]`，
預設 24 小時、上限 30 天；排序與成員資格只用 Hub-owned time，agent `measured_at` 獨立呈現。
Cursor 綁 exact filters、window/evaluation instant 與 registry/lifecycle/state/observation/retention ceilings；
續頁期間若 retention 刪除 observation row，server 回 `410 CHANGE_TRAVERSAL_GONE`，而不是位移資料。
Exact filters 下推至 Store；`total`、相容欄位 `matched_total` 與 kind counts 都描述篩選後完整 traversal，
兩個 total 必須相等。單次 read 最多檢查 250,000 筆 window observation、每個 selected source
250,000 筆 malformed timestamps、10,000 endpoint keys、10,000 transitions、32 MiB candidate metadata
與 32 MiB endpoint payload，超過即回 `422 CHANGE_READ_TOO_BROAD`；最多兩個
並行查詢，額滿時最多等兩秒，仍忙碌則回 `429 CHANGE_READ_BUSY`。查詢逾時（10 秒）回 `503 CHANGE_READ_TIMEOUT`。
這兩種回應都包含 `Retry-After: 1`。主控台提供「重試」連結，保留原查詢。Safe DTO 只含固定 typed fields；credential／CLI／
systemd subject 僅保留公開 allowlist，未知值固定成 `(redacted subject)` 且不可作 query filter。
Raw payload、hostname/account/path/PID/argv/free-form note/error/reason 不會離開 operator projection；
retention、舊 ledger registry/state transition tracking 起點及 malformed/unplaceable timestamp 都在
coverage 明列；被 kind/subject filter 排除、未實際讀取的 observation/registry/state source 則回
`not_applicable`，client 會核對該值與 request。State source 使用 append-only event ledger；升級時回填仍存在的 span，但不假裝重建
升級前已被同秒覆寫掉的值。

Artifacts 與 Standard Store 是完整的 native vertical slice。Apps 提供「概觀、OpenClaw、Store、
Profiles、Assignments、Artifacts、Fetch、Operations」八個可發現 submenu，並有 package/profile
safe lists、artifact/fetch-operation safe detail 與 preview/apply。Catalog list
只做 bounded/no-follow 的 sidecar、檔案類型與大小 inspection，所以 matching entry 明列為
`available_unverified`；detail 才在已開啟的 descriptor 上完整重算 SHA-256，相符後回 `ready`。
單筆 malformed sidecar、orphan tarball 或 size mismatch 各自保留 `invalid`／`unavailable` evidence，
不把整個 catalog 變成「零」，也不把 local path、upstream tarball URL 或 fetched-by identity 投影給
operator。

Fetch policy 支援 exact `openclaw@semver`、`node-runtime@major.minor.patch`、
`hermes-agent@major.minor.patch`、`claude-code@major.minor.patch`、`codex@major.minor.patch`、
`grok@major.minor.patch`、`bat-server@major.minor.patch` 與 `antigravity@major.minor.patch`。OpenClaw 固定從
`https://registry.npmjs.org` 取得 exact tarball，流式驗 upstream SHA-512 並計算 Hub SHA-256。
Node runtime 固定從 `https://nodejs.org` 取得 `SHASUMS256.txt`，同時 pin Linux／Darwin `.tar.gz`
與 Windows `.zip`（x64／arm64）共六份 archive，逐一驗 SHA-256，再以 canonical path、mode、owner
與 timestamp 建成 deterministic gzip/tar bundle；Windows zip 的 `node.exe`／`node_modules/` 重排成
bundle 的 `bin/node.exe`／`lib/node_modules/`。
Hermes 固定從 Docker Hub 取得 exact `nousresearch/hermes-agent:v<version>`，pin upstream index
digest 與 Linux amd64／arm64 完整 OCI descriptor closure，再建成 deterministic OCI gzip/tar bundle。
Claude Code 固定從 `https://downloads.claude.ai/claude-code-releases` 讀取 exact
`manifest.json`，釘住 linux／darwin／windows amd64／arm64 六份 official binary SHA-256，
再建成 deterministic gzip/tar bundle。
Codex 固定從 `https://releases.openai.com/codex/releases/<version>/release.json` 讀取 exact release，
要求 `tag_name` 為 `rust-v<version>`，只下載 linux musl、darwin 與 windows msvc 的 amd64／arm64
六份 `codex-package-*.tar.gz`。每一份 digest 必須同時符合 release.json 與
`codex-package_SHA256SUMS`，再建成 deterministic gzip/tar bundle。GitHub fallback 與 `latest` channel
不在這條 intake。Antigravity 從
`https://antigravity-cli-auto-updater-974169037036.us-central1.run.app` 讀六份 latest-pointer manifest，
並從 `https://storage.googleapis.com` 下載官方檔。只有上游目前發佈的 `major.minor.patch` 可以取得；
版號不含 build id。bundle 是 `antigravity/<os>-<arch>/<official file>` 加上 `manifest.json`。
Grok 固定從 `https://registry.npmjs.org` 取得 exact `@xai-official/grok` 與六個 `@xai-official/grok-<os>-<cpu>` 平台套件。
BAT Server 固定從 `https://api.github.com` 讀 `tony1223/better-agent-terminal` 的 exact release，不收 draft 或 prerelease，
只取 linux amd64／arm64 asset。
這八種 source 都停用自動 redirect；只有 BAT Server 的 release asset 在 GitHub release hosting 內
手動跟最多 5 次 redirect，每一跳重新驗證 URL。Hub 程序啟動時的 `HTTPS_PROXY`、`HTTP_PROXY` 與 `NO_PROXY`
決定是否經 proxy，request 不能指定 proxy。經 proxy 的 HTTPS 是到固定上游 host 的 CONNECT tunnel，TLS 仍驗證該 host，
URL、host、大小與 digest 檢查都不變。全部 source 都使用 private `0700` directory、`0600` temp、fsync 與
identity-collision-checked atomic publish。Preview/apply 綁同一份 exact source identity，source plan 只供 worker 使用，
不進 public operation DTO。

Artifact fetch intent、immutable idempotency receipt 與原始 structured audit 在同一 writer
transaction。Queue state 是 queued/running/succeeded/failed，phase 是
queued/downloading/verifying/publishing/complete；progress 只能單調前進。Hub 在 READY 前只做
local recovery：清理 stale temp，並替所有 running operation 換掉舊 authority；真正的 registry I/O
在 READY 後由單一 runtime worker 先 oldest-first reclaim running work，再持續 claim queue。每次
claim/reclaim 產生新的 run token，舊 worker 的 progress 或 terminal write 會被 fence；暫時性
terminal write 失敗留下的 running row 也會由下一輪安全 reclaim。正常 CLI 的 `artifact list/show/fetch`
與 `artifact fetch list/show` 都走
deterministic discovery HTTP；只有明示 `--db` 才進 stopped-service fence。HTTP enqueue 在送出前
建立 fsync、`0700`/`0600`、no-clobber private recovery receipt，綁 exact request/key/reason/digest/
authority；ambiguous response 只可用 `--recovery-file` 原樣 replay，完整結果寫出後才 inode-checked
清除。Web/JSON safe operation 不回 worker URL/token、idempotency key、request digest 或 private reason。

Updates 不再由 HTML 自己拼 Store rows；`operator.Service.Updates` 與
`GET /v1/operator/updates` 在同一 caller-supplied evaluation instant 組合 artifact page、canary/stable
成員、最後觀測版本與 Hub 收件時間、latest safe deployment、rollout plan 和 stable promotion gate。這是 read/preview
composition，不是第二個 deployment writer；artifact 在 overview 仍是 metadata-only，真正 create/
promotion 繼續走 Deployments preview/apply，且會重新驗 material bytes。
Updates 的空畫面依操作順序連到三個既有的人工作業入口：Fetch 取得支援的 artifact、Machines
指派 channel、New Deployment 預覽 canary。New Deployment 沒有候選材料時也連回 Fetch 與
Machines，而不是把唯讀 catalog 當成下一步。這些連結沒有新增 API contract。

Apps 的 Profiles 與 Assignments 是變更入口；`/reports/profile` 是唯讀核對入口。三頁互相使用
明確標籤連結，且 Store、Profiles、Assignments、Artifacts、Operations 的空畫面會指向各自缺少的
前置作業。它們仍共用既有 operator projections 與 mutation routes。

Deployments list/detail 同樣回 explicit safe DTO；Web template model 不接 raw desired spec、artifact
URL/provenance 或 `created_by`。List cursor 綁 exact channel/state/stuck filters 與最後一筆 keyset
位置，但仍是 live traversal：既有 deployment 的 state、counts、stuck 與 action eligibility 可以在
翻頁間改變。Create/Continue/Retry/Abandon 都分成 preview 與 apply；apply 只接受 canonical
lowercase `sha256:` preview digest，既有 deployment 另綁 `control_revision` 與至少為 1 的
`opened_batch`，且已耗盡的 `control_revision` 一律 fail closed、不做整數 rollover。Create/Retry fresh 回 `201`，Continue/Abandon
fresh 回 `200`；所有成功 replay 都回 `200`、`Idempotency-Replayed: true` 且 body 亦為
`replayed=true`。Mutation、desired state/jobs、Hub event、receipt 與 audit 同 transaction；相同
key/body 先讀持久判決，不因今天 artifact 已移除或 target 狀態改變而重新執行。Create apply
要求六個 planning fields 全部明列；batch/timeout 的顯式 `0` 也在 service/ledger 前拒絕。
Initial/delayed batch 都將 OpenClaw spec artifact 綁到 job
template digest。成功 replay 還要能由 canonical success receipt、request-digest-bound 原 typed
confirmations、完整 durable
deployment/job/target graph 與唯一原始 success audit 反證；Retry 連整條 ancestor lineage 都重驗。
Graph 同時約束 deployment 與 desired-state identity、target machine 仍在 registry、job state 為已知值，
以及 terminal state 與 `terminal_at` 證據相符；同資源任何殘留的非終態 deployment job 也不得被
finished/corrupt ledger 藏過新的 owner admission。會再開 job 的 delayed batch／Continue、Retry、
promotion 與 cached-success evidence 另逐張核對 linked job artifact digest 與 OpenClaw spec；
fresh finish-only Continue／Abandon 不依賴已下架的 material。Promotion 也重新驗每一代 attempt 的 stored
batch plan，不能把超過 blast-radius 上限的 legacy canary 當作合格證據。
拒絕 replay 則只信 canonical rejection code/detail 與唯一原始 failed audit，不讀今天的 fleet state；
兩者都不能只因 cached JSON 能 decode 就相信。

Stable promotion 的 public contract 由 deployment preview `schema_version=6`、deployment action
`schema_version=4` 與 updates `schema_version=5` 共用。`promotion.independent_required` 固定明列；
`independent_passed_targets` 必須等於 `independent_targets` 裡的 passed 數。每個 target 都帶 exact
machine、`job_id` 與十一種 state 之一與對應的 typed `next_step`。`job_id` 只有 `canary_not_succeeded` 可以是空的，其餘 state 必須是 exact job；重複的 job ID 只在非空的 ID 之間檢查。strict client 會重新計數並拒收 unknown
state、錯誤 next step、重複 machine、重複的非空 job、nil slice，或宣稱 allowed 卻有未通過 target 的 body。
`release_mismatch` 要求修復後重跑 canary；`release_unreported` 要求先升級舊 verifier，再重新派工。
Gate 只在 stable promotion 生效：工作單完成仍只採 executor evidence。

`clawctl-hub deployment create|continue|retry|abandon` 的 HTTP mode 會在 apply 前原子建立
private canonical recovery receipt；預設位置是
`${XDG_STATE_HOME:-$HOME/.local/state}/clawctl/deployment-recovery/`，目錄收斂為 `0700`、檔案
為 `0600`。Receipt 綁定完整 request、idempotency key、private reason、artifact 的明確
省略與 exact HTTP/DB transport；ambiguous response 後以同 action 加
`--recovery-file <absolute-path>` 跳過 preview 並重放原請求。CLI 只在完整結果寫出後才
以 inode-checked unlink 清除 receipt；apply/output 不確定時保留。Direct DB 不自動建檔，
但可明示 `--recovery-file`。

Machine channel、machine lifecycle、enroll-token create、pending-ticket revoke、Artifacts read/fetch、Updates read、Deployments read/control、Tailnet Settings、Retention Maintenance 與 Restore-drill Maintenance
是目前已收斂的 canonical operator vertical slices，也不代表
整個 operator plane 已完成。
Machine channel 的 optimistic revision 已能防 stale form；LocalAPI app-cap authorization 與
stdlib CSRF 已由整個 operator mux 共用。通用 `preview_digest` 在新 lifecycle 寫入已落地；尚未遷移的 mutation 與完整 `correlation_id` 仍是明列缺口。CLI 的 HTTP mode 要求操作者
明示 `--confirm-name`；新 request 預設產生 key 並使用 GET revision，ambiguous response 後則可把
原本的 `--idempotency-key` 與 `--expected-revision` 成對重用，保留完全相同的 canonical body。
Client 只接受 literal Tailscale IP 的 canonical `http://IP:port`，不讀 ambient proxy、不 follow
redirect，且 success body 的 machine ID、requested channel、typed display name、revision 與
`ETag` 必須彼此一致。Discovery 不讀 machine bearer 所在的 `agent.json`，也不把 server-side
`hub.env`／`CLAWCTL_PUBLIC_URL` 當 client authority。
`415`、畸形、未知欄位、尾隨內容與
過大的 JSON 等 transport rejection 會留下失敗 audit，但不占用 idempotency ledger、也不
冒充已取得 canonical digest；修正 request 後可以沿用同一把 key。
最上層有未知或大小寫不符的欄位時，回 `400 BAD_REQUEST` 並列出該路由接受的欄位，例如
「Remove fields that are not allowed. Allowed fields: item_ids, decision, for_seconds, until, reason.」。大小寫
不符的欄位會寫出正確拼法，例如「Write the field as reason.」。回應不會重複 request 裡的其他欄位名稱。

Machine lifecycle 的 `active` / `retired` 是名冊狀態，不是 credential rotation。原生
read/preview 會同時投影 lifecycle 分母、channel revision、保留的 agent credential、pending
enrollment tickets 與非終態 job；preview 另回這台機器當下開啟的終端工作階段數。
這個數字是可由被退役者改變的 preview-time 事實，不進 impact、preview digest、apply response 或
immutable receipt；preview digest 仍綁定其餘影響與獨立 `lifecycle_revision`。退役會讓 machine
bearer 驗證與未過期 pending ticket 兌換失效，並結束套用時仍開啟的終端工作階段，
但不刪 credential、ticket、registry row、channel 或歷史；因此恢復為 `active` 時，
保留的 bearer 可能立即重新通過驗證，未過期票券也可能重新可兌換。兩個方向因此都要
reason 與 exact display-name confirmation。Active → retired 若還有非終態 job 必須拒絕，
避免在 agent 立即失去驗證後留下無人可收的工作單。真實 transition 會將
projection、revision+1、append-only lifecycle event、immutable idempotency receipt 與原始 structured
audit 在同一個 writer transaction commit；no-op 也會留 receipt/audit，但不增 revision、
不建 transition event。相同 key/body 只回放原判決，不以今日狀態重新解釋。

預覽或建立註冊票、核准加入及重新命名時，裝置名稱須為有效的 UTF-8，長度為 1 至 256 位元組。
建立註冊票、從 Tailnet 選取裝置、核准加入和重新命名時，名稱欄位會即時顯示位元組數。超過 256 位元組時，請縮短名稱後再送出。
名稱首尾不可有空白，也不可含控制字元或 Unicode 格式字元。名稱無效時，操作員 API 會傳回
HTTP 400，註冊票的錯誤碼為 `BAD_DISPLAY_NAME`，重新命名則為 `MACHINE_RENAME_INVALID`。
重新命名或編輯備註時，即使原名超過 256 位元組，也須用預覽顯示的完整原名確認。
註冊票建立後，權杖只會顯示一次，請當場儲存。

主控台建立的註冊票有效期為 2 小時。CLI 預設為 24 小時，送出請求前會檢查 `--ttl` 是否為 `1m` 到 `24h` 之間的整秒數。
`enroll-token --preview` 顯示確認前後的裝置總數、預計到期時間（UTC）及建立註冊票的指令。
請將 `REASON` 換成加上引號的理由。指令包含新的 `--idempotency-key`，以及綁定名稱、有效期、監控模式與原則的 `--preview-digest`。
達到上限時，CLI 會顯示尚未退役的裝置數與上限，不提供建立指令。請將不再使用的裝置退役或提高上限，再重新預覽。

Machine registry row、token hash、redacted idempotency receipt 與
structured audit 在同一個 transaction commit；DB、audit 與 response cache 都沒有 token 明文。
Fresh response 若在網路上變成 ambiguous，資訊上不可能同時做到「Hub 不保存／不重顯明文」與
「client 無損取回」。因此相同 key/body 的 retry 不另開票，只回原 machine receipt。若原票仍有效，請先撤銷。
將未報到的註冊退役，再用新的 key 預覽並建立新的註冊與票。目前沒有原
machine reissue。CLI 對這種 redacted
replay 保持 stdout 空白並以 non-zero 結束，不能把 receipt 誤當成可用 token。

Pending enrollment ticket 的撤銷與 active agent credential 是兩種不同 capability。撤銷只讓尚未
兌換的 ticket 失效；不刪 registry row、不改分母，也不輪替或撤銷已啟用 agent bearer。Preview
以 exclusive expiry boundary 說明 ticket 是否已過期。撤銷 API 與 `clawctl-hub enroll-token revoke` 仍可移除過期且未兌換的註冊票。apply 與 enroll redeem 競爭時由同一個
SQLite writer transaction 決勝，不能同時成功。撤銷 replay 只回不含 secret/hash 的完整 receipt，
因此 CLI 將它視為成功，而不是重新執行刪除。

Live Hub 在 `Store.Open` 前取得 process-lifetime writer lock，並在既有 DB 的任何 writable open 前
驗完 17 張 Phase-1 基線表、精確欄位 metadata、PK/UNIQUE/FK 與 `schema_meta=1`；因此所有同 process 的
HTTP handler 都受同一把 fence 保護，包括尚未改走 canonical JSON API、仍直接呼叫 store 的
Web forms。這解的是第二個 Hub／direct process 同開 ledger，不等於 Web 已有 API parity。
Machines/Jobs/Artifacts/Deployments read/control、machine-channel 與 enroll-token 的明示 `--db` 都會先驗 canonical existing ledger，依序取得 lifecycle（upgrade）
與 writer lock，拒絕 active/stale maintenance marker，再證明受控 systemd Hub 對同一 binary／
DB 完全停止並重驗同一 schema identity；Machines read 另把 shell 載入的 expectations fingerprint
與 DB 中 Hub 最後發布的 active workload policy 對齊，不一致就拒絕產生判決。不符合就會 fail closed。
`job create --kind noop` 已使用 canonical diagnostic preview/apply service，正常模式走 HTTP；
明示 `--db` 時使用同一 service 與 stopped-service fence。其他 standalone direct CLI 尚未全部
接上這組 locks。

### Read / telemetry

| Method | Route | 用途 |
|---|---|---|
| `GET` | `/healthz` | Hub process readiness |
| `GET` | `/metrics` | Prometheus evidence；只接受啟動時釘住的 literal Tailscale `IP:port` Host；名冊分母是 lifecycle-only `clawctl_machines_total`，不另曝露 legacy `clawctl_machines_expected` |

HTML、CSV 與 `GET /downloads/agent/{arch}` 是 browser/BFF surface；bundle download 要求
`view` capability。`amd64`／`arm64`（及 `linux-amd64`／`linux-arm64`）是 Linux ELF 包，
既有 URL 與 `clawctl-agent-bootstrap-linux-*.tar.gz` 檔名不變；`darwin-amd64`／`darwin-arm64`
是 Darwin Mach-O 包，下載檔名為 `clawctl-agent-bootstrap-darwin-*.tar.gz`；各包的檔案清單以
`ops/agent-bundle-layout.txt` 為準。每次下載重開
no-follow descriptor 並重驗版本、可執行檔架構、archive layout（Linux：installer 與 systemd
units；Darwin：`install-agent-macos.sh` 與 LaunchAgent plist）、大小與 SHA-256。這些 routes
不冒充穩定 JSON API。
主控台拒絕連結或表單時，HTML 頁面保留 4xx 狀態碼、導覽與返回連結。
例如，找不到裝置時回傳 404，提供返回 `/machines` 的連結。登入表單不完整時回傳 400，
提供返回 `/signins` 的連結。API 回應與檔案下載各有自己的格式。

`POST /preferences/navigation-language` 也是 `view` HTML route，而且是唯一歸為 `view` 的 unsafe
route：form 恰好一個 `locale`（`en`／`zh-Hant`）與一個 `return_to`，URL 不帶 query；cross-site
POST 在 handler 之前以 `403 CROSS_ORIGIN_REQUEST` 拒絕並留下 denial 稽核。成功時
以 HttpOnly、SameSite=Lax、Path=/ 的 browser cookie 保存管理中心導覽偏好，再以 `303` 返回同站且
長度受限的 `return_to`。GET 和 HEAD 頁面保留路徑與查詢參數。
在預覽頁面切換語言會以 GET 開啟原表單。註冊會返回 `/machines/enrollment`，
裝置動作會返回 `/machines/{id}?section=actions`。操作結果或拒絕頁面使用同站的返回連結。
若 POST 回應沒有有效的返回頁面，則返回 `/`。
表單無效或語言不受支援時，會回傳 400，不設定 cookie。返回連結使用通過驗證的 `return_to`，
若沒有唯一且有效的目標，則返回 `/`。
「待處理事項」會保留有效的裝置篩選條件。若篩選條件遭拒，則返回所有裝置的佇列。
切換語言不寫入資料庫、稽核記錄或機隊狀態。導覽、頁面標題與主控台內容都會使用選定的語言。
Machine/public 與 operator 的兩份 route manifest 在啟動時雙向核對且不得重疊；
machine `/v1/` plane discriminator 必須是 literal，避免 wildcard 在 root mux 蓋過
`/v1/operator/*`。

## 3. Operator parity ledger

`✅` 是現在可用；`△` 是只有 read/preview/detail，或仍繞過 HTTP operator API；
`—` 就是尚未交付，不能把它解讀成刻意不做。

| 能力 | UI | Operator JSON API | CLI | 下一個收斂動作 |
|---|---:|---:|---:|---|
| Machines list / detail | ✅ list／△ detail evidence | ✅ list／△ detail evidence | ✅ list + show + evidence | List v2、detail v5 與 machine evidence v4 已有 strict typed contracts。Detail v5 收斂 Hub judgement、bounded findings、expectation display definitions、artifact/event evidence、monitor、identity/resources、24h check-ins、state history 與 durable identity hints；retired diagnosis 與 fleet state 以 `affects_fleet_state` 分離。Expectation/artifact/event 文字 display-only，不做 path/secret 內容掃描；artifact freshness 不讀內容、不冒充 outcome，event 只使用 operator-declared enum 與 agent 結構化 counts，不掃關鍵字。Evidence v4 負責 OpenClaw／CLI、credentials／occupancy、systemd、run-summary/journal。Pending HTML 與 BAT connect 已分別改讀 dedicated typed operator service／coordinate-bearing BFF v1，Machine detail HTML 不再有 raw Store bridge；獨立 verifier 仍不存在；`7082e5d`、pending bridge `faa0659` 與 BAT bridge `c82de07`／`713f276` 已 live 驗收 |
| 機器 channel 讀／改 | ✅ | ✅ | ✅ | CLI 預設以 deterministic discovery GET+PUT；typed confirmation／retry inputs 完整，`--db` 只保留 exact stopped-service break-glass；`bf39c04` 已 live 驗收 |
| 機器指派使用者讀／改 | ✅ | ✅ | ✅ | 選擇 Tailnet 使用者或本機帳號、預覽、名稱確認、版本檢查與請求重放；`none` 取消指派；來源不可用與空名冊分別顯示 |
| enroll token 建立 | ✅ | ✅ | ✅ | canonical preview/create、一次性 secret delivery、idempotency/recovery 與 stopped-service `--db` 已完成；`88fb5ff` 已 live 驗收 |
| pending enrollment ticket 查詢／撤銷 | ✅ | ✅ | ✅ | canonical get + preview + idempotent revoke；固定顯示 registry 保留、分母 0、active credential 不受影響 |
| 註冊上限 | ✅ | ✅ | ✅ | 上限算的台數與註冊報告的分母共用同一條判準；「沒有設上限」與「上限 0」是兩件事；改上限走 preview/`expected_revision`/idempotency，取消是 upsert 不是刪列；擋人那一次數在開票的同一筆 writer transaction 裡 |
| 軟體清查 | ✅ | ✅ | ✅ | 只讀 Hub 已經持有的 `cli_tool` 觀測，不新增任何要 agent 自己說「我做到了」的欄位；「沒有觀測」與「沒有安裝」分成兩種狀態；總覽那張表已改讀同一份 operator projection，`internal/web/toolmatrix.go` 已移除；`schema_version=2` 起每一格再帶「那個版號講的是不是正在跑的那一份」，2026-09-12 實測 17 格裝著的沒有一格量的是正在跑的那一份 |
| 每機安裝狀態（指派意圖 vs 觀測）| ✅ | ✅ | ✅ | 比的是 Hub 自己知道的兩件事：最後一筆安裝意圖，跟最新一筆工具觀測。意圖的解析與 agent 收到的那一筆同規則（machine ∪ channel 取最大 revision，計數器 key 是資源不是 scope），所以頁面不會跟機器實際收到的不一致；noop 診斷單不算安裝意圖。對不起來拆成五種各有下一步的答案，不併成一個「未知」；「指派的比看到的舊」不講成失敗——指派以外的安裝路徑這個 Hub 看不到，那句限制隨報告送到每一個平面 |
| 錯誤記錄 | ✅ | ✅ | ✅ | [報告 → 錯誤記錄](ERROR_API.zh-TW.md#操作員查詢)、四個 `/v1/operator/error-records/` 端點和 `report errors` 可查詢 Hub 在過去 24 小時、7 天或 30 天收到的記錄。 |
| AI 用量 | 是 | 是 | 是 | 在「報告」的「AI 用量」、`GET /v1/operator/usage`、`report usage` 或操作員 Agent 的 `usage` 工具查看各機器的詞元總計或單機每日明細。 |
| 用量警示 | 是 | 是 | 是 | [用量燈號](AI-POLICY.md#usage-lights)、`/tenant/usage-alerts`、`/v1/operator/usage-alerts` 和 `usage-alerts`。 |
| 發佈的 vs 指派的（profile 發佈 vs 指派） | ✅ | ✅ | ✅ | Web、CSV 匯出、報告落地頁與子選單那一列、JSON API、`report profile` 子命令與 store 讀取器（`FleetProfileAssignments`、`FleetIntentVersions`）都已交付。一列是「一份已發佈的 revision × 它點名的一個套件版本」，不是一台機器一列——後者會讓一份一台都沒指派的 profile 在匯出檔裡一列都沒有，而那正是這份報告存在的理由。用戶端自己把每一格重數一次，連「這一列該是哪一種狀態」都自己算——那四種狀態只差一句話。缺的只剩部署 |
| active agent credential rotate／revoke | ✅ machine page credential panel＋review | ✅ GET＋rotation/revocation preview/apply | ✅ `machine credential [--rotate|--revoke]` HTTP | Catalogue kinds `rotate_credential`／`revoke_credential`. Rotate: preview, reason, digest, `Idempotency-Key`, audit; the Agent rotates at its next check-in and the old credential stops 10 minutes after the new one is first used. Revoke adds a typed display name and refuses the Agent at once; the registry row and history stay and the way back is a new enrollment ticket. Not the pending-ticket revoke above |
| retire / unretire | ✅ machine detail＋preview/confirm | ✅ GET/preview/PUT | ✅ `machine lifecycle` HTTP／break-glass | Retire preview 明列當下開啟的終端工作階段數與套用時仍開啟者會結束；count 不綁 digest/receipt。獨立 revision、typed confirm/reason、active-job blocker、atomic event/receipt/audit 已實作並經合約測試；`c91695b` 已 live 驗收（retired→retired no-op 與 CLI/JSON replay） |
| Connect BAT 導向 | ✅ | — | — | 維持 `MachineConnect` v1 typed BFF action，不設 coordinate JSON route；Hub 不做代理。Web 只交四種 typed outcome、同一份 measured projection、reason 與 verified Actor 給 injected operator service；service 固定 connect audit 的 action／subject／safe detail，拒絕 impossible shape。Audit 是 best-effort button evidence，不阻擋已量出的 redirect，也不涵蓋人手複製 URL |
| artifact list / detail | ✅ | ✅ | ✅ HTTP | List 明列 metadata-only `available_unverified`；detail 才完整 hash 成 `ready`，malformed item 隔離且 safe DTO 不曝 URL/path/provenance identity |
| artifact fetch / operation status | ✅ | ✅ | ✅ HTTP | Fixed npm/nodejs.org/Docker Hub/downloads.claude.ai/releases.openai.com/Antigravity manifest/api.github.com origins、OpenClaw、multi-platform Node runtime、Hermes OCI、Claude Code、Codex、Grok、Antigravity 與 BAT Server intake、durable async queue/progress、startup recovery、run-token fencing、idempotency/audit 與 private CLI recovery receipt |
| updates overview / channel preview | ✅ | ✅ | —（strict Go client） | Native read model 共用 artifact page、channel members、latest deployment、rollout 與 promotion gate；mutation 仍走 Deployments |
| deployment preview | ✅ | ✅ | ✅ HTTP | 共用 verified artifact、target snapshot、promotion policy 與 digest |
| deployment create | ✅ | ✅ | ✅ HTTP | UI/API/CLI review/typed confirm；stable promotion 逐 canary target 要求被指派的 active fleet peer 完整通過三條規則，且結構化 release version 等於 canary exact version；不可繞 promote lock |
| deployment continue | ✅ | ✅ | ✅ HTTP | control revision + opened-batch CAS、idempotency、atomic audit；stable promotion 沿用同一份獨立證據 gate |
| deployment retry | ✅ | ✅ | ✅ HTTP | 只預選 exact terminal-failure targets；新 attempt 有 lineage |
| deployment abandon | ✅ | ✅ | ✅ HTTP | full-ID confirmation + terminal-job gate + unopened impact |
| deployment list / detail | ✅ | ✅ | ✅ HTTP | safe DTO 供 CLI/UI 共用；detail 是 `schema_version=4`，每個已開單 target 帶八種獨立 verdict 之一，另有由 targets 推導的 rollup 與 `previous_release`；不曝 raw spec/created_by |
| noop protocol drill | ✅ Diagnostics submenu＋preview/confirm | ✅ preview/apply | ✅ HTTP／break-glass | 固定 noop spec、不改機器設定；atomic desired/job/receipt/audit，建立後進入 job detail |
| global job list / detail / evidence | ✅ | ✅ safe projection＋typed evidence | ✅ `job list/show/evidence` HTTP | creation-ceiling pagination 仍是 live keyset；raw evidence 已改為 typed bounded disclosure（`schema_version=6`，agent/Hub event producer、role/authority、row provenance、兩個 clocks 與 independence 明標，另有八種 verdict、expected／observed version 的獨立證據段與派工段）；agent-03 的 fleet-peer verifier 已用獨立 bearer 與 failure domain 寫入正式帳本 |
| audit ledger | ✅ | ✅ safe projection | ✅ `audit [list]` HTTP | 完整 exact filters、creation-ceiling cursor 與 bounded denial sampling 已交付 |
| tailnet inventory reconcile | ✅ Tailnet Settings＋Enrollment 摘要 | ✅ `GET /v1/operator/tailnet` | ✅ HTTP／break-glass | Stable-ID reconcile、source observation time 與 unavailable typed state |
| ignore / unignore peer | ✅ preview/confirm | ✅ preview/PUT | ✅ `tailnet ignore|unignore` HTTP／break-glass | Reason、expiry、revision、typed hostname confirm、idempotency 與 atomic audit |
| 裝置設定原則（發佈／指派／套用狀態）| ✅ Devices > Configuration＋兩個確認頁 | ✅ board/preview/publish/preview/assign | ✅ `settings list/publish/assign` HTTP | Hub 每次 check-in 下發 effective settings 與其 digest，agent 回送它**實際在跑**的 digest，盤面只用這兩個 digest 的比較判定套用與否；不數心跳間隔、不讀 agent log。同值重發不產生 revision，`expected_revision` 不符明確 `409`。目前設定集合只有 check-in 與 observation 兩個間隔 |
| 裝置合規性（規則發佈／指派／判決／不合規動作）| ✅ Devices > 合規性＋兩個確認頁 | ✅ board/preview/publish/preview/assign | ✅ `compliance list/publish/assign` HTTP | 八種規則涵蓋報到新鮮度、Agent 版本、設定套用狀態、磁碟剩餘空間、是否接受工作單、軟體指派、AI 政策傳遞及 AI 政策生效狀態。Hub 每次讀取時都會計算判決與各項規則結果。未指派原則的裝置不予評估。缺少量測資料時不能判為符合，任何一條規則未通過則判為不符合。可觸發停發的規則持續未通過達寬限期時，`block_jobs` 會停發工作單，並以 `noncompliant` 為由將裝置排除在新部署之外。Hub 只用可觸發停發的規則判斷當下與每次報到時的動作。這些規則都沒有失敗時，寬限期重新起算，裝置可再次領取工作單 |
| AI 角色與傳遞 | ✅ 裝置 > AI 政策、角色頁與兩個確認頁 | ✅ | ✅ | [發佈、指派與簽發記錄](AI-POLICY.md) |
| prune | ✅ Maintenance preview/confirm | ✅ status/preview/apply | ✅ HTTP／break-glass | 已共用秒級 policy、evaluation time、revision 與十張表 exact counts；typed destructive confirmation、protected-newest evidence、idempotency 與 atomic delete/ledger/receipt/audit 已交付 |
| restore drill | ✅ Maintenance preview/confirm/operation detail | ✅ preview/enqueue/list/detail | ✅ HTTP／break-glass | 固定 standalone backup 身分與 SHA-256；durable async worker/startup fence；私有副本執行 production schema migration 與 SQLite quick check；成功才寫完成章，永不替換 live DB |
| Changes read | ✅ | ✅ safe projection | ✅ `report changes` HTTP | transition 與 endpoint delta 語意分離；Hub clock window、bounded paging、retention/malformed coverage 與 raw-evidence redaction 已交付；bare `report` 保留 legacy daily preview |
| Ticket usage | ✅ filter/table/CSV | ✅ safe projection | ✅ `tickets` HTTP text/JSON/CSV | 固定 receive-time snapshot、provider drill-down、成本與字串界線、coverage/disclosure 已交付；CSV 中可執行的前導文字會中和 |
| 獨立 verifier 註冊／撤銷 | ✅ Tenant administration > Verifiers 清單／詳細／註冊與撤銷確認頁 | ✅ preview/apply/list/detail/revoke-preview/revoke | ✅ `verifier list/show/register/revoke` HTTP／break-glass | 六條 canonical route 已走共同寫入契約（exact capability、純 preview、`preview_digest`、typed confirmation、revision CAS、`Idempotency-Key`、state＋receipt＋audit 同 transaction、一次性 secret）|
| 派工（指名 verifier 驗某一張工作單）| ✅ `/jobs/{id}` 面板＋確認頁 | ✅ assignment-preview/assignments | ✅ `verifier assign` HTTP／break-glass | `operate`；同 failure domain 在 preview 就以 `409 VERIFICATION_ASSIGNMENT_DOMAIN_CONFLICT` 擋下，不必等證據寫入被 403。「做完」定義為證據存在（同 job＋verifier 且 `received_at >= assigned_at`），沒有 claim／lease／state 欄位。verifier 平面只拿得到指派給它的單，因此被偷走的 verifier bearer 看不到整個機隊的工作單 |
| 跨故障域證據與 stable promotion gate | ✅ 工作單證據段＋部署／更新 review | ✅ job evidence v6＋deployment preview v4＋updates v5 | ✅ `job evidence` 與 deployment review | 工作單終態仍只採 executor 證據，避免「終態後才派工」形成死鎖；stable promotion 則要求每個 effective successful canary job 都有 active `fleet_peer_agent` 的完整三規則 report，且 `current_release` 的結構化版號與 canary exact version 相同。十一種 gate state 與 exact 下一步由 Hub 計算，Web／JSON／CLI 同步呈現；Hub 不解析 stdout 猜版號 |

### 軟體指派合規性

在 `rules[]` 中加入不帶參數的 `{"kind":"software_assignment"}`，或在 `compliance publish` 加上 `--software-assignment`。Hub 使用每機安裝狀態報告（結構描述第 3 版）。每項資源以裝置與通道指派中修訂號最高者為準，同號時以裝置指派為準。略過 `unassigned` 的項目。從未報到的裝置回傳 `never_reported`。

| 依序採用第一個符合的條件 | 結果 | `finding` | `observed` |
|---|---|---|---|
| 有任一項為 `removal_pending`、`assigned_newer`、`assigned_older`、`incomparable` 或 `absent` | `fail` | `software_differs` | 未通過的項目數 |
| 有任一項為 `observed_no_version`、`unobserved` 或 `unreported` | `unmeasured` | `software_unmeasured` | 量不到的項目數 |
| 至少指派一項，且全部為 `matches`、`assigned_no_version` 或 `removed` | `pass` | `software_matches` | 指派的項目數 |
| 未指派軟體 | `unmeasured` | `software_unassigned` | 省略 |

這條規則只影響裝置判決，不會停發工作單，不計入寬限期，也不會列入 `compliance_hold.unmet`。使用 `block_jobs` 時，請至少選用 `checkin_max_age`、`agent_version`、`settings_applied`、`disk_free_min_percent` 或 `jobs_enabled` 其中一種規則。

### AI 政策合規性

在 `rules[]` 中加入下列一條或兩條規則，都不帶參數。也可以在 `clawctl-hub compliance publish` 加上對應的旗標。

| 規則 | 旗標 | Hub 檢查的項目 |
|---|---|---|
| `{"kind":"ai_policy_delivered"}` | `--ai-policy-delivered` | 裝置持有依其角色簽發的 AI 政策。傳遞狀態為 `delivered` 即通過，即使政策輔助程式回報問題也一樣。狀態為 `rejected` 則未通過。 |
| `{"kind":"ai_policy_in_effect"}` | `--ai-policy-in-effect` | 裝置持有政策、政策輔助程式已套用政策，且受管檔案與政策相符。裝置拒收、未安裝輔助程式、輔助程式回報 `rejected`、`disabled`、`expired` 或 `problem`，或受管檔案有問題時，這條規則未通過。 |

從未報到的裝置回傳 `never_reported`。缺少 AI 政策量測資料時，兩條規則都回傳 `unmeasured`。「AI 政策已傳遞」以傳遞狀態 `none` 判斷未指派角色。「AI 政策已生效」先檢查有效角色是否為空，撤銷尚未完成時也一樣。兩者在未指派角色時都回傳 `ai_role_unassigned`。傳遞狀態為 `agent_update_required` 或 `monitor_only` 時，兩條規則都判為未量測。套用狀態為 `monitor_only` 時，第二條規則也判為未量測。

Hub 尚未依目前的角色與執行模式簽發政策時，等待回報的結果為 `ai_policy_unissued`。簽發後，`ai_policy_pending` 在[回報時限](AI-POLICY.md#compliance)前為未量測，到達時限仍未回報則未通過。`observed` 是自簽發起經過的整秒數。兩條規則只影響判決，不會停發工作單、改變 `block_jobs` 的寬限期或列入 `compliance_hold.unmet`。

## 4. API 或 CLI 的決策

正常 runtime 一律優先結構化 API。官方 CLI 只有三個角色：contract smoke、診斷、
break-glass。CLI 如果只是同一個 REST API 的 wrapper，它通過只證明另一個 client
能遵守 contract，**不算第二份部署成功證據**。

對 app update，證據鏈固定是：

1. operator API 接受 request、固定 targets 與 digest；
2. 唯一 executor 回報 receipt / stage / activate / exit；
3. executor 之外的 actual-state verifier 獨立讀 installed version、service、process 與 probe
   （Controller 執行時由 endpoint；agent 執行時由 Controller）；
4. Hub 依 operation / attempt / target 關聯兩份證據後才下 verdict；
5. 觀察窗仍一致才標 stable。

第 3、4 步現在都已接上。`verifiers` 三個 kind 對應三種故障域，寫入時以
`verifiers.failure_domain <> jobs.machine_id` 做結構性隔離，所以同一台機器不可能同時是
執行者與驗證者。agent-03 的 `fleet_peer_agent` 已由獨立路徑產生三規則 report；stable promotion
逐 canary target 要求完整 report 與 exact release version，缺版號或錯版都 fail closed。
`Store.CompleteJob` 的條件仍是「一列可信 executor 證據、零失敗」，因為 verifier 派工在工作單
終態後才交付；把獨立 gate 放進 completion 會形成死鎖。

AWX/AAP 接入時，runtime 用官方 REST API；inventory、template、credential 與 workflow
設定用官方 Ansible collection / configuration-as-code。`awx` CLI 是由同一 API
產生的 client，所以保留做 contract smoke，不拿它冒充獨立 observer。

## 5. 每新增一個 operator operation 的 Definition of Done

- stable JSON contract 與 domain service 共用同一套 validation；
- UI 有可發現入口、impact preview、權限與必要確認；在故障域尚未挑定前不加導覽入口，
  只由已存在的頁面（工作單證據頁）呈現既有事實；
- CLI 正常模式真的呼叫 HTTP API，另以明示選項保留 break-glass；
- success、domain rejection、replay、conflict 都能由 idempotency / digest / correlation 查回；
- audit 有 structured source kind、stable Tailscale user/node ID、exact authorized
  capability、auth method/decision，以及分開保存的 transport provenance；
- API、UI、CLI parity tests；
- **同一個業務操作在每個平面要求同一個 capability。** route manifest 目前只記「這條 route 要什麼權限」，不記「這條 route 是哪一個業務操作」，所以跨平面的權限一致性沒辦法整份機械檢查；每個工作流程要自己用一條掃 manifest 的規則釘住（例：`TestSettingWritesCostAdminOnEveryPlane`、`TestComplianceWritesCostAdminOnEveryPlane`）。抄程式碼寫成的 per-route 測試擋不住這件事——`5afb64b` 的 JSON 開成 operate、`729db66` 的 Web 開成 admin，兩邊的 per-route 測試都過；
- executor evidence 與另一 failure domain 的 verifier evidence 分開標 role/來源，不把兩個 client 當兩雙眼睛；
- unknown、資料來源壞掉與「真的為零」在 API 和畫面上是不同狀態。

`POST /machines/{id}/keyed-installer` is an Admin-only browser endpoint with the
locked security profile. It accepts `token` and the bundle key `arch` (`amd64` or
`arm64` for Linux, `darwin-amd64` or `darwin-arm64` for macOS) in a form body and
returns a non-cacheable bootstrap archive containing the Hub URL and a one-time
enrollment token beside the platform's installer, without redeeming it. Invalid, used, expired,
revoked, or mismatched tickets return the same generic 404 response.

### Local account security (operator Admin)

All six routes require a local session principal; Tailscale principals receive 404. POSTs use the operator cross-origin protection and an IP limiter. Responses are no-store.

| Method | Route | Behavior |
|---|---|---|
| GET | `/account/security` | MFA status and password-change form; starts required enrollment automatically. |
| POST | `/account/security/totp/begin` | Pending secret and escaped otpauth URI; refuses replacement of enabled MFA. |
| POST | `/account/security/totp/confirm` | Confirms code, enables MFA, shows ten recovery codes once. |
| POST | `/account/security/totp/disable` | Refused with HTTP 400 while MFA enforcement is on; otherwise requires current password plus valid second factor. |
| POST | `/account/security/password` | Requires current password; changes password and revokes other sessions. |
| POST | `/account/security/recovery-codes/regenerate` | Requires current password and unused authenticator code; replaces all ten codes and shows them once with `Cache-Control: no-store`. Recovery codes are not accepted; failures count toward lockout; audit excludes codes. Host alternative: `regenerate-recovery-codes --db PATH --username U` (stop Hub first). |

MFA enforcement defaults on in `local` / `both`; local sessions without MFA redirect from operator HTML routes to `/account/security`, and other operator routes return 403 `MFA_ENROLLMENT_REQUIRED`. Enrollment and logout remain accessible. Explicit `CLAWCTL_REQUIRE_MFA=0` / `false` / `off` opts out with startup and UI warnings; invalid values refuse startup. Tailscale principals are unaffected.

## Admin users

`GET /account/users` lists username, email, role, disabled state, MFA enrollment
and creation time. `POST /account/users/create`, `/disable`, `/enable`, `/email`,
and `/rename` require active local admin sessions and password/TOTP re-auth.
These six operator HTML routes use CSRF protection, bounded bodies, IP limiting,
no-store responses and the standard forced MFA boundary. Tailscale principals
receive 404. See [operator authentication](OPERATOR-AUTH.md#multiple-admin-accounts).

## Embedded script jobs (phase 1)

`GET /v1/operator/script-catalog` requires `view` and returns an object with an `items` array. `POST /v1/operator/script-runs/preview`
and `POST /v1/operator/script-runs` require `operate` for read scripts; write entries
require `admin`. Bodies contain `script_id`, bare 64-hex `script_sha256`,
closed `args`, `targets` (1–50 explicit machine IDs), `reason`, and optional
`timeout_seconds`. Apply also requires the matching `preview_digest` and
`Idempotency-Key`. Targets must report `script_v1`, Linux and enabled execution,
with no active job. All target validation, job creation, receipt and audit are atomic.
Phase 1 uses explicit IDs; selectors can be resolved with the existing machine list.

The baseline entry is `fleet-probe-v1`: uptime, three load averages, root disk use percent,
and failed systemd unit count (`null` when unavailable). It exposes no host identity.
The embedded catalog is shared at build time; agents independently verify exact bytes,
validate arguments, refuse root execution, and use JSON stdin, a private working directory,
minimal environment and process-group timeout. Each stream is capped at 64 KiB and
redacted; SHA-256 covers the full original stream before redaction. Job verification
evidence contains capped stdout/stderr plus a `script_v1_metadata` record with duration,
exit code, timeout, truncation flags and full-stream hashes. Audit contains identities,
argument/output digests and status, never raw output. Catalog scripts are trusted reviewed
code; phase 1 does not introduce an OS filesystem sandbox or arbitrary command input.

Script preview/apply, schedule upsert/set-enabled preview/apply, and schedule
run-now share a process-local token bucket: 30 requests/minute per
verified authenticated subject (burst 30), plus 300 requests/minute globally (burst 300).
Changing node, source address, forwarded headers, action, or idempotency key does not
reset a subject's allowance. Admission runs before decoding or auditing and includes
apply replays and rejected requests. Exhaustion returns HTTP 429 with the existing
JSON `RATE_LIMITED` error, `Cache-Control: no-store`, and `Retry-After: 2`; it does not
write an audit row. Buckets reset on Hub restart and are not shared across processes.
Each admitted preview/apply request records one bounded audit row: script/hash and args
digest, counts and digests of the full ordered target/job lists. Apply receipts retain
all job IDs; completion audit remains per job. Job fanout, receipt, and request audit
still commit atomically.

### Catalog schedules

`GET /v1/operator/schedules` returns `{"items":[...]}` (an empty list is
`{"items":[]}`); `GET /v1/operator/schedules/{id}` returns a schedule object.
Both require view.
`POST /v1/operator/schedules/{operation}/{phase}` uses operations `upsert` and
`set-enabled`, phases `preview` and `apply`. Apply requires `preview_digest`,
`Idempotency-Key`, and `expected_revision` (zero for creation). The request includes
`reason`; upsert includes `name`, `script_id`, `script_sha256`, `args`, explicit
`targets`, `cron`, and `enabled`. `catch_up` must be false.
Preview and apply return a `ScheduleResult` object with `schedule`,
`preview_digest`, `replayed`, and `upcoming_runs`: the next five run times in UTC,
computed in the schedule's `tz`, starting at `schedule.next_run_at`. A disabled
schedule returns `[]`. A replayed apply returns the runs recorded with the receipt.
`POST /v1/operator/schedule-jobs/{id}/cancel` requires admin (or an allowlisted
`operator-admin` service token), `Idempotency-Key`, and `{"reason":"..."}`. It
cancels one scheduled job only while it is `not_started` and has never been
claimed (no lease); the job becomes `rejected` with an audit row
(`schedule-job-cancel`). It returns `{"job_id","schedule_id","machine_id","state","replayed"}`;
an unknown job is `404 SCHEDULE_JOB_NOT_FOUND`, a claimed or finished job is
`412 PRECONDITION_FAILED`. Every scheduled job also has a claim deadline: one
cron interval of its schedule plus a two-minute grace after creation. The
scheduler rejects an unclaimed `not_started` job past that deadline on its next
tick, with a `schedule-job-cancel` audit row whose reason is
`claim_deadline_expired`, so it blocks at most the slot right after its own.
Manual cancel stays available for doing that sooner.
`POST /v1/operator/schedules/{id}/run-now` requires `Idempotency-Key`, accepts `{}`,
and returns `{"job_ids":[...],"replayed":false}` (an empty array when no jobs are enqueued). Replays return the saved job IDs,
`replayed:true`, and `Idempotency-Replayed: true`, without enqueueing. Manual
receipts are separate from cron slots. Missed cron runs record `skipped_late` or
`skipped_restart`; one receipt marks the first missed slot and its bounded audit
describes the discarded interval. Mutations require operate
for read catalog scripts and admin for write catalog scripts. Jobs expose
`schedule_name` for supervision grouping. Numeric five-field cron uses UTC,
including lists, ranges, and steps; consecutive occurrences must be at least
five minutes apart. Results and read responses use `Cache-Control: no-store`.

The Schedules Web surface adds seven HTML operator routes. `GET /tenant/schedules`
and `GET /tenant/schedules/{id}` require view. `GET /tenant/schedules/new`,
`GET /tenant/schedules/{id}/edit`, `POST /tenant/schedules/preview`,
`POST /tenant/schedules/apply`, and `POST /tenant/schedules/{id}/run-now` require
operate. Mutations share the catalog script permission checks above, including
admin for write catalog scripts, and the preview/apply and run-now contracts.

The catalog also exposes `bat-sweep-report-v1`: bounded connector-host arrays,
required connector tree digest, optional excerpts (default false), admin approval
(write-equivalent catalog mode), fixed mapping file, agent user, Python 3, 600-second
maximum/default timeout and 64 KiB output. Existing script/schedule preview and
apply APIs are reused; see [BAT pilot](runbooks/BAT-SWEEP-PILOT.md).

The human View page `GET /checks`, linked from Reports and machine detail,
shows at most 25 machines per cursor page and the latest attempt for each of
these three report scripts. Machine detail uses the same allowlisted projection.
Badges distinguish no issues found, attention, urgent attention, failure, and no
result. The report status is independent of the script process exit status.
Only reviewed numeric/boolean metrics, validated BAT versions, fixed summaries
and sentences mapped from typed reasons enter HTML; raw output, findings data,
peer identities and account identifiers are excluded. Missing measurements stay
unknown. Times are normalized UTC. Old network reports lack `online_peer_count`,
`listen_baseline_available`, and `listen_ports_changed`; these remain unknown
rather than being inferred. New report bytes and example hashes include these
additive metrics.

具備 Operate 權限的操作員可在「檢查」選擇尚未退役且允許執行工作的裝置。
未指定 `target` 時，預設選取第一台可用裝置。`GET /checks?target=<id>` 會選取連結指定的裝置。
若該裝置無法執行檢查，頁面會顯示提示，操作員須自行選擇裝置才能預覽。
若沒有可用的裝置，頁面會隱藏排程設定表單。

具備 Operate 權限的操作員送出 `POST /checks/schedules/preview` 時，系統會再次確認所選的 `target`。
若裝置無法執行檢查，系統會回傳 HTTP 400，提供返回「檢查」的連結，並在稽核紀錄中記下一次表單拒絕。
若裝置可用，系統會透過現有的排程新增或更新流程預覽五個範例。
預覽會在儲存按鈕上方顯示目標裝置名稱和識別碼的前八個字元。
每個請求在計算預覽摘要前，會以頁面語言填入「檢查名稱，以停用狀態儲存」作為原因。
It shares schedule admission, authorization and audit behavior. Each confirmation
posts to the existing `/tenant/schedules/apply`, preserving revision, digest,
idempotency, MFA and CSRF checks. Every helper body has `enabled:false`,
`catch_up:false`, and UTC; no helper request enables a schedule. Confirmation is
per schedule, so partial setup is possible and existing names are never overwritten.
Example profiles and expected peers must be edited in Schedules before enabling.
Both new HTML routes are service-token ineligible and responses are no-store.

Three read-only entries support the OpenClaw retirement Phase 0 comparison.
All run as a non-root agent user on Linux, use isolated system Python 3 with
JSON stdin, have closed argument schemas and at most 64 KiB of redacted output.
They emit one JSON line with `schema_version:1`, `status` (`ok`, `warn`, `urgent`,
or `error`), `summary`, `metrics`, and typed `findings[].reason`. Missing CLIs,
configuration, malformed responses, and CLI timeouts produce structured errors
with process exit 0; consumers must inspect `status` rather than treating a
successful script process as a healthy observation. No raw CLI diagnostics,
tokens, OCIDs, account emails, remote writes, downloads, or installs appear in
their evidence. The existing runner still enforces the overall timeout and
hashes the original streams. Agents and Hub preserve the validated network
`metrics.listen_digest` through redaction so it can be reused as a baseline.

| Entry | Arguments and behavior | Timeout (default / maximum) |
| --- | --- | --- |
| `oci-cost-report-v1` | Required `profile` matching `^[a-z0-9-]{1,32}$`; optional numeric `warn_usd` (0) and `urgent_usd` (5), each 0–1,000,000 with urgent ≥ warn. MONTHLY COST query from the first of this month at 00:00 UTC through tomorrow at 00:00 UTC. Decimal USD amounts sum before strict `>` threshold comparisons. Metrics: `mtd_usd`, `currency`, `running_instances`, `period_start`, `period_end`. | 300 / 600 seconds |
| `network-watch-v1` | Optional `expected_peers` (≤32 hostnames), `resolve` (≤8 names; defaults `github.com`, `cloudflare.com`), `baseline_listen_digest` (64 lowercase hex), `baseline_listen_ports` (≤256 decimal port strings, 1–65535), and `mode` (`watch`, default, or `daily`). Checks Tailscale state/health, peer count, offline/missing expected peers, active DERP-only peers, default routes, DNS, system `cloudflared.service` active state, and external TCP listening ports. | 180 / 300 seconds |
| `bat-release-check-v1` | Empty args. Reads the updater's user systemd unit `BAT_INSTALL_DIR`, then its `VERSION` file or versioned symlink target, matching `bat-server-auto-update`. Uses anonymous HTTPS to the fixed public GitHub `tony1223/better-agent-terminal/releases/latest` endpoint. Numeric version comparison rejects drafts/prereleases. Metrics: `installed_version`, `latest_stable`, `newer_available`, `published_at`. HTTP 403/429 returns warn with `github_rate_limited_or_forbidden` and null release fields. | 60 / 120 seconds |

OCI lookup first uses the runner's fixed `/usr/bin:/bin` PATH, then the reviewed
`$HOME/.local/bin/oci` fallback (the observed pilot installation); jobs cannot
supply executable paths. The script inspects only section headers in
`~/.oci/config`. OCI CLI alone handles authentication and key access. A read-only
IAM availability-domain query obtains the selected profile's root compartment
internally, without exposing it. Instance count includes root and up to 32
accessible active child compartments **in the profile's configured region**;
it is not a cross-region inventory. Queries paginate, and limits or failures
produce an error rather than silently reporting a partial count/cost. Reasons
include `oci_cli_missing`, `profile_missing`, `oci_auth_failed`, and
`oci_permission_denied`. Profile failures must be triaged from typed reasons;
never paste OCI stderr or inspect key files. Successful empty OCI list responses
can have no stdout; these mean zero child compartments or zero running instances.

Network output contains counts and typed findings, never peer identities,
addresses, DNS answers, systemd diagnostics, or listener process details.
`listen_digest` is SHA-256 of numerically sorted unique external TCP ports,
each followed by LF (empty set hashes empty bytes). IPv4/IPv6 duplicates collapse;
loopback listeners are excluded. A changed digest raises `listen_ports_changed`.
Optional `baseline_listen_ports` must hash to the supplied digest; then metrics
include `added_ports` and `removed_ports` as integer arrays. A digest alone
cannot reveal a diff: `listen_diff_unavailable` reports that limitation.
No baseline state is written. Compare full Tailscale DNS names or hostnames via
`expected_peers`; only online, active peers with a relay and no direct/peer-relay
address count as DERP-only, avoiding false alarms for idle peers.

The reviewed OpenClaw entrypoints `run_network_watch_cron.py` and
`run_security_study_daily.py` also invoke credentialed router/Deco, WAN speed/event,
Cloudflare analytics, and historical correlation collectors. Those broader
checks need separately reviewed inputs before retirement; the new script
never imports or executes workspace code or reads those secret files.
`metrics.coverage_gaps` lists these four categories, and `mode:"daily"` always
raises `security_coverage_incomplete`. This is an explicit comparison gate;
these entries alone do not establish full OpenClaw anomaly parity.

[Disabled schedule examples](runbooks/retirement-phase0-schedules.example.json)
provide five independent upsert request bodies in one JSON array. Each ships
with `enabled:false`, `catch_up:false`, and a placeholder pilot target.
Replace the target, sample OCI profiles, and expected peer list before previewing;
submit each body
through the existing schedule upsert preview/apply contract. No live schedules
are created by the examples or tests. UTC cron values are `15 9 * * *` and
`20 9 * * *` for sample-oci-a/sample-oci-b, `17 */6 * * *` for network watch,
`45 3 * * *` for the daily security variant, and `0 10 * * *` for BAT.
UTC remains fixed across daylight-saving changes. BAT can later use up to
50 explicit machine targets under the existing API limit.

Before retiring any OpenClaw job, compare seven days of manually authorized
parallel observations: each OCI amount must differ by less than $0.01, BAT
stable/update decisions must agree, and every watcher anomaly must be covered.
Resolve profile errors and the network coverage gaps first. Enabling schedules
and performing this seven-day acceptance are separate operator actions.

## Read-only supervision

`GET /v1/operator/jobs-summary`, `GET /v1/operator/approvals-summary`, and
`GET /v1/operator/hub-status` require only `view`, return no-store JSON
(`schema_version=1`), and never enqueue work or write audit/approval records.

**Example usage for `GET /v1/operator/hub-status`:**
```bash
# Retrieve basic hub health, uptime, and version facts
curl -X GET "https://hub.example.com/v1/operator/hub-status" \
     -H "Authorization: Bearer <operator_token>"
```
The matching MCP tools are `jobs_summary`, `approvals_summary`, and `hub_status`.

A process-owned supervision service caches successful redacted DTOs for 30s;
`cached_at` is the computation completion timestamp, retained on cache hits so
clients can determine age. Keys use normalized filters; machine-scoped job
requests normalize `per_machine=true`. The bounded cache holds at most 32
entries and coalesces identical concurrent misses. All three routes share a
maximum of two computations; misses wait at most 100ms, then return HTTP 429
`SUPERVISION_BUSY`. Every admitted read, including cache hits, uses a shared
per-authenticated-subject token bucket (burst 10, refill 30/minute); exhausted
budgets return 429 `SUPERVISION_RATE_LIMITED`. Both responses include
`Retry-After: 2`. Identity comes only from the verified context principal's
stable subject, never forwarded headers, source IP, node, or session ID.
Limiter state is capped at 1,024 subjects; at capacity, new subjects are denied
until idle budgets can be reclaimed. Errors and canceled reads are not cached.

Jobs accept `kind`, `machine_id`, `window=24h|7d` (omit for both), and
`per_machine=true|false`. Groups use executor `spec.kind` (resource kind if
absent), plus `spec.script_id` when present; a machine filter also splits by
machine. This branch has no persisted scheduler: cadence and `missed_daily`
are null with a reason. Counts use the creation-time cohort, with inclusive
window starts and no future-created jobs. `lease_expired` maps to `timed_out`;
nonterminal states map to `pending`; manual intervention and unknown states
remain explicit. Duration is creation-to-terminal seconds, including queue wait,
using nearest-rank p50/p95. Last success is the newest successful terminal time
in the scanned cohort, including successes older than seven days.

Hub flags compare unsuccessful terminal runs (failed/rejected/timed-out/manual
intervention) to all terminal runs in 24h, strictly above 10%; latency compares
24h p95 to twice the inclusive seven-day p95. No samples/baseline means null.
The daily missed threshold is strictly above 26h when cadence becomes known.
Reads cap history at 10,000 rows and groups at 200, using existing creation-time
indexes before parsing bounded specs. `truncated` means counts are partial,
last-success evidence may be incomplete, and job threshold flags are null.
The kind filter applies within the bounded cohort (machine filtering precedes
the cap); it cannot claim a complete history for sparse kinds when truncated.

Approvals accept only `window=24h|7d`. A successful canonical preview-gated
audit mutation with a nonempty idempotency key and request digest counts as
`applied`; replay/transport markers, uncorrelated legacy rows, and session or
assigned-user operations are excluded. This observes the existing preview/apply
confirmation contract, not a separately persisted human approval. Successful
previews are pure reads and have no persisted creation event or pending record.
Consequently created/expired/abandoned counts, preview-to-apply percentiles,
oldest pending age and the >4h flag are null with an explicit reason. Failed
applies are not classified as human denials. The newest 10,000 audit rows in the
seven-day window bound the read; `truncated` marks partial applied counts.

Status includes process version/uptime, local DB/WAL byte sizes, the latest
completed persisted restore-drill result/time, and the latest backup evidence
referenced by a restore-drill operation (not a claim that newer backups do not
exist). It omits backup filenames, paths, raw errors, credentials and tokens.
Litestream sync telemetry is not recorded locally: its timestamp is null with
a reason. Active means non-retired registry machines; reporting means a Hub
check-in received within ten minutes; stale includes machines never reporting.
Read times describe evaluation, not a cross-table atomic snapshot.

### Scoped service principals

`GET /account/service-tokens` lists metadata; POST `/account/service-tokens/create` and `/revoke` require a human admin session, enrolled MFA, current password and authenticator code. Creation shows the plaintext once; listing never includes a secret or hash. Only SHA-256 is stored. Expiry is required and limited to 90 days.

Bearer `cst_` tokens authorize only `/v1/operator/*` JSON routes using the route capability map, required nonempty exact method/route-pattern allowlist, and optional source CIDRs against the configured client-IP resolver. Scopes are `view`, `operate`, and `operator-admin`. Explicitly eligible read-only view routes and the two read-script routes below accept service tokens. `operator-admin` additionally permits the routine administration routes below; other preview/apply and admin routes deny. Revocation is checked on every request. Audit principal is `service:<name>`. Browser CSRF and human session paths retain their existing checks.


The `hermes-default` preset includes jobs, approvals and Hub status reads,
read-only script runs, machine list, machine lifecycle, channel, assigned user,
actions and data reads, enrollment report and limit, profile report, and schedule
list and detail reads. Schedule changes still require `operator-admin`.
On startup, non-revoked tokens with exactly the previous Hermes route set
are upgraded once, regardless of route order, with an audit entry. Custom
allowlists, secrets, scopes and expiry dates are preserved. Machine detail
remains human-only because it includes evidence text that is not secret-redacted.
Enrollment-token reveal, machine evidence and timeline routes remain human-only.


### Service tokens and ad hoc catalog scripts

Hermes service tokens with `operate` scope may allowlist the read-script routes
`POST /v1/operator/script-runs/preview` (`script_run_preview`) and
`POST /v1/operator/script-runs` (`script_run_apply`). The manifest uses
`serviceEligibleReadScriptsOnly`; view-scope tokens cannot include these routes.
Both handler and store re-check the current embedded catalog on every preview
and apply, before digest validation or idempotency replay. The script must exist
with mode `read`. Unknown scripts and every other mode return 403
`SERVICE_TOKEN_READ_SCRIPTS_ONLY` with a denial audit row. Write scripts,
including the admin-approved write-equivalent `bat-sweep-report-v1`, remain
human admin only. A human write preview cannot authorize a token apply, and a
token preview cannot authorize an apply after the script becomes write-class.
The catalog includes read-class `fleet-probe-v1` and write-class
`bat-sweep-report-v1`.

Script request rate limits still apply to service tokens, shared across preview
and apply by stable `service:<name>` subject. Success and denial audits retain
that service identity. Existing bounded rate-limit denial auditing still applies.

Schedule list/get accepts explicitly allowlisted `view`, `operate`, and
`operator-admin` tokens. Schedule upsert and set-enabled preview/apply
(`POST /v1/operator/schedules/{operation}/{phase}`), and run-now
(`POST /v1/operator/schedules/{id}/run-now`), and scheduled-job cancel
(`POST /v1/operator/schedule-jobs/{id}/cancel`) accept explicitly allowlisted
`operator-admin` tokens. `view` and `operate` tokens cannot manage schedules.
Catalog approval, revision, preview digest, idempotency and rate-limit checks
still apply to delegated actions.
A valid token (scope, expiry, revocation and source CIDR all pass) calling an
eligible route that is not in its allowlist gets 403 `ROUTE_NOT_ALLOWLISTED`
and does not consume the failed-attempt rate-limit budget. Unknown, revoked or
expired tokens and source-CIDR mismatches keep the generic 401 `UNAUTHENTICATED`.
GET self remains service-token-only. POST rotate is retained as a compatibility route but all service-token scopes are forbidden from using it.

### Service token self and rotation

| Method | Route | Authentication | Response |
| --- | --- | --- | --- |
| GET | `/v1/operator/service-tokens/self` | Current service token only, CIDRs enforced | `id/name/scope/expires_at/max_expiry/allowlist` (null max means unlimited) |
| POST | `/v1/operator/service-tokens/rotate` | Forbidden for all service scopes | 403 `SERVICE_TOKEN_ACTION_FORBIDDEN` |

GET self needs no allowlist entry. POST rotate is a compatibility route and
returns 403 `SERVICE_TOKEN_ACTION_FORBIDDEN` for every service-token scope.
Humans create replacement credentials through the MFA-protected account page.

`operator-admin` adds explicitly allowlisted enrollment-ticket create
preview/apply, schedule list/get/upsert/set-enabled/run-now, profile assignment
preview/apply, and deployment create/continue/retry preview/apply. It includes
eligible view/read-script access. Lower scopes receive 403
`SERVICE_TOKEN_SCOPE_REQUIRED` for these admin routes. All scopes are forbidden
from deleting machines/tenants, changing MFA/authentication, managing users, and
minting/rotating service tokens (`SERVICE_TOKEN_ACTION_FORBIDDEN`). Unclassified
routes remain human-only. Preview, revision, approval and idempotency checks still apply.

Local human admin sessions use the default 12-hour routine MFA window
(`CLAWCTL_ADMIN_MFA_WINDOW`); dangerous actions use five minutes or the account
handler's stronger per-action checks. JSON actions outside the window return
403 `MFA_STEP_UP_REQUIRED`. See [Operator auth](OPERATOR-AUTH.md) for the dangerous
action list and shared 500-character Unicode audit reason rules. Fleet-specific
configuration belongs in the Private overlay.


## Phase 2 disk foundation (P2-01)

`ops_policies` stores immutable canonical disk policy revisions and SHA-256
identities. `GET /v1/operator/disk-ops/policies` returns up to 500 revision rows;
`GET /v1/operator/disk-ops/policies/{id}` returns the latest revision. Both
require human view and remain token-ineligible because policies include additive
protect paths. Built-in credentials/backups, generated images, active models,
user data and all repository roots are always protected.

Human admin `POST /v1/operator/disk-ops/policies/preview` accepts `id`, typed
`body`, `expected_revision` (0 for create), and `reason`. It returns normalized
policy, preview digest, revision, 30-minute `expires_at`, and warnings.
`POST /v1/operator/disk-ops/policies` requires the same request plus the preview's
`preview_digest`, `expires_at`, and `Idempotency-Key`. Fresh/replay responses
are 201/200. Authorization precedes replay. Revision replacement, revocation of
pending/approved ledger entries and rejection of queued consumed jobs, receipt
and audit commit atomically. Audit stores
digests, never policy paths. 磁碟變更預設關閉。交接、套用政策、寫入核准決定及提交清理工作會收到
HTTP 412（`DISK_WRITES_DISABLED`，detail 為 `Disk changes are off on this Hub.`）；`--disk-ops-v2-writes` 會開啟磁碟變更。
仍可預覽政策與核准決定，也可復原交接。

MCP tools: `disk_policy_list`, `disk_policy_get`, `disk_policy_upsert_preview`,
`disk_policy_upsert_apply`; they share the operator service and strict HTTP client.
`GET /v1/operator/disk-ops/approvals` is the minimal view read (up to 500 rows),
with no paths/secrets; exact view-token allowlists may admit it. `approvals_summary`
adds `disk_ops` counts by state and oldest pending age across the complete ledger.
Expired pending/approved entries are projected as expired without authorizing work.

Approvals bind human actor, machine, operation, immutable policy revision/digest,
item/manifest digest and a 30-minute deadline. Trusted store entry points require
verified human admin authority; service tokens and optional agents cannot approve. A private
transaction helper consumes once together with job creation, receipt and audit;
retries return the same job receipt after authorization. Approval decisions have human-admin preview/apply pages and JSON routes.
Disk execution adapters are delivered separately. Future adapters must validate fresh
filesystem facts and dispatch admission; generic script routes grant no new writes.

Policy v1 defaults: user tmp 10 days, /var/tmp 14 days, Docker dangling/build cache
168 hours, journald 500 MiB, cargo 30 days, uv lock-aware native prune, npm verify
only, native holder-aware cache GC; thresholds warn 85%, critical 93%, deep report
strictly >80%; fixed quarantine TTL 7 days; scan maxima 500 items/200,000 entries/600s.
Unknown fields and unsafe bounds are rejected. Protection overrides approval.
Linux non-root agents advertise `disk_ops_v2` foundation support at check-in;
Hub reads only the exact latest receipt, never infers support from `script_v1`.
This capability alone does not provide a root helper or executable disk adapter.

Execution enablement requires reviewed adapters and a deployment-configured
canary. Deep operations must respect deployment-configured freeze windows;
planners and dispatch grants belong to later disk milestones.
Existing cleaner bytes, timers and fleet-disk-clean/v1 summaries are unchanged.


### Human-first disk administration

The Hub UI is complete without MCP, AI agents or chat notifications. Tenant
navigation includes **Disk policies** and **Approvals**. Human admin
`GET /tenant/disk-policies` and `GET /tenant/disk-policies/{id}` show immutable
revision history, canonical JSON/digest, safe-default creation and typed editing.
`?revision=N` selects a historical revision for inspection. Historical revisions
are read-only; changes start from the latest revision.

`POST /tenant/disk-policies/preview` displays a before/after diff and expiring
binding. `POST /tenant/disk-policies/apply` uses the same `DiskPolicyUpsert`
service as JSON/MCP. Local-account applies require the current password and an
enrolled authenticator code (unless MFA enforcement is explicitly disabled in
configuration). Tailscale applies reauthorize the human admin at the request
boundary and require typed ID confirmation; Tailscale provides no fresh MFA.
Credentials are never included in preview fields, receipts, audit details or errors.

Human view `GET /tenant/approvals` filters by `state`, `machine_id`, and `operation`
with pending/approved/rejected/expired/consumed states. Only admins see decision
buttons. `POST /tenant/approvals/preview` binds approve/reject to the current
pending record, original deadline, policy revision/digest, item digest, actor and
reason. `POST /tenant/approvals/apply` requires that binding, typed approval ID,
reauthentication and idempotency. A decision creates no execution job.
The canonical `DiskOpsApprovalDecision` service also backs human-admin JSON
`POST /v1/operator/disk-ops/approvals/{id}/decision/preview` and
`POST /v1/operator/disk-ops/approvals/{id}/decision`, plus optional MCP tools
`disk_approval_decision_preview` and `disk_approval_decision_apply`.
`disk_approval_list` and the JSON ledger read support the same filters.
All new mutations remain service-token-ineligible; disk writes default off.

Server-rendered forms use the existing operator CrossOriginProtection, pinned
Host and locked CSP. No new inline scripts are introduced. Public defaults are
generic; canaries, freeze windows and integration destinations come from deployment
configuration. Fixture screenshots and HTML are generated with
`ops/screenshots/phase2-disk.sh` into `docs/screenshots/phase2/p2-01/`.


Disk JSON policy and approval-decision applies accept boundary-verified human
Tailscale admins or local admins with a current session MFA proof. Authorization
precedes idempotency lookup, including retries. Expired sessions use the Hub UI
step-up flow. Previews remain available to authorized human admins.

A policy preview explicitly lists `removed_protect_paths`. Removing configured
protections requires the exact `acknowledge_removed_paths` array on apply, included
in the preview digest and checked against the current revision inside the write
transaction. The UI requires a separate **Remove protection** checkbox for each
path. Built-in protections remain unconditional. Success audits record only the
removed-path count and SHA-256 digest of the sorted removal set, never the paths.

MCP policy list/get and upsert receipts expose protected-path counts and per-path
SHA-256 digests instead of path strings, including previous policy bodies and
removed protections. Full policy bodies remain on the human UI/API. Approval
decision reasons are limited to 500 bytes, stripped of control characters before
digest binding, stored in `ops_approvals.decision_reason`, and included in the
success audit. Upgrades add this column without replacing existing ledger rows.

## Safe disk operations (P2-02)

The machine **Disk** page (`/machines/{id}/disk`) provides usage bars, policy
warning/critical thresholds (defaults 85/93), last safe-tier summary and skips,
an observation Preview, reviewed safe cleanup, and daily schedule creation/edit,
enable/disable, run-now review and recent job history. Forms use the existing
cross-origin/CSRF boundary and server-rendered templates without scripts. Apply
reauthenticates local human admins. Agents and notifiers are optional.

`disk-safe-preview-v2` (read) and `disk-safe-clean-v2` (write) have closed args:
`scope:user|root`, `policy_id`, `policy_digest`. The current canonical policy is
resolved inside the job transaction and pinned in the spec. The agent validates
that same closed contract and digest before executing its fixed adapter; arbitrary
configuration, commands, environment and executable paths are never job arguments.
Generic script preview/apply and schedule services supply digest binding,
idempotency and audit. Cleanup enqueue and claim require both the default-off
`disk_ops_v2_writes` flag and the exact latest `disk_ops_v2` capability. Disabled
flags, absent capabilities and revoked policy digests refuse execution. Scheduled
skips retain their reason in audit; manual admission returns the rejection.

Preview performs stat/no-atime observation only: no GC commands, locks, logs or
summary files. Directory traversal requires `O_NOATIME`; unavailable observation
or incomplete `/proc` descriptor visibility is a skip. Temporary-file cleanup is
owner-only, age-bound and descriptor-relative, with fresh inode/link/owner,
repository and holder checks immediately before unlink. Symlinks and non-regular
files are retained. User temp covers `/tmp`, `~/.cache/tmp`, `~/.local/tmp`; inaccessible
system temp is skipped rather than changing atime. All repository roots, credentials,
generated images, active models, lock files and additive protect paths override GC.

uv uses native prune, holder counts and a 60-second timeout (timeout is skipped,
never forced). npm uses native verify only with its locally fixed cache. Cargo is
explicitly unsupported until a tested native age-aware GC adapter exists. Docker
requires a verified local context/storage root and protection/holder visibility;
its only prune commands are `docker image prune -f --filter until=168h` and
`docker builder prune -f --filter until=168h`. Stronger Docker age policies are
skipped until a reviewed adapter supports them. Volumes, containers and system
prune are never permitted. Root scope returns category skips with the typed reason
`root_helper_missing`; this PR installs no helper, executes no journald vacuum,
and leaves root timers local-owned. The fixed future journald operation is vacuum
to 500 MiB only, without a restart.

Write runs share the existing user timer's scope lock. `last.json` retains only
`fleet-disk-clean/v1` fields; job output is `{summary, operation}` with separate
policy/ownership/protection/mount metadata. Cache estimates are upper bounds,
not promised GC savings. Reported freed bytes use observed file/cache shrinkage.

`GET /v1/operator/disk-ops/status/{machine_id}` and MCP `disk_ops_status` return
bounded mount usage, current policy thresholds, last safe-tier evidence, observation
preview, skips and ownership. Additional mounts come from adapter observations;
per-mount measurement times distinguish their age from the latest root check-in.
The read is human-view and service-token ineligible because mount paths are included.
MCP status uses mount/protection digests, fixed categories and note digests; private paths remain on the human API/UI. JSON script and schedule applies require boundary authorization before replay; local admins use the session MFA window and step up through the UI when it expires. Explicitly allowlisted operator-admin tokens may manage schedules.
Delegated cleanup approvals remain forbidden; operator-admin eligibility is limited to the routine routes listed above.

Daily templates use UTC, `catch_up=false`, one machine per schedule and explicit
operator hour/minute offsets; public defaults contain no fleet names or dates.
Root templates cannot be enabled without reviewed helper readiness (unavailable
in this PR). Safe-tier schedules are unaffected by deployment freeze windows;
canary selection and fleet enablement remain human deployment choices.

Safety fixtures: `bash ops/test-disk-safe-v2.sh`. UI fixture export/render:
`bash ops/screenshots/phase2-safe-disk.sh`; output is under
`docs/screenshots/phase2/p2-02/`. If the sandbox prevents headless Chromium, the
same script retains fixture HTML for rendering outside the sandbox.

Safe-tier observations and unlinks stop before exceeding the policy `max_items`
budget; incomplete results retain bounded counts and freed-byte evidence. Descriptor
protection uses device/inode identity, including held-directory descendants, and is
rechecked immediately before unlink. uv/npm inherit an anchored, no-follow cache
directory descriptor; cache replacement causes a deferred result. Disk-v2 job
evidence is human-only even for read scripts because output and pinned policy specs
contain private paths. MCP status remains a path-safe digest/category projection.
Docker keeps only the two fixed §4.1 age-filtered commands, including confirmation `-f`.

### Deep disk report surface (P2-03)

| Method | Route | Authority / behavior |
|---|---|---|
| POST | `/v1/disk-reports/{job_id}/chunks` | Machine bearer, active assigned deep job; 64 KiB payload, ordered sequence/digest retries, 2 MiB total |
| POST | `/v1/disk-reports/{job_id}/complete` | Machine bearer; canonical digest and <=500 item count |
| GET | `/v1/operator/disk-ops/reports` | View; optional machine_id, latest 100 finalized report summaries |
| GET | `/v1/operator/disk-ops/reports/{id}` | View; cursor and limit 1..100, sanitized display paths; exact-allowlisted view tokens eligible |
| GET | `/disk-reports/{id}` | Human viewer; full private path only for admin; category/confidence filters and human-admin action controls |

Manual deep scans use existing script preview/apply routes, human admin only,
with pinned policy/hash/mode, preview digest, idempotency and audit. No new
service-token writes. `disk_report_get` calls the same canonical read service.

Deep-report chunk and completion uploads share process-local admission: at most
2 concurrent requests per authenticated machine and 16 globally, with a 64-request
per-minute machine token bucket (burst 64). Throttling returns HTTP 429 with
`Retry-After`; neither client IP nor job ID resets the machine allowance. The
limiter retains at most 4096 machine buckets, evicting only idle fully refilled
entries. Job ownership, running state, lease and pinned read-script identity are
checked through the query-only pool before acquiring the SQLite writer, then
rechecked inside the writer transaction. Item IDs allow only ASCII letters,
digits, underscores and hyphens (1–128 bytes); `last_used` is empty or canonical
RFC3339Nano, and evidence sources are a fixed allowlist (atime, all-container
references, process start ticks, unknown or empty). Displayed free text uses the
shared bounded-text scrubber; raw private paths remain identity bindings.

### P2-04 human quarantine contract

Exact manifests and consumed human approvals bind pinned quarantine/delete/restore
jobs. Human mutations require admin and current session MFA or LocalAPI authorization; they are not token eligible.
MCP uses redacted projections; delegation remains deferred. Daily expiry
(`10 6 * * *` UTC) selects only due items from consumed original quarantine approvals
under the current policy. The assigned machine alone uploads private action receipts
and fetches signed grants. See [disk maintenance](MAINTENANCE-DISK-CLEAN.md#p2-04-human-decisions-quarantine-and-restore)
for routes, human UI, recovery, readiness and metrics.
## Timer handoff and disk alerts (P2-05)

Adds ten operator operations (six JSON, four HTML). The combined manifest totals
354 including public accounts, 348 excluding them; 319 operator (156 JSON,
163 HTML/plain), exact grants view=126 / operate=34 / admin=159.

| Method | Route | Admission |
| --- | --- | --- |
| GET | `/v1/operator/disk-ops/alerts` | View, exact-allowlisted view token eligible; redacted episodes |
| GET | `/v1/operator/disk-ops/ownership/{machine_id}/{scope}` | Human view; typed timer facts and fixed commands |
| POST | `/v1/operator/disk-ops/ownership/preview` | Human admin; handoff or rollback preconditions |
| POST | `/v1/operator/disk-ops/ownership` | Human admin, current session MFA or LocalAPI authorization, digest, expiry, revision, idempotency |
| POST | `/v1/operator/disk-ops/alerts/ack/preview` | Human admin; reason-bound review |
| POST | `/v1/operator/disk-ops/alerts/ack` | Human admin, current session MFA or LocalAPI authorization, digest, expiry, idempotency |
| GET | `/tenant/disk-alerts` | Human view; open/cleared history |
| POST | `/tenant/disk-alerts/ack/preview` | Human admin review |
| POST | `/tenant/disk-alerts/ack` | Human admin, session MFA or LocalAPI authorization |
| POST | `/machines/{id}/disk/ownership` | Human admin review/apply, session MFA or LocalAPI authorization |

MCP reads `disk_alerts_list` and `disk_ownership_get` use the same operator reads.
Mutations are token-ineligible. Local-account JSON applies require current session MFA; use the UI to step up when it expires.
Acknowledgement records a reason and never clears an alert. An acknowledged
critical alert is not sent again every six hours and is not counted in the banner;
its recovery is still sent. All browser mutations
retain the shared Host/CrossOriginProtection/locked CSP boundary.

## Secret reference status (Phase 1)

`GET /secrets` (HTML) and `GET /v1/operator/secrets` (JSON) require human
operator `admin`. Both are read-only, disable caching, and return only configured
name/reference/status metadata. See [SECRETS.md](SECRETS.md).

## Public build information

`GET /version` requires no authentication and returns only JSON build provenance:
`{"version":"dev","commit":"unknown","build_time":"unknown"}`.
No configuration or secrets are included. Unstamped local builds use these defaults.
Make builds stamp the Git commit and UTC build time. Docker builds accept
`CLAWCTL_VERSION`, `CLAWCTL_COMMIT`, and `CLAWCTL_BUILD_TIME`; the Fly wrapper
passes all three. The web footer also shows version and commit.

### Human service-token route editing

`POST /account/service-tokens/routes` is an admin-only web form action, not a
bearer API. Fields: token `id`, repeated manifest `routes`, current `password`,
and fresh TOTP `code`. It uses the same CSRF/origin protection as other sensitive
account actions. See [Operator authentication](OPERATOR-AUTH.md#editing-service-token-routes)
for immediate grant semantics, rotation boundaries and audit diffs.

## Fly self-deployment safety (ops only)

`ops/fly/deploy.sh` verifies fresh snapshots of all `clawctl_data` volumes before deployment and retries transient builder failures before fallback. This host operation adds no Hub web, API, MCP, or store contract. Human operators use the script; see [Fly deployment](DEPLOY-FLY.md) for the explicit snapshot bypass and recovery limits.

Fly post-deploy verification retries `/healthz`, `/version` (exact built commit), and `/setup` with configurable attempts/timeouts and capped backoff. Exit 2 distinguishes a completed deployment with failed verification. This changes only the existing ops workflow; no Hub UI/API/store contract changes. See [verification retries](DEPLOY-FLY.md#post-deploy-verification-retries).

## Disk growth evidence

`GET /v1/operator/disk-ops/status/{machine_id}` includes a `growth` array,
ordered by descending GB/hour (first entry is the top growing mount). Each entry
contains `mount`, `gb_per_hour`, `window_minutes`, `coverage_minutes`, `samples`,
`known`, `sustained`, `measured_at`, and optional `time_to_full_hours`.
Unknown or stale evidence must not be interpreted as healthy. GB is decimal
(1,000,000,000 bytes); time-to-full assumes the measured positive rate continues.
The existing `disk_ops_status` MCP tool exposes the same numeric evidence with
`mount_digest` replacing mount paths, preserving its human-view authorization.

Human UI: `/tenant/disk-policies` configures optional `growth` policy fields
`gb_per_hour` (1–1,000,000) and `window_minutes` (10–1440), using existing
preview/apply and reauthentication. `/tenant/disk-alerts`, machine detail, and
`/machines/{id}/disk` display growth evidence and existing acknowledgement links.
The existing policy APIs accept the same optional object. Omission preserves old
canonical policy digests and inherits Hub defaults.

## 待處理事項

`/attention?machine=…` 可指定完整的裝置識別碼或顯示名稱。同名裝置會包含所有符合的註冊記錄，包括已退役的裝置。篩選條件無效時回傳 400，找不到裝置時回傳 404。其他佇列的數量涵蓋所有裝置。同一頁若有同名裝置，佇列、預覽和收據會在名稱後加上裝置識別碼的前八個字元。

儀表板及裝置清單會為有待處理項目的裝置提供 `/attention?machine=<id>` 連結。若沒有使用中的裝置，「待處理事項」會提供 `/machines/enrollment` 註冊連結。只有執行操作的人員可以查看 `/attention?receipt=…` 收據。若決定或期限已變更，每個變更項目都會顯示原操作時間、目前狀態及通往該裝置佇列 `#needs`、`#quiet` 或 `#resolved` 區段的連結。

儀表板、「檢查」（含「目標裝置」選單）和註冊報告中，同一頁有多筆同名註冊記錄時，名稱後會顯示各自裝置 ID 的前八個字元，即使記錄分屬不同區段也一樣。裝置清單中的問題與工具版本欄名、軟體清查和 `clawctl-hub report software` 的文字輸出也會以相同方式區分同名裝置，例如 `Fir · abcd1234`。

`GET /v1/operator/findings` 與 `clawctl-hub findings list --json` 列出尚未排除的問題和過去 14 天內已排除的項目。未結案的項目會列出最新證據、已知的清除時間、最近一次同步和操作人員目前可用的裝置操作。已排除的項目沒有後續操作。`counts` 統計符合 `machine` 和 `code` 篩選條件的所有項目，不受 `status` 或分頁影響。`fleet_counts` 統計所有裝置。未指定裝置或問題代碼時，兩者相同。

兩者的 `confirming` 都會統計仍存在、尚未開立項目、沒有生效中決定且正在等待五分鐘確認的問題。重新啟動後仍待裝置回報的計時不列入計數。數量大於零時，`confirming_at` 是最早觀察到這些問題的時間加五分鐘（UTC）。數量為零時省略此欄位。Hub 在該時間起的 30 秒內檢查，若問題仍存在，就會列入「需要處理」。儀表板、「待處理事項」和 CLI 純文字清單頁尾會顯示這段時間的起訖時刻，以 UTC 顯示至秒。

`machine` 篩選條件（`clawctl-hub findings list --machine ID|NAME`）依裝置 ID 或目前的顯示名稱完全比對，包含已退役的裝置和所有同名裝置。找不到符合的登錄時，回傳 HTTP 404 `MACHINE_NOT_FOUND`。裝置存在但沒有符合的項目時，回傳 HTTP 200 和空清單。

篩選條件無效時，HTTP 400 `BAD_REQUEST` 會指出需要修正的欄位。

| 欄位 | 修正方式 |
| --- | --- |
| `status` | 請指定 `needs-action`、`quiet` 或 `resolved`。 |
| `machine` | 請填入最長 256 位元組的裝置名稱或識別碼，前後不可有空白。 |
| `code` | 請填入最長 128 位元組的問題代碼，前後不可有空白。 |
| `cursor` | 請沿用相同的篩選條件和上一頁的 `next_cursor`，或省略 `cursor` 從第一頁開始。 |

CLI 會在送出要求前檢查 `--status`。若游標無效，請移除 `--cursor` 或改用上一頁列出的值，再執行一次。

未結案項目在狀態已知時提供 `device_state`。Hub 收到裝置報到後，`last_contact_at` 記錄最近一次收到報到的時間。已結案項目省略這兩個欄位，`display_name` 仍顯示目前的登錄名稱。`last_decision` 和 `sync_job` 是 `first_seen_at` 到 `changed_at`（含起訖時間）之間的最後一筆決定與最近一次裝置同步。決定保留結案時的內容；同步工作單顯示目前狀態，所以結案後才跑完的同步會顯示它的結果。

未結案項目的 `evidence_state` 表示裝置最新的狀態。已排除的項目或總覽中沒有該裝置時，省略此欄位。

| 狀態 | 意義 |
| --- | --- |
| `current` | 最新證據仍顯示這個問題。 |
| `clearing` | 問題已不存在。在 Hub 確認持續五分鐘不存在之前，仍留在原清單並列入計數。 |
| `not-reporting` | 裝置失聯或從未回報。若曾報到，`last_contact_at` 是 Hub 最近一次收到報到的時間。 |
| `not-evaluated` | 裝置有身分衝突，暫停評估。 |

`findings list` 會在問題下方另起一行，說明等待清除、裝置未回報或暫停評估的情況。時間已知時，會以 UTC 顯示問題首次消失及最早可清除的時間，或最近一次回報時間。文字清單每一列都會在名稱後顯示裝置 ID 的前八個字元，例如 `Dune · a1b2c3d4`，即使該頁只有一筆也一樣。同一份預覽或收據中有多台同名裝置時，會顯示完整的裝置 ID，例如 `Dune (machine sample-device-a)`。JSON 仍分別提供 `display_name` 和 `machine_id`。

Hub 無法讀取某台裝置的操作時，該裝置的未結案項目會包含 `"actions_unavailable": true` 與 `"action_kinds": []`。其他裝置的操作不受影響。已完成評估（包括沒有可用操作）或已結案的項目會省略 `actions_unavailable`。`clawctl-hub findings list` 的文字輸出會在指令的位置顯示 `Next steps unavailable.`。

等待清除時，`absent_since` 是首次發現問題已不存在的時間，`clears_after` 是五分鐘後最早可清除的時間。Hub 每 30 秒檢查一次。Hub 重新啟動後會保留新增項目、變更嚴重程度和清除項目的計時起點。在觀察到問題已不存在之前，省略這兩個欄位。重新啟動後，若證據仍相符，就沿用原本的時間。若已滿五分鐘，該次檢查即生效。失聯和身分衝突的計時在第一次檢查就依 Hub 的判定處理。裝置最後一次報到已超過間隔和寬限期時，其他計時會等到它下一次報到，即使 Hub 停機讓裝置仍未判定失聯也一樣。`action_kinds` 只列出這台裝置上目前可用的相關操作。若註冊票已過期且裝置可退役，管理員在未結案的 `reachability.never-reported` 項目只會看到 `["retire"]`。等待清除時只可能有 `device_sync`，已排除時為 `[]`。

未結案的 `config.ai-file-drifted` 或 `config.ai-file-takeover` 項目，只有在呼叫者具備管理員權限且能預覽該裝置上該檔案的還原操作時，才會包含 `ai_file_restore`。此字串是 `POST /v1/operator/ai-file-restores/preview` 傳回的操作，值為 `restore`、`takeover` 或 `recreate`。預覽時請傳入項目的 `machine_id`，並以 `subject` 作為 `file_id`。若預覽遭拒，Hub 會省略此欄位，並保留 `action_kinds` 中的可用操作。若讀取預覽時發生錯誤，只有該項目的 `actions_unavailable` 會設為 `true`。

若裝置最近一次同步的要求時間為 `first_seen_at` 或之後、同步尚未結束，或結束時間為 `first_seen_at` 或之後，未結案項目就會以 `sync_job` 顯示該次同步。`sync_job` 包含要求時間 `created_at`，完成後另有 `finished_at`。

已清除項目的 `resolved_at` 是首次發現問題已不存在的時間，`changed_at` 是項目移出清單的時間。若 `changed_at` 未晚於 `resolved_at`，則清除時間不明。裝置退役時立即結案並結束生效中的決定，兩個時間均為退役時間。恢復裝置後，這些項目仍維持結案。

決定包含操作人員的固定識別碼 `actor` 和顯示名稱 `actor_name`。管理員可一次選取最多 200 個項目，確認收到、延後處理或重新開啟。預覽中的 `current_decision` 和 `active_until` 顯示目前生效的決定和期限。套用結果中的這兩個欄位顯示請求完成後的決定和期限。若沒有生效中的決定（例如重新開啟後），則省略這兩個欄位。只有在請求結束了原本生效的決定時，套用結果才會在 `replaced_decision` 顯示該決定。

以 `POST /v1/operator/findings/decision-preview` 預覽期限。時長至少一小時，也可指定未來的 RFC 3339 時間。確認收到最長七天，延後處理最長 30 天。以 `POST /v1/operator/findings/decisions` 套用預覽傳回的 `until` 和 `preview_digest`。重新開啟時，以 `POST /v1/operator/findings/reopen-preview` 預覽，再以 `POST /v1/operator/findings/reopens` 套用，省略期限。重送同一筆套用請求時，請沿用原本的 `Idempotency-Key`。

### 問題處理決定的錯誤

`item_ids` 中每個正整數只能出現一次。零或負數會收到 HTTP 400 `FINDING_ITEMS_INVALID` 和 `Select items by their positive item IDs.`，重複的識別碼則會收到 `Select each open item once.`。

`for_seconds` 和 `until` 只能擇一。預覽或套用同時帶兩者時，會收到 HTTP 400 `FINDING_DURATION_INVALID` 和 `Choose a duration or an end time, not both.`；時長超出範圍時訊息為 `Choose a duration from 1 hour to 7 days.`（延後處理為 30 天）；套用時帶 `for_seconds` 則為 `Apply with the deadline from the preview.`。理由含換行或其他控制字元時，會收到 HTTP 400 `REASON_REQUIRED` 和 `Enter the reason on one line without control characters.`；其他不合格的理由則收到 `Enter a reason of 1 to 200 characters without credentials or surrounding spaces.`。

預覽遭拒時，回應會列出無法套用決定的項目識別碼。

- HTTP 400 `FINDING_NOT_OPEN` 表示問題已清除、裝置已退役或項目已無法取得。例如 `Nothing changed. Item 999999 is unavailable. List findings and preview again.`
- HTTP 400 `FINDING_NOT_QUIET` 表示選取的項目沒有生效中的決定。只有已確認或延後處理的項目才能重新開啟。例如 `Nothing changed. Only acknowledged or deferred items can be reopened. Item 2 needs action. List findings with status quiet and preview again.`

套用時，這兩個錯誤或 HTTP 412 `PRECONDITION_FAILED` 表示送出的內容或項目狀態與預覽不符。回應訊息為 `Nothing changed. Some selected items changed since the preview. List findings and preview again.`。以上回應都包含 `Cache-Control: no-store`。

錯誤回應的 `items` 依要求中的順序排列。每筆包含 `item_id`、`machine_id`、`display_name`、`code` 和 `current_state`。狀態為 `needs-action`、`acknowledged`、`deferred`、`cleared`、`retired` 或 `unavailable`。只有 `acknowledged` 和 `deferred` 會提供 RFC 3339 格式的期限 `until`。無法取得的項目保留項目識別碼，裝置與問題代碼欄位留空。CLI 會以非零狀態碼結束。預覽遭拒時會顯示原因，確認時若狀態與預覽不符，則以表格列出各項目的目前狀態。

## Loop episodes (UI first)

Human entry: **Troubleshooting + support → Attention / Loops** (`GET /attention/loops`), also linked from
machine detail with an inline episode panel. Human administrators can save a
threshold/window and acknowledge or resolve an episode with `POST /attention/loops`.
The operator boundary enforces admin scope and same-origin protection for writes;
service tokens cannot use these human actions.

`GET /v1/operator/loops?machine_id=<optional-id>` requires `view` and supports
explicit service-token route grants. MCP tool: `loops_list` with optional
`machine_id`; official client: `Client.Loops`. Returns `schema_version: 1`,
`policy` (`threshold`, `window_seconds`), `items`, `limit: 200`, and
`coverage: "agent_reported_call_activity_only"`. Episodes are sorted open first,
then newest first, with opaque process/call signatures, machine ID, start/last
report/last progress timestamps, window call count, calls/minute, acknowledgement
and resolution timestamps. Unknown progress is null. This is bounded evidence,
not an all-clear or a task-success assertion. Responses are `Cache-Control: no-store`.
Unknown/duplicate query parameters are rejected. No raw tool names or arguments
are stored or returned by this feature.

Optional agent check-in extension (old agents may omit it): `call_activity`, up
to 64 unique process/call pairs. Each entry has `process_signature` and
`call_signature` (64 lowercase hex characters), `total_calls` (cumulative integer,
0–1,000,000,000,000), and `progress` (nonnegative monotonic checkpoint counter).
Use a fresh process signature after counter reset or process restart. Hash a
process-instance identifier and hash a canonical operation plus identical
arguments locally; use a keyed digest for sensitive/guessable inputs. Never send
raw arguments or secrets. Progress must represent an actual checkpoint/completion,
not a successful retry or heartbeat. The bundled agent reports its heartbeat
call counter and increments progress only after an observation upload succeeds.
Other tool integrations must populate this optional field. Generic job event
text cannot establish identical-call progress.

The first report establishes a baseline. Subsequent counter increases are
attributed to Hub receive time; retransmitted/regressed counters add nothing.
The detector sums deltas in `(now-window, now]` per machine/process/call pair.
Default: **more than 50 calls in 600 seconds**, configurable to 2–100,000 calls
and 60–3,600 seconds. A gap at least as long as the window establishes a fresh
baseline, avoiding historical offline bursts. Reports with progress discard that
pair's window and resolve its open episode. Rate is window calls × 60/window
seconds. Start time is the oldest counted report at episode creation; it remains
stable while counts/rate track subsequent reports. Actual call timestamps within
a batch are unknown. Silence or falling below threshold does not resolve an
incident; acknowledgement does not reset it. Manual resolution resets its window,
and continued calls can open a new episode. Policy edits apply on the next report.

Evidence is transactionally recorded with the check-in. Samples coalesce per
second and expire outside the active window on activity ingestion. Baselines
expire after 24 hours of inactivity; at most 64 tracked pairs per machine are
accepted until old baselines expire. Additional pairs are ignored. These bounds
and opt-in tool coverage mean missing episodes are never proof of health.

## TLS certificate monitors

Human workflow: **Tenant → Certificates** (`/tenant/certificates`). Viewers can
inspect all evidence; human administrators can add, edit, remove, and request a
probe using the server-rendered forms. Empty inventory links to the add form.
若表單遭拒，主控台會保留導覽並提供返回「憑證」的連結。沒有變更權限時傳回 HTTP 403。表單格式錯誤、提醒天數不是整數或無法辨識操作時傳回 HTTP 400。
The HTML and JSON adapters share the operator service; configuration mutations
and their actor-attributed audit records commit atomically. Stale revisions are
rejected. The existing operator boundary enforces authorization, same-origin
writes, and locked response headers. No deployment or renewal is performed.

| Method | Operator route | Permission / behavior |
| --- | --- | --- |
| GET | `/v1/operator/certificates` | View; `{items:[...]}`, unknown expiry first, then ascending whole days left |
| GET | `/v1/operator/certificates/{id}` | View; monitor configuration, revision, latest evidence, flags and next action |
| POST | `/v1/operator/certificates` | Human Admin; create a monitor |
| PUT | `/v1/operator/certificates/{id}` | Human Admin; replace configuration with current `revision` |
| DELETE | `/v1/operator/certificates/{id}` | Human Admin; JSON body `{ "revision": 1 }` |
| POST | `/v1/operator/certificates/{id}/probe` | Human Admin; same revision body, queues a probe within a minute |

Create/replace body (replace also requires `revision`):

```json
{
  "endpoint": "example.test:443",
  "expected": ["example.test", "www.example.test"],
  "owner": "Example service team",
  "notes": "Renew through the service certificate issuer; do not put secrets here.",
  "days": [30, 14, 7]
}
```

`endpoint` is `host:port` or `[IP]:port`, without a scheme, path, userinfo or
credentials. Expected names are concrete DNS names/IPs, not wildcard patterns.
`days` defaults to 30/14/7, accepts 1–10 thresholds between 1 and 3650, and reports
the smallest applicable threshold. Limits: 200 monitors, 64 expected names,
200 owner bytes, 2000 notes bytes. Mutations return `{id: "…"}`;
invalid fields, missing/stale revisions or exhausted inventory return 400;
missing single reads return 404. Unsupported queries/unknown JSON fields are
rejected. These writes are human-only; service tokens can receive explicitly
granted read routes. MCP tools `certificate_list` and `certificate_get` use those
reads. Notes, issuer and certificate names are free text, **not secret-scanned**;
only grant reads to trusted principals. Do not enter credentials or secrets.

Hub sends TLS handshakes only, no HTTP payload or redirects. A dedicated loop
checks due monitors every minute, probes hourly, allows four concurrent probes,
and bounds each connection/handshake to five seconds. It collects the leaf's
not-after, issuer, DNS/IP SANs and explicit chain verification error using system
roots, intermediates, endpoint identity and current time. Expected hostnames are
checked with Go `x509.VerifyHostname`, including single-label wildcard semantics
and IP SAN matching. A private CA requires installation into Hub's system trust
store; verification cannot be disabled by monitor configuration.

Flags are independent: expired, expiring within the configured threshold, chain
invalid, SAN gap, probe failed, and stale probe. No observed certificate or an
observation older than three hours is stale. Failed connections retain the last
certificate evidence, update the attempt/error, and never make it fresh. Editing
configuration clears old evidence; revision fencing discards in-flight results
from older configurations. A manual probe retains evidence and queues an attempt.
The configured notifier and notification ledger receive condition-specific alerts
with daily successful-delivery deduplication and existing failure backoff. New
thresholds/conditions notify independently. Notification bodies contain generic
flags and a link to `/tenant/certificates`, excluding owner/notes/endpoint text.

## OOM kill attribution

UI: Machines → machine detail → **Recent OOM kills**, linked from the page heading
and attention next steps. Recent evidence also produces a memory fleet finding.

`GET /v1/operator/machines/{id}/oom-kills` (View capability; exact service-token
route grant required) returns `{schema_version: 1, evaluated_at, items: []}` with at most 64 events
from the last hour, newest first. No query parameters; missing machines return
404. Responses are no-store. Each item contains UTC time, source
(oomd, kernel, memcg), optional unit (systemd unit/container scope basename),
process, pressure_avg10 (percentage), and count (memcg delta).
Absent attribution is unknown. Counter times are observation times, not kill
times. Kernel and counter evidence may overlap and must not be summed.

Agent observation schema 1 adds optional oom_kills (maximum 64), retaining
compatibility with agents that omit it. Hub retains these in append-only
observed_state under kind/subject oom, governed by existing observation
retention. Reads inspect at most 128 batches received in the last two hours,
deduplicate overlapping identical events, and expire attention after one hour.
Agent times outside the last day or more than five minutes ahead are rejected;
the ordinary clock-skew signal still applies.

Kernel journal evidence falls back to a bounded ISO-timestamped dmesg read when
the journal supplies no kernel victim. Only extracted identity basenames
(128-character restricted alphabet), typed
timestamps/counters and numeric pressure are uploaded. No raw OOM log, command
line, environment, full cgroup path, host address or arbitrary error is uploaded
by this collector. Unit/process identities are operator-controlled metadata:
do not put credentials in names. This is not general secret redaction for
other observation fields.

MCP/operator-agent tool: `machine_oom_kills` with required `machine_id` and no
other arguments; read-only, forwarding to the same HTTP endpoint. The operator
client validates the bounded typed response before returning it to the tool.

### Host readiness

`GET /v1/operator/machines/{id}/readiness` (View, authenticated human operator;
no service-token grants) returns `machine_id`, `config`, Hub `received_at`, typed
`facts`, and `items` with `name`, `status` (`pass`, `fail`, `unknown`, `not_assigned`), `next_action`,
and `doc`. An AI CLI sign-in reads `not_assigned` when the fleet names no expected CLIs,
the machine's current profile does not install that CLI, and the CLI is not signed in.
Unknown machine returns 404. It uses the same projection as `/readiness`
and the machine detail panel. Admin-only `POST /readiness` configures measurement
targets from the UI. Optional `readiness_config` in check-in responses and
`readiness` in schema-v1 observations are backward compatible. Readiness is evidence,
not authorization to perform privileged operations; see operator-playbook's Host
readiness checklist for freshness and measurement limits.
The operator client and MCP `machine_readiness` tool expose the same read (human
network identity; no configuration writes). Unknown/missing CLI evidence is null.

Readiness adds `display_name`, `effective_config`, counts `needs_you`, `auto`,
`done`, and item `key`, `owner` (hub/you), `bucket` (done/auto/needs_you).
Existing status and host-only `config` semantics remain unchanged. Effective
targets inherit empty host fields from the single-row `fleet_readiness_profile`.
Admin `POST /readiness` with `scope=fleet` saves validated defaults and an atomic
`fleet_readiness_profile` audit entry; route policy is unchanged.
The profile selects expected CLIs (empty retains all four), up to 16 user units,
and automatic remediation (on when no fleet profile row exists; saved
`auto_remediate_user_units: false` remains off). Only listed expected user units
can be acted on; an empty list does nothing. Agent config adds comparable
`expected_user_units`
(sorted comma-separated names) and `auto_remediate`. Facts add `units`, keyed by
unit name, with nullable `loaded`, `enabled`, `active`, and optional
`remediation` (`at`, `action`, `ok`, bounded sanitized `reason`). Additive boolean
facts `oneshot`, `failed`, `masked`, and `disabled` preserve unit semantics without
raw systemd classes. `enabled` accepts enabled, enabled-runtime, static, indirect,
generated, and alias. Idle oneshot or static/indirect services pass unless their
last run failed, and are never repaired. Loaded, unmasked timers and long-running
services may be repaired when automatic remediation is on: disabled uses
`enable --now`, enabled but inactive/failed uses `start` (also the remediation
action). Never restart or use sudo;
at most one attempt per unit per hour per agent process.
Linux repair only enables/starts already-installed, unmasked expected user units,
at most once per unit per hour per agent process. No system-scope or unit-file
editing is performed. The profile change, rather than each local attempt, is audited.

### Host setup profile

Human UI: `GET /machines/host-profile` (View), linked from Configuration;
`POST /machines/host-profile` (human Admin, existing MFA/CSRF form boundary).
`GET /v1/operator/host-profile` (View, human operator, service-token ineligible)
returns `{profile,digest,hosts}`: the optional typed fleet settings and Linux
host reports with display names, receipt times, item status and restart flag.
The strictly decoded operator client and read-only MCP `host_profile_get` expose
the same read. Linux check-in responses add `host_profile` and
`host_profile_digest`; observations add `host_profile_apply`. Reports retain `clawctl-fleet-apply/v1` and
add optional `machine_type` (laptop/desktop/server/unknown) and `profile_source`
(file/default:laptop/default:desktop/default:server/skipped), preserved in the
observation JSON and returned in each host's `result`. Older reports omit them.
Missing local profile files automatically use embedded chassis defaults; unknown
machines without a file report a skipped profile with an empty digest. Invalid
files still fail. See [HOST-PROFILE](HOST-PROFILE.md#built-in-defaults-when-the-profile-file-is-absent).
 No operator write
API or write MCP is introduced. See [HOST-PROFILE](HOST-PROFILE.md).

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
30 秒內有聯絡。已核准的列在安裝程式領取核准前會帶 `approved_name`。這些欄位都不影響
`preview_digest` 或決定的請求摘要。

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
`JOIN_NOT_WAITING`，頁面會說明請求目前的狀態：已核准（含名稱和時間）、
已領取、已拒絕或已到期（含時間），以及下一步。若安裝程式停止詢問，核准會傳回 HTTP 409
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

**Example usage for `POST /v1/join/start`:**
```bash
# Start a new join session from an endpoint
curl -X POST "https://hub.example.com/v1/join/start" \
     -H "Content-Type: application/json" \
     -d '{"os": "windows", "arch": "amd64"}'
```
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

## New disk provisioning

`POST /machines/{id}/disks/approve` and `POST /machines/{id}/disks/cancel`
are human Admin browser forms with fresh MFA, CSRF checks and atomic audit rows.
The machine Disks panel is the write surface; there is no operator JSON write
or MCP write. `GET /v1/operator/machines/{id}/disks` requires human View and
returns `{devices: [...], jobs: [{job, state, created_at, result}]}`; read-only
MCP `machine_disks` requires `machine_id` and exposes the same read through the
strict operator client. These three routes are service-token ineligible.

Linux observations add `block_devices` and `disk_job_results`; check-in responses
add `disk_jobs` with immutable identity and approved setup values. The lifecycle
is pending → delivered → done/refused/failed; uncollected jobs expire at 24 hours
and pending cancellation becomes expired. Delivery is retried until a terminal
receipt. No wipe, force, overwrite or reuse fields are accepted. See
[New disk setup](HOST-PROFILE.md#new-disk-setup).

## Fleet Sign-ins

`GET /signins` provides the View page; `GET /v1/operator/signins` provides the
metadata-only JSON summary. Read-only MCP tool: `signins_list`. Neither JSON nor
MCP exposes login URLs, device codes, pasted codes, or credentials.
`clawctl-hub signins` 會將未安裝 CLI 但已儲存的登入資訊需要處理的裝置分組列出。
`--json` 回傳相同陣列。這些群組的主機標有 `not_installed=true` 且計入 `needs`。
帳號在某台機器上需要登入時，該主機標有 `needs_signin=true`：
已登出、儲存的登入無效、最近一次請求失敗，或已超過續期寬限期、讀不到（agy）。即將到期或下次使用時會續期的登入不計入。
群組的 `needs` 是其中 `needs_signin=true` 的機器數，和 Dashboard 與登入狀態頁用同一條規則。
群組欄位 `saved_signin_issue` 的值為 `expired`（已過續期寬限期）、`failed`（失敗）
或 `unknown`（無法讀取 agy 登入資訊），其他群組省略此欄位。
若儲存的登入無效，主機狀態為 `saved_signin_invalid`。請將儲存的登入換成有效的登入，或將其移除。
裝置會在下次報到時再次回報。整備檢查的登入項目失敗時也會顯示相同的處理步驟。
機器證據與變更中，來自 `claude-automation` 或 `agy` 且狀態為 `failed` 的憑證帶有 `failure_source`。
其他來源的失敗憑證表示最近一次請求失敗。

Admin HTML forms `POST /signins/start`, `POST /signins/{session}/code`,
`POST /signins/{session}/cancel`, and `POST /signins/notifications` require
fresh local MFA and same-origin form checks. `POST /v1/agent/signins` accepts
machine-bearer sanitized results bound to that machine. A result whose CLI exit
failed the sign-in (`reason` `exit_failed`) may carry `exit_status`, 1 to 255;
the Hub keeps it with the session and treats an absent or out-of-range value as
unknown. CLI output never leaves the device. All Sign-ins responses
are no-store. Start, code submission, cancel, result, and preference changes
are audited atomically with their durable state.

### LAN IPv4 identity evidence

Machine detail schema v7 adds `identity.value.lan_ipv4` with `items`, `total`,
`invalid` (including duplicates), and `truncated`. At most 16 canonical unicast
IPv4 addresses are disclosed; loopback, link-local, multicast and Tailscale
100.64.0.0/10 are excluded. Invalid strings never leave the projection. Interface
names are excluded. The observer selects up interfaces excluding Tailscale,
Docker, virbr, bridge and container/tunnel interfaces. This is agent-measured
identity evidence with the existing agent/Hub clocks, not a connectivity test.
Older agents omit `lan_ipv4` and the Hub projects an empty list (UI: 未回報).
The list, changes, service-token eligibility and BAT coordinate rules are unchanged.

## Monitoring-only enrollment profile

主控台預覽票券、建立票券及核准加入時，表單須送出一個 `monitor_only` 值，
只能是 `true`（只監控）或 `false`（受管理）。若缺漏或無效，主控台會回傳 HTTP 400，
提供返回表單的連結，不會建立票券或註冊裝置。

操作員 API 預覽及建立票券時，可選填 JSON 布林值 `monitor_only`。預覽摘要、請求識別、
稽核與重播收據都包含這項設定。省略時採用受管理模式，沿用原有的收據識別。
The enrollment page, waiting-machine approval and `enroll-token --monitor-only`
select **只監控 / Monitor only**. Enrollment rejects an older agent or an unsafe
root applier without consuming the token. The join installer skips applier
installation for this profile. Installing the agent and its reporting service
is the initial enrollment step; this profile does not provision managed workloads.

The machine page shows the profile and acknowledgment state. Human administrators
use `POST /machines/{id}/execution-policy/preview` followed by
`POST /machines/{id}/execution-policy/apply`. Both are Admin HTML forms under the
existing origin, session and MFA boundary; service tokens cannot use them. Forms
accept `mode` (`managed` or `monitor_only`), `reason` and `revision`. Apply also
requires the preview's `preview_digest`, `idempotency_key` and `confirm=yes`.
The digest binds machine, old mode/revision, new mode and reason. Apply checks the
revision again and commits policy, idempotency receipt and audit together.
Every accepted change and replay is audited. Current work must finish or be
cancelled first. Existing enrolled machines must advertise current profile and
root-applier support. Switching pauses matching schedules and closes terminal
sessions; switching back never enables those schedules automatically.

Hub job creation, claiming, dispatch, script targeting (including read-only
reports), schedule targeting, terminal links/sessions, CLI sign-in starts/codes/
relays and root disk approvals/grants all refuse monitor-only machines. Machine
and sign-in pages hide their execution controls and explain the profile.
Heartbeats, observations, readiness and identity continue. Readiness remediation,
host profiles, disk jobs and sign-in commands are suppressed in check-in replies.

Protocol additions are optional and keep schema version 1: enroll/check-in
requests advertise `execution_policy_v1` and `monitor_only_supported`; upgraded
agents receive `execution_policy: {mode, revision}` and echo the accepted policy
on heartbeats. New agent execution starts blocked until a valid, non-regressing
policy is persisted. Missing, invalid, regressing or unpersistable policy refuses
execution; monitor-only cancels execution contexts and avoids job/sign-in/
terminal startup and root handoffs. Readiness remains observational. The local
root applier independently checks the fixed agent configuration before every
host/disk apply and before installation; unknown/malformed policy or unavailable
configuration refuses changes. An older applier must be updated or removed
before monitor-only enrollment or conversion; custom agent config paths with an
installed applier are ineligible because the root policy file is fixed.

Migration adds managed mode, revision 1 and no acknowledged support to existing
machines, preserving their current Hub behavior. Older agents receive no new
check-in policy field unless they opt in. Profile data contains only the two
allowlisted modes, revision, support and acknowledgment state; raw configuration,
credentials and host command output are never projected into profile HTML.

## Immediate offline alert settings

Six operator operations add three JSON and three HTML routes. These routes
remain human-only and use the shared Host/CrossOriginProtection/locked-CSP
boundary. Read requires view; all writes, including previews, require admin.

| Method | Route | Behavior |
| --- | --- | --- |
| GET | `/v1/operator/offline-alert-settings` | No-store `{minutes,revision}`, default 10 minutes, no query parameters |
| POST | `/v1/operator/offline-alert-settings/preview` | Closed `{minutes}` (1..1440); read-only current/next threshold and digest |
| POST | `/v1/operator/offline-alert-settings` | Closed `{minutes,expected_revision,preview_digest,reason,confirm}`; exact `OFFLINE ALERTS` confirmation and `Idempotency-Key`; settings, receipt and audit commit atomically; revision conflict 409, stale preview 412; replay 200 with replay header |
| GET | `/tenant/offline-alerts` | Discoverable tenant settings page with current threshold and delivery semantics |
| POST | `/tenant/offline-alerts/preview` | Shared canonical preview |
| POST | `/tenant/offline-alerts/apply` | Shared canonical apply and typed confirmation; redirects to current settings |

`clawctl-hub offline-alerts` read/preview/apply uses the same HTTP DTOs and strict
client. No new service-token eligibility or notification-channel configuration.
The per-machine durable latch `machine_offline_alerts` retains only episode and
Hub-clock delivery/dedupe metadata, is disclosed with state records, and
has no agent-controlled text or secret fields. See [Hub reliability](HUB-RELIABILITY.md#immediate-machine-offline-notifications)
for recovery hold, backoff, lifecycle handling and ambiguous-delivery limits.
