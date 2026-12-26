# 資產總帳 (Asset Ledger)

繁體中文 | [English](README.en.md)

記錄股票、加密貨幣與現金的記帳工具，行情來自 Yahoo Finance。有電腦可攜版和網站版，兩者資料格式相同。

> 文件中的 `203.0.113.10`、`my-ledger.example.com` 都是範例，請換成你自己的 IP 和網域。

## 目錄

- [包含的檔案](#包含的檔案)
- [電腦版](#電腦版)
- [網站版](#網站版)
- [搬移資料](#搬移資料)
- [自行編譯](#自行編譯)
- [疑難排解](#疑難排解)
- [安全注意事項](#安全注意事項)
- [授權](#授權)
- [第三方軟體](#第三方軟體)

## 包含的檔案

| 資料夾 | 用途 |
|---|---|
| `AssetLedger-PC/` | 電腦可攜版（Windows / macOS / Linux） |
| `web/assetledger/` | 網站版安裝檔（Linux ARM64 / x86-64） |
| `AssetLedger-source/` | 原始碼與編譯方式 |

## 電腦版

1. 把 `AssetLedger-PC/` 複製到電腦或隨身碟，不用安裝。
2. 開啟對應系統的程式：

| 系統 | 程式 |
|---|---|
| Windows | `AssetLedger.exe` |
| macOS | `AssetLedger.app` |
| Linux | `AssetLedger-linux` |

資料存在程式旁邊的 `data/` 資料夾，備份時複製它就好。瀏覽器選擇、macOS 與 Windows 第一次開啟的處理方式，請看 [`AssetLedger-PC/README.txt`](AssetLedger-PC/README.txt)。

## 網站版

用 Google 帳號登入，每個人的資料分開存放。需要一台 Ubuntu 22.04 / 24.04 的 VM。

### 事前準備

1. 準備網域，例如到 [DuckDNS](https://www.duckdns.org) 申請子網域，指向 VM 的公用 IP。
2. 開放 TCP 80、443（Oracle Cloud 要在安全清單新增輸入規則）。
3. 在 [Google Cloud Console](https://console.cloud.google.com) 建立專案，設定 Google Auth Platform，使用者類型選「外部」並發布應用程式；不需要上傳標誌。
4. 建立「網頁應用程式」用戶端，重新導向 URI 填 `https://my-ledger.example.com/auth/callback`（換成你的網域）。

| Google 欄位 | 填入 |
|---|---|
| 應用程式首頁 | `https://my-ledger.example.com/login` |
| 隱私權政策 | `https://my-ledger.example.com/privacy` |
| 服務條款 | `https://my-ledger.example.com/terms` |
| 已授權網域 | `my-ledger.example.com` |
| 重新導向 URI | `https://my-ledger.example.com/auth/callback` |

### 安裝：搭配 Oracle VM 管理工具

使用 [oracle-vm](https://github.com/AndyHuang0212/oracle-vm) 時：

1. 把 `web/assetledger` 資料夾放到 `vm.bat` 旁邊的 `web/assetledger`。
2. 執行 `vm.bat` 選 `4` 上傳。
3. 在 `vm` 按 `w` → assetledger，輸入網域、用戶端 ID、密鑰，以及可以登入的 Gmail。

### 安裝：單獨使用

把 `web/assetledger` 整個資料夾上傳到 VM，在資料夾裡執行：

```bash
sudo bash install.sh
```

腳本會安裝 Caddy、申請 HTTPS 憑證、建立服務與每日備份。

### 管理與更新

可登入的 Gmail 填 `*` 會開放給所有 Google 帳號，請確定需要再使用。

| 項目 | 說明 |
|---|---|
| 管理 | `vm` 按 `w` → assetledger，或 `sudo ledgerctl help`：帳號清單、開放／白名單、封鎖、備份、還原 |
| 更新 | 上傳新版資料夾後執行 `sudo bash install.sh --update`（oracle-vm 使用者用 `vm.bat` 選 `4` 即可） |
| 重新設定 | `sudo bash install.sh --reconfigure` |
| 備份 | 每天台灣時間 04:30 備份到 `/var/backups/assetledger`，保留 14 天 |
| 資料與設定 | `/var/lib/assetledger`、`/etc/assetledger`（含密鑰） |

## 搬移資料

在一邊用「設定 → 匯出 JSON」，到另一邊用「設定 → 匯入 JSON」。匯入會取代該處目前的資料。

## 自行編譯

需要 Go 1.24.7 以上，步驟看 [`AssetLedger-source/README.md`](AssetLedger-source/README.md)。

## 疑難排解

| 狀況 | 處理 |
|---|---|
| 登入出現 `redirect_uri_mismatch` | Google 用戶端的重新導向 URI 要和網站完全一致；改完等幾分鐘 |
| 網站打不開 | 確認網域指向 VM、80 和 443 已開放，再看 `sudo ledgerctl help` 的狀態與記錄指令 |
| 價格沒更新 | 確認網路連線；行情抓不到時會顯示最後一次的價格 |
| 出現「資料讀取失敗」 | 電腦版請看 `AssetLedger-PC/README.txt` 的說明 |

## 安全注意事項

- 不要公開 Google 用戶端密鑰或 DuckDNS token；外流就立刻重設。
- 不要提交 `data/`、匯出的 JSON 或任何密鑰。`.gitignore` 已排除常見檔名，提交前仍請檢查 `git status`。

## 授權

本專案的程式以 [MIT License](LICENSE) 授權；下列第三方軟體依各自的授權條款。

## 第三方軟體

- [Chart.js](https://www.chartjs.org)：MIT License。
- [JetBrains Mono](https://www.jetbrains.com/lp/mono/)：SIL Open Font License 1.1。

本專案與 Google、Yahoo、Oracle 無關。
