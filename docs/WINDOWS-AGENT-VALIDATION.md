# Windows agent 安裝與報到驗收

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

這是目前使用者的 scheduled task，對應 Linux 以明確 `User=` 執行的 systemd system unit 與 macOS 的
LaunchAgent。沒有 LocalSystem service，也沒有 linger：工作階段在使用者登入時啟動。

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
3. 以將執行 agent 的使用者帳號安裝。enrollment token 檔案留在該機，設為僅目前
   使用者可讀寫，不要填進命令列或貼回工作紀錄：

   ```powershell
   .\install-agent-windows.ps1 --hub '<Hub-URL>' --token-file '<Windows-本機-token-檔案>'
   ```

   請先替換引號內的位址與路徑。已有有效 enrollment 的機器，可只傳
   `--hub '<Hub-URL>'`。
4. installer 最後必須回報 Hub ready，其中 machine ID、agent 版本與
   `evidence=windows/amd64` 或 `evidence=windows/arm64` 要符合該機。
   此步驟會等到 Hub 保存本次啟動後的 check-in、identity 量測與執行能力。
5. 從 Hub 該機詳情核對 Windows NT 版本、架構與報到時間。Hub 上的 OS 必須是
   `Windows NT` 加上量到的版本；空白是未知。
6. 核對 `clawctl-agent.service` 的 journal 摘要：有行數或安靜（0 行且無讀取失敗）。
   讀取失敗與安靜分開。摘要只有行數與句型，不是健康判決。
7. 記錄 bundle 版本、machine ID、Hub ready 結果、Hub OS／架構與驗收時間；
   不記錄任何 token。

遇到失敗時，保留 installer 的失敗步驟。Linux 上的編譯與 `go test` 不是這一步。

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

Match the printed `Join code: XXXX-XXXX` at `https://hub.example.com/machines/join`, and approve it before the printed expiry. The bootstrap verifies the approved bundle checksum and installs a user logon scheduled task. The account must stay logged in for the task to run. Windows joins use the public HTTPS Hub and do not configure Tailscale.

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
directly as the installing user, with least privilege, at that user's logon
after a 30-second delay. It needs no `cmd` wrapper or machine-wide environment
changes. DNS and proxy connection failures use the bounded Hub retry backoff;
the agent continues its normal polling after that budget expires.
