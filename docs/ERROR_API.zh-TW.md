# Hub 錯誤記錄 API

[English](ERROR_API.md)

預設關閉錯誤收集。請在 Hub 環境設定 `ERROR_INGEST_ENABLED=true` 並重新啟動 Hub。關閉收集時，下列四個端點都回傳 HTTP 404。持有效 `errors:read` 權杖的讀取請求會收到 `{"code":"ERROR_INGEST_DISABLED","message":"Error records are off on this Hub."}`。其他讀取請求和所有上傳請求都會收到純文字 `404 page not found`。

將 `ERROR_READ_TOKEN_FILE` 設為存放專用 Bearer 權杖的檔案路徑，只允許 Hub 服務帳號讀取。Hub 啟動時會讀取權杖並去除前後空白，更換後請重新啟動 Hub。檔案不存在、無法讀取或內容為空時，所有讀取請求都會遭拒。此權杖只有 `errors:read` 權限。機器和管理員的憑證都無法用於這三個讀取端點。

## 上傳

Agent 會立即將每個指紋的第一筆錯誤寫入本機日誌。若接下來 60 秒內有相同指紋的錯誤，Agent 會在這段時間結束時合併寫入一筆記錄，`ts` 採用第一次重複發生的時間，`count` 則為這些重複記錄的次數總和。每次寫入合併記錄後，Agent 會重新計時 60 秒。若這段期間沒有重複發生，下一筆錯誤就會立即寫入。關閉日誌時，Agent 會寫入尚未記錄的重複錯誤。

例如，同一錯誤在一分鐘內發生三次，會產生兩筆記錄，`count` 分別為 1 和 2。只要時間戳記不同，Hub 就會計入兩筆記錄，發生次數合計為三次。

使用機器的 Bearer 憑證呼叫 `POST /api/v1/machines/{id}/errors`。路徑和記錄中的機器 ID 必須與憑證相符。省略記錄中的機器 ID 時，Hub 會自動填入。每批傳送一個 JSON 陣列，最多 200 筆，總大小上限為 256 KiB。

每筆記錄都必須提供 RFC3339 時間戳記 `ts`、非空的 `component` 和 `code`，以及最多 128 位元組的 `fingerprint`。`level` 必須是 `warn` 或 `error`，`count` 必須介於 1 到 1,000,000。指紋留空或只有空白字元都視為未填。有效指紋前後的空白也計入位元組數。

若解碼後的記錄有欄位不符合規則，Hub 會拒收整批並回傳 HTTP 400 和 `INVALID_RECORD`。訊息指出第一筆有問題的記錄在陣列中的位置（從 1 起算）和須修正的欄位，不含任何上傳值。請修正欄位後重新傳送整批。

```json
{"code":"INVALID_RECORD","message":"Record 2: fingerprint must be 1 to 128 bytes."}
```

Hub 依接收時間計算過去一小時內每台機器的新增記錄數，所有元件合計上限為 240 筆。接收時間精確到秒。Hub 按陣列順序處理，每筆只占一個名額，與 `count` 無關。即使已達上限，Hub 仍會忽略已儲存的 `(machine_id, fingerprint, ts)` 組合。

上傳成功時會回傳三個計數，例如 `{"inserted":1,"dropped":0,"limited":2}`。

- `inserted` 是新增的記錄數。
- `dropped` 是遮蔽中繼資料、訊息和巢狀內容後仍有可辨識的機密資訊或格式不符而捨棄的記錄數。
- `limited` 是因機器達到上限而未儲存的記錄數。每次重送仍未儲存且超過上限的記錄都會再次計入。

## 讀取

以下三個端點均需 `errors:read` 權杖。`since` 是包含起點的 RFC3339 時間戳記，預設為 30 天前。

- `GET /api/v1/errors?since=&component=&machine=&limit=` 依記錄時間由新到舊列出記錄。元件和機器須完全符合篩選值。預設回傳 200 筆，接受 1 到 1,000 筆。
- `GET /api/v1/errors/top?since=` 依發生總次數由多到少列出最多 200 組指紋。每組包含 `fingerprint`、`first_seen`、`last_seen`、`count` 和機器數 `machines`。總次數是指定期間內已儲存記錄的 `count` 總和。
- `GET /api/v1/errors/limits?since=` 按機器和 UTC 接收時段列出達到上限的記錄。每列代表一小時，只列出開始時間不早於 `since` 的時段，依時間由新到舊，再依機器 ID 排序。沒有符合的記錄時回傳 `[]`。

Hub 先檢查憑證，再驗證查詢。每個參數只能用一次，空值採預設值。未知或重複的參數、錯誤的查詢編碼都會收到 HTTP 400、`INVALID_QUERY` 和可用的參數名稱。時間戳記無效時回傳 `INVALID_SINCE`，筆數無效時回傳 `INVALID_LIMIT`。每台機器在每個 UTC 小時首次達到上限而遭拒收時，Hub 會記下機器 ID 和時段。

## 儲存與保留

錯誤記錄存放在 `<Hub 資料庫路徑>.errors.sqlite`，有獨立的 WAL。Hub 會在同一筆交易中寫入整批記錄，再回覆上傳結果。備份錯誤記錄時，請一併保存此檔案和 SQLite WAL 狀態。

Hub 自動清除接收時間超過 30 天的記錄，以及超過 30 天的 UTC 每小時統計。清除日誌只計算刪除的記錄數。`clawctl-hub prune` 和預覽只處理機隊資料庫。指紋統計只涵蓋仍保留的記錄。

[Agent 上傳程式](OPERATOR-GUIDE.md#agent-error-upload)會上傳本機的 Agent 和 BAT 日誌。[自動建立議題功能](ERROR_ISSUES.md)會讀取已儲存的記錄，將重複發生的錯誤回報至 GitHub。這兩項 Hub 功能預設都關閉，須分別啟用。

## 操作員查詢

啟用收集後，具有 `view` 權限的操作員可開啟「報告 → 錯誤記錄」(`/reports/errors`)，選取指紋後開啟 `/reports/errors/records`。連結會保留經 URL 編碼的完整指紋。機器頁面上的 24 小時計數會連到該機器的報告。關閉收集時，兩個頁面都回傳 HTTP 200 並顯示啟用步驟，操作員 API 則回傳 HTTP 404 和 `error_records_off`。請設定 `ERROR_INGEST_ENABLED=1` 並重新啟動 Hub。裝置會在下次回報時，傳送停用期間保留的錯誤記錄。

| 操作員 GET | `clawctl-hub report errors` 子命令 | 結果 |
| --- | --- | --- |
| `/v1/operator/error-records/summary` | `top` | 依發生總次數排序，再依指紋排序。每列包含記錄數、機器數、首次和最後接收時間，以及最近一筆記錄的預覽。超過 128 位元組的指紋保留計數、縮短的標籤和 `fingerprint_too_long=true`，省略連結和預覽。 |
| `/v1/operator/error-records/devices` | `devices` | 按機器和元件列出已儲存記錄數、發生次數和最後接收時間。 |
| `/v1/operator/error-records/limits` | `limits` | 每台機器遭拒收的記錄數、發生次數和最後受影響的 UTC 時段。 |
| `/v1/operator/error-records/records` | `show --fingerprint FINGERPRINT` | 每頁最多 50 筆，依接收時間由新到舊排列。同時收到的記錄依機器時間和機器 ID 遞減排序。摘要使用第一筆記錄作為預覽。 |

`since` 可選 `24h`（預設）、`7d` 或 `30d`，也可用 `machine` 指定機器 ID。報告依 Hub 接收時間篩選，另列機器的 `ts`。主控台以 Hub 當地時間顯示兩者和拒收時段的起點。接收時間和拒收時段起點都顯示到秒。`component` 可用於摘要、機器和記錄清單，須完全符合元件名稱。拒收統計涵蓋所有元件，計入與查詢期間重疊的每個 UTC 小時，包括起點所在的整個小時。

回應的 `rows` 列出結果。摘要和機器清單各回傳最多 200 列，還有其他群組時會設定 `more`。查詢記錄清單時，請提供完整的 `fingerprint`，至少含一個非空白字元且不超過 128 位元組。將 `next_cursor` 傳回為 `cursor`，並保留相同的指紋和篩選條件，即可接續原本的查詢期間。

CLI 沿用 `report software` 的 Hub 探索方式和 `--hub-url` 選項。使用 `--since`、`--machine`、`--component` 和 `--cursor` 指定對應參數。使用 `--json` 取得操作員 API 的回應。記錄採分頁顯示，無法整份匯出。

若表格顯示的指紋與原值不同，或指紋開頭或結尾有空白字元，`top` 會在表格下方列出指令。貼上該指令即可保留完整指紋和已指定的 `--since`、`--machine`、`--component` 篩選條件。例如，若指紋以空格結尾，可執行 `clawctl-hub report errors show --fingerprint-encoded test%20spaces%20`。

`--fingerprint` 和 `--fingerprint-encoded` 只能擇一使用。編碼時，除了 `A–Z a–z 0–9 . _ ~ -` 以外，每個 UTF-8 位元組都用 `%XX` 表示。空格為 `%20`，加號為 `%2B`。位元組上限以解碼後的指紋為準。

### 重新開啟記錄清單

下列情況會收到 HTTP 400 和 `BAD_REQUEST`。表中列出 API 和 CLI 的原文。

| 情況 | API 訊息 | CLI 訊息 |
| --- | --- | --- |
| 缺少指紋或指紋只有空白 | Set fingerprint to list records. | Use --fingerprint to select error records. |
| 指紋超過 128 位元組 | Set fingerprint to at most 128 bytes. | Set --fingerprint to at most 128 bytes. |
| 游標為空、無法解碼、與篩選條件不符，或開啟第一頁後已超過 30 天 | This cursor is not valid for these filters. Remove cursor to start from the first page. | This cursor is not valid for these filters. Run the command again without --cursor. |

在主控台選取「開啟第一頁」會移除無效的游標，並保留指紋、期間、機器和元件。若指紋無效或連結格式錯誤，請選取「返回錯誤記錄」，到 `/reports/errors` 重新選取指紋。

### 記錄顯示

版本為空時，主控台會顯示「未回報版本」，CLI 會顯示「Version not reported」。相關資訊為空、`null` 或 `{}` 時，主控台會顯示「未提供相關資訊」，CLI 會顯示「No context supplied」。API 和 `--json` 保留原值。

顯示文字以 `truncated` 標記是否截短。標籤、首行預覽和多行訊息上限分別為 256、512 和 4,096 位元組。相關資訊最多保留六層、64 個項目和編碼後 8,192 位元組，每個鍵或字串最多 1,024 位元組。`context_truncated` 表示相關資訊已截短。機器狀態為 `active`、`retired` 或 `unknown`。未知的機器會顯示 ID。
