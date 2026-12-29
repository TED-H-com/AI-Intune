# Windows agent 安裝與報到驗收

這是 2026-12-12 的繁體中文原文，之後不再更新；最新內容請看英文版 [WINDOWS-AGENT-VALIDATION.md](WINDOWS-AGENT-VALIDATION.md)。

在 Linux 建置端產出可攜帶到 Windows 的完整安裝包：

```sh
make agent-bundles-windows
```

`build/` 會產生兩個檔案，建置輸出會列出各自的 SHA-256：

- `clawctl-agent-bootstrap-windows-amd64.tar.gz`：64-bit x86 Windows。
- `clawctl-agent-bootstrap-windows-arm64.tar.gz`：ARM64 Windows。

每包包含 `VERSION`、`clawctl-agent.exe`、`clawctl-agent.task.xml` 與
`install-agent-windows.ps1`。版本值由 Makefile 的 `VERSION` 決定；需要指定時使用
`make agent-bundles-windows VERSION='<已選定版本>'`。

這是安裝者帳號的 scheduled task，對應 Linux 以明確 `User=` 執行的 systemd system unit 與 macOS 的
LaunchAgent。沒有 LocalSystem service。Task 以 S4U 登入：不論有沒有人登入，都以該帳號執行，
不保存密碼。開機與該帳號登入時各啟動一次；agent 結束後，每分鐘一次的觸發會再啟動它，
執行中則略過。登出或重新開機到登入畫面後，該機仍持續報到。

背景模式（`--task-mode background`）下，agent 和它啟動的所有程式都在互動式桌面之外執行，無法在桌面顯示視窗。
登入模式（`--task-mode signed-in`）下，agent 和它啟動的程式都在已登入使用者的桌面執行，不會取得主控台視窗。
若程式自行開啟視窗，該視窗會顯示在使用者的桌面上。

S4U 的限制：

- agent 在 session 0 以該帳號執行，可讀寫該帳號的 profile 與本機檔案，可連 HTTPS Hub。
- 沒有網路憑證：不能以該帳號存取檔案分享，也不能通過要求 Windows 驗證的 proxy。
- 讀不到 EFS 加密檔與 DPAPI 保護的祕密，例如存在 Windows 認證管理員的 CLI 登入。
  這類 CLI 的登入狀態會顯示為未登入或未知。
- 帳號需要「以批次工作登入」（Log on as a batch job）權限。Administrators 群組預設具備。
  群組原則移除這項權限時，task 無法啟動，Task Scheduler 記錄事件 104，installer 停在
  Hub readiness。
- 一般使用者不能註冊 S4U task，所以 installer 要在系統管理員 PowerShell 執行。

## Hub 發布與下載

Hub 的 bootstrap release 保留 Linux amd64／arm64 必要組；同目錄若出現 Windows
檔案，amd64／arm64 必須同時存在且通過版本、archive layout 與 PE 架構／executable
檢查。Publisher 保留整組檔案與 SHA256SUMS，同版重送必須位元組及平台組合完全一致。
`upgrade-hub.sh` 的建置步驟已包括 `agent-bundles-windows`。這是程式行為，
本輪沒有執行 live upgrade 或 publish。

註冊頁列出已發布的 OS／架構。既有 Linux 與 Darwin 下載連結保留；Windows 使用
同一路由的 `windows-amd64`、`windows-arm64`。不存在的 Windows 組不顯示下載。

## 在目標 Windows 上驗收

1. 將符合該機架構的安裝包複製到該機。以檔案 SHA-256 與建置端列出的值核對，
   再解壓到新的目錄。
2. 在解壓目錄執行 `Get-Content VERSION` 與 `.\clawctl-agent.exe version`，核對版本一致。
3. 以將執行 agent 的使用者帳號登入，開啟系統管理員 PowerShell 安裝。enrollment token
   檔案留在該機，設為僅目前使用者可讀寫，不要填進命令列或貼回工作紀錄：

   ```powershell
   .\install-agent-windows.ps1 --hub '<Hub-URL>' --token-file '<Windows-本機-token-檔案>'
   ```

   請先替換引號內的位址與路徑。已有有效 enrollment 的機器，可只傳
   `--hub '<Hub-URL>'`。已裝舊版登入時啟動的 task 時，installer 先停止該 task 與它的
   agent，再註冊新的 task，不會同時執行兩個 agent。
4. installer 最後必須回報 Hub ready，其中 machine ID、agent 版本與
   `evidence=windows/amd64` 或 `evidence=windows/arm64` 要符合該機。
   此步驟會等到 Hub 保存本次啟動後的 check-in、identity 量測與執行能力。
5. 從 Hub 該機詳情核對 Windows NT 版本、架構與報到時間。Hub 上的 OS 必須是
   `Windows NT` 加上量到的版本；空白是未知。
6. 核對 task 以 S4U 執行：
   `(Get-ScheduledTask -TaskPath '\clawctl\' -TaskName clawctl-agent).Principal.LogonType`
   是 `S4U`，State 是 `Running`。登出，或重新開機後停在登入畫面，五分鐘後 Hub 該機
   仍是 Online。
7. 核對 `clawctl-agent.service` 的 journal 摘要：有行數或安靜（0 行且無讀取失敗）。
   讀取失敗與安靜分開。摘要只有行數與句型，不是健康判決。
8. 記錄 bundle 版本、machine ID、Hub ready 結果、Hub OS／架構與驗收時間；
   不記錄任何 token。

遇到失敗時，保留 installer 的失敗步驟。Linux 上的編譯與 `go test` 不是這一步。

## 首次安裝與復原

首次安裝且沒有既有設定時，若在 `Hub readiness` 步驟失敗，安裝程式以狀態碼 24 結束，
並保留代理程式、設定檔和執行中的排程工作。請在 `/readiness` 確認首次回報。
若在較早的步驟失敗，代理程式停止後會移除新排程工作和執行檔。已完成註冊時會保留設定檔，
可直接重跑安裝程式。升級失敗時會還原原有檔案及排程工作。

## Join 已 enrollment，但 scheduled task 安裝失敗時復原

先查看 `%ProgramData%\clawctl\join.log` 的已遮蔽 installer 診斷。若 join 已完成
enrollment，卻在註冊 scheduled task 時失敗，下載並解壓修正後的 Windows 安裝包，
以原本 enrollment 的使用者帳號開啟系統管理員 PowerShell，在解壓目錄執行：

```powershell
.\install-agent-windows.ps1 --hub '<hub>' --jobs-enabled false --binary '<exe>'
```

將 `<hub>` 換成 Hub URL、`<exe>` 換成該機架構的 `clawctl-agent.exe` 路徑。
`%APPDATA%\clawctl\agent.json` 已存在時，installer 會略過 enrollment，重新安裝並啟動
scheduled task，最後驗證 Hub readiness。無需新的 enrollment token。

## CI 驗收 AI 政策輔助程式

移除 OpenClaw 後，`--windows-installer --ai-policy` 驗收使用 Hub 提供的安裝指令安裝政策輔助程式，
套用 `acceptance` 角色。驗收會逐一比對位元組，確認取得還原授權前，管理員建立的 Claude Code
受管理設定檔保持原樣。接管後，驗收會核對檔案中的兩份 MCP 清單，並確認 Hub 顯示角色已生效。
`ai-policy:` 記錄包含排程工作的 SYSTEM 帳號、服務帳號登入類型、最高執行權限、開機與每分鐘觸發程序，
以及兩次讀取的 `LastRunTime` 和 `LastTaskResult`。第二次執行時間必須較晚，間隔不得超過 90 秒，兩次結果均須為零。
驗收也會記錄 Windows 組建版本、系統磁碟區的 NTFS 檔案系統、
`%ProgramData%`、`%ProgramFiles%`、輔助程式收件匣與 `%ProgramFiles%\ClaudeCode` 的 SDDL，
以及接管前後設定檔的 SDDL。驗收會分別量測角色指派、還原授權與角色撤銷從送達收件匣到產生結果的時間，每次均不得超過 90 秒。
撤銷後，兩個 MCP 鍵與角色檔都會移除，`permissions` 保持不變。驗收會記錄兩個檔案的處理結果，
以 `uninstall --purge` 解除安裝輔助程式，確認排程工作、執行檔、組態檔、狀態目錄、回報目錄與收件匣均已移除，
且 Hub 顯示 `not_installed`，最後刪除測試設定檔。若 `ClaudeCode` 目錄由本次驗收建立，也會一併刪除。

## 實機 profile 驗收

以這台已報到的 Windows 預覽一個只含 exact Node runtime 版本的 profile，
核對 target 為 windows、套件版本與 artifact digest 固定。指派後核對工作單
回報的 Node／npm 執行驗證（`bin/node.exe`）。這仍需 Windows 實機結果，Linux
上的打包與交叉編譯不構成實機驗收。

## One-command join

To enroll a Windows `amd64` or `arm64` machine with a public HTTPS Hub, open **PowerShell as Administrator** under the account that will run the agent. Replace the example Hub, and run:

```powershell
irm https://hub.example.com/join.ps1 | iex
```

在 `https://hub.example.com/machines/join` 比對終端機顯示的 `Join code: XXXX-XXXX`，並在代碼到期前、安裝程式仍在等待時核准。Hub 只允許核准最近 30 秒內有聯絡的安裝程式。Hub 重啟後請過幾秒重新載入頁面。若仍未恢復聯絡，請重新執行加入指令並核准新代碼。若核准先到期，請在安裝程式仍在等待時重新核准。核准前請查看即時顯示的位元組數，將裝置名稱控制在 256 個 UTF-8 位元組以內。請在核准表單選擇「只監控」或「可管理」。每次核准都會新增一筆註冊，直到退役才會從裝置總數中扣除。

PowerShell 會顯示 Hub 的到期時間，從收到代碼時開始計算剩餘秒數，包含下載套件的時間。輪詢無回應、收到 HTTP 429 或 5xx 時，每五秒重試一次，直到到期。請求被拒絕或到期時，加入程序結束，互動式工作階段仍會保持開啟。使用 `-File` 執行失敗時會傳回非零狀態。

安裝程式會驗證核准套件的檢查碼，並建立排程工作，在開機及登入時以該帳號執行 agent，無人登入時也能運作。Windows 透過公開的 HTTPS Hub 加入，不會設定 Tailscale。

再次加入同一個 Hub 時，若代理程式已停止，加入指令會啟動已註冊的 `\clawctl\clawctl-agent` 排程工作，
並等候最多 30 秒，確認已安裝的執行檔正在執行。請在 `/readiness` 查看回報。
若排程工作不存在，或帳號已加入另一個 Hub，請先在原 Hub 將裝置退役，再移除
`%APPDATA%\clawctl\agent.json` 並重新執行加入指令。若設定檔無法讀取或格式錯誤，請先還原設定檔。

A Windows join defaults to monitor-only (`jobs_enabled=false`). Observations and check-ins continue, and jobs stay off. To turn on supported Windows jobs, download the script and run it with options:

```powershell
Invoke-WebRequest https://hub.example.com/join.ps1 -OutFile .\join.ps1
.\join.ps1 -Hub https://hub.example.com -JobsEnabled -LogFile "$env:ProgramData\clawctl\join.log"
```

`-Hub` overrides the templated Hub URL. `-LogFile` defaults to `%ProgramData%\clawctl\join.log`. The script writes progress, the join code, and the expiry there for detached runs, without credentials. It deletes temporary enrollment secrets on success and on failure. It refuses to replace the configuration of an account that is already enrolled. The Hub blocks Linux-only jobs even with `-JobsEnabled`.

Join downloads use OS-qualified keys: `/v1/join/bundle/windows-amd64`, `/windows-arm64`, `/linux-amd64`, or `/linux-arm64`. The legacy `/amd64` and `/arm64` keys stay Linux-only. Until approval is redeemed, the device secret authorizes only its requested OS and architecture. Both join scripts download while the join is pending, and verify the approved SHA-256 before extraction. Docker and Fly images include both Windows bundles. A source build produces them with `make agent-bundles-windows`, and `ops/publish-agent-bundles.sh` publishes them beside the required Linux pair.

## Corporate proxy

Download and run join with the proxy from an Administrator PowerShell session:

```powershell
Invoke-WebRequest -UseBasicParsing https://hub.example.com/join.ps1 -Proxy http://proxy.example.com:8080 -OutFile .\join.ps1
.\join.ps1 -Hub https://hub.example.com -Proxy http://proxy.example.com:8080
```

Join saves `proxy_url` in `%APPDATA%\clawctl\agent.json` before starting the
agent. It takes precedence over environment proxies, including `NO_PROXY`.
HTTP and HTTPS proxy URLs without credentials, query strings or fragments are
accepted. Omitting `-Proxy` leaves the existing environment proxy behavior in place.

Reinstall or upgrade with `install-agent-windows.ps1` preserves `proxy_url`
and other existing configuration fields. Use `--proxy URL` on that installer
to set or replace it. The task launches the GUI-subsystem agent executable
directly as the installing user, with S4U logon and least privilege, 30 seconds
after startup or that user's sign-in, and again within a minute if it exits. It
needs no `cmd` wrapper or machine-wide environment changes. S4U gives the agent
no network credentials, so a proxy that requires Windows authentication refuses
it. DNS and proxy connection failures use the bounded Hub retry backoff;
the agent continues its normal polling after that budget expires.
