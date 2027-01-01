# 資產總帳 — 原始碼

電腦版和網站版共用一份介面（`www/index.html`）和一個 Go 程式（`pc/`），行情都由程式代抓 Yahoo Finance：

| 版本 | 包裝 | 資料存在 |
|---|---|---|
| 電腦可攜版（Windows / macOS / Linux） | 單一執行檔，內嵌介面 | 執行檔旁的 `data/` |
| 網站版（Oracle VM） | 同一個執行檔的網站模式（`pc/web.go`），Google 登入、多人各自一份資料 | `/var/lib/assetledger` |

資料檔 `portfolio_data.json` 格式相同，用「設定 → 匯出／匯入 JSON」互通。

## 編譯

需要 Go 1.24.7 以上。改過介面也要從頭執行，重新放進 `www`：

```bash
cd pc
rm -rf www && cp -r ../www www

# 電腦版 → AssetLedger-PC/
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o AssetLedger.exe .
GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o ledger-arm64 .      # AssetLedger.app/Contents/MacOS/
GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o ledger-amd64 .      # 同上
GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o AssetLedger-linux .

# 網站版 → web/assetledger/（Oracle A1 是 ARM64）
GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o assetledger-linux-arm64 .
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o assetledger-linux-amd64 .
```

- Windows 圖示與版本資訊在 `rsrc_windows_amd64.syso`，由 `res.rc` 用 `llvm-windres --target=pe-x86-64 -O coff` 產生。
- `web/` 裡的 `install.sh`、`ledgerctl`、`README.txt` 也要複製到 `web/assetledger/`。部署方式看專案首頁的 [`README.md`](../README.md)。

## 執行選項

| 項目 | 說明 |
|---|---|
| `browser.txt`（程式旁）或 `LEDGER_BROWSER` | 指定瀏覽器：chrome、edge、brave、default 或完整路徑。預設 Chrome → Edge → Brave |
| `LEDGER_DATA_DIR` | 指定資料夾 |
| `LEDGER_NO_BROWSER=1` | 不自動開視窗 |
