# 資產總帳 — 原始碼

一份介面（`www/index.html`），兩種包裝：

| 版本 | 包裝 | 資料存在 | 行情 |
|---|---|---|---|
| 電腦可攜版（Windows / macOS / Linux） | `pc/`：Go 單一執行檔，內嵌介面 | 執行檔旁的 `data/` | 程式代抓 Yahoo Finance |
| 網站版（Oracle VM） | `pc/web.go`：同一個執行檔的網站模式，Google 登入、多人各自一份資料 | `/var/lib/assetledger` | 同上 |

---

## 電腦可攜版（`pc/`）

需要 Go 1.24.7 以上（`go.mod` 的要求）：

```bash
cd pc
rm -rf www && cp -r ../www www          # 介面改過後重新放進來
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o AssetLedger.exe .
GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o ledger-arm64 .
GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o ledger-amd64 .
GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o AssetLedger-linux .
```

Windows 圖示與版本資訊在 `rsrc_windows_amd64.syso`（由 `res.rc` 用 `llvm-windres --target=pe-x86-64 -O coff` 產生）。

瀏覽器：預設 Chrome → Edge → Brave；可用程式旁的 `browser.txt`（chrome / edge / brave / default / 完整路徑）或環境變數 `LEDGER_BROWSER` 指定。

環境變數：`LEDGER_DATA_DIR` 指定資料夾、`LEDGER_NO_BROWSER=1` 不自動開視窗。

---

## 網站版（`web/`）

Oracle VM 是 ARM64，要編譯 linux/arm64：

```bash
cd pc
rm -rf www && cp -r ../www www
GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o assetledger-linux-arm64 .
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o assetledger-linux-amd64 .
```

把兩個執行檔連同 `web/` 裡的 `install.sh`、`ledgerctl`、`README.txt` 放進同一個資料夾 `assetledger`，
也就是專案裡的 `web/assetledger`。部署時放到 oracle-vm 的 `vm.bat` 旁邊的 `web\assetledger`，用 `vm.bat` 選 4 上傳並安裝。
詳細步驟看 `web/README.txt` 和專案首頁的 [`README.md`](../README.md)。

---

## 修改介面

兩個版本共用 `www/index.html`。改完後照上面的步驟重新複製 `www` 並編譯，網站版再用 `vm.bat` 選 4 更新。

## 資料格式

`portfolio_data.json` 是一般 JSON，電腦版與網站版完全相同，用「設定 → 匯出／匯入 JSON」互通。
