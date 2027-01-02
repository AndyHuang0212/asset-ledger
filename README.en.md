# Asset Ledger (資產總帳)

[繁體中文](README.md) | English

A tool for everyday bookkeeping and for tracking investments such as stocks and cryptocurrencies, with market data from Yahoo Finance. It comes as a portable desktop version and a web version, and both use the same data format.

> `my-ledger.example.com` is an example; replace it with your own domain. The interface is in Traditional Chinese, so on-screen labels are shown in parentheses.

## Features

Bookkeeping and investments are two separate sections, each with its own total assets, statistics, and charts. Switch between them with 記帳 (Bookkeeping) / 投資 (Investments) at the top.

| Section | What it covers |
|---|---|
| Bookkeeping (記帳) | Income, expenses, transfers (with optional fees), custom categories; weekly / monthly / yearly analysis: income and expense trend, category breakdown, comparison with the previous period, net worth trend |
| Investments (投資) | Portfolios, trades, dividends, splits, currency exchange, profit and loss, charts |

- Account types include cash, bank, credit card, e-wallet, money owed to you, and money you owe, plus brokerage and exchange accounts under Investments. Money lent or owed can be recorded in either section. You can pick an icon for each account, and balances can be negative.
- Accounts marked "Exclude from total assets" (不計入總資產) are still recorded but are left out of totals and trends.
- Transfers do not count as income or expenses. Record card purchases as expenses and card payments as transfers, so nothing is counted twice. For other cases, see Settings → 記帳怎麼記.
- Updating from v1.0: existing accounts stay under Investments. To move an everyday account, edit it (編輯) and change its section to 生活記帳.

## What's Included

| Folder | Purpose |
|---|---|
| `AssetLedger-PC/` | Portable desktop version (Windows / macOS / Linux) |
| `web/assetledger/` | Web version installer files (Linux ARM64 / x86-64) |
| `AssetLedger-source/` | Source code; build steps are in its [`README.md`](AssetLedger-source/README.md) (in Chinese) |

## Desktop Version

Copy `AssetLedger-PC/` to your computer or a USB drive. No installation is needed: just open `AssetLedger.exe` (Windows), `AssetLedger.app` (macOS), or `AssetLedger-linux` (Linux).

Data is stored in the `data/` folder next to the program, so copying that folder is all you need to do for a backup. For browser selection and how to open the app for the first time on macOS and Windows, see [`AssetLedger-PC/README.txt`](AssetLedger-PC/README.txt) (in Chinese).

## Web Version

Users sign in with a Google account, and each person's data is stored separately. You need a VM running Ubuntu 22.04 / 24.04.

### Prerequisites

1. Get a domain, for example a subdomain from [DuckDNS](https://www.duckdns.org), and point it to the VM's public IP.
2. Open TCP ports 80 and 443 (on Oracle Cloud, add ingress rules to the security list).
3. Create a project in the [Google Cloud Console](https://console.cloud.google.com) and set up Google Auth Platform. Choose "External" as the user type and publish the app. You do not need to upload a logo.
4. Create a "Web application" client and fill in the fields as follows.

| Google field | Value |
|---|---|
| Application home page | `https://my-ledger.example.com/login` |
| Privacy policy | `https://my-ledger.example.com/privacy` |
| Terms of service | `https://my-ledger.example.com/terms` |
| Authorized domain | `my-ledger.example.com` |
| Redirect URI | `https://my-ledger.example.com/auth/callback` |

### Installation

With the [oracle-vm](https://github.com/AndyHuang0212/oracle-vm) management tool:

1. Place the `web/assetledger` folder at `web/assetledger` next to `vm.bat`.
2. Run `vm.bat` and choose `4` to upload.
3. In `vm`, press `w` → assetledger, then enter the domain, client ID, client secret, and the Gmail addresses allowed to sign in (`*` opens the site to all Google accounts, so use it only if you really need to).

Standalone: upload the entire `web/assetledger` folder to the VM, then run this inside the folder:

```bash
sudo bash install.sh
```

The script installs Caddy, obtains an HTTPS certificate, and sets up the service and daily backups.

### Management and Updates

| Item | Description |
|---|---|
| Manage | In `vm`, press `w` → assetledger, or run `sudo ledgerctl help`: account list, open access / allowlist, blocking, backup, restore |
| Update | Upload the new version of the folder, then run `sudo bash install.sh --update` (oracle-vm users can just choose `4` in `vm.bat`) |
| Reconfigure | `sudo bash install.sh --reconfigure` |
| Backups | Daily at 04:30 Taiwan time (UTC+8) to `/var/backups/assetledger`, kept for 14 days |
| Data and settings | `/var/lib/assetledger`, `/etc/assetledger` (contains secrets) |

## Moving Your Data

On one side, use Settings → Export JSON (設定 → 匯出 JSON). On the other, use Settings → Import JSON (設定 → 匯入 JSON). Importing replaces the data currently stored there. Update both sides to v1.1.0 or later first: older versions do not recognize bookkeeping data and will lose it on import.

## Troubleshooting

| Problem | Solution |
|---|---|
| `redirect_uri_mismatch` when signing in | The redirect URI in the Google client must match the site exactly. Wait a few minutes after changing it |
| The site won't open | Check that the domain points to the VM and that ports 80 and 443 are open, then use the status and log commands listed by `sudo ledgerctl help` |
| Prices aren't updating | Check your network connection. When market data can't be fetched, the last known price is shown |
| "This screen is an old version" (這個畫面是舊版) appears when saving | Reload the page; for the desktop version, update the program |
| "Failed to read data" (資料讀取失敗) appears | For the desktop version, see `AssetLedger-PC/README.txt` |

## Security Notes

- Never publish your Google client secret or DuckDNS token. If either leaks, reset it immediately.
- Do not commit `data/`, exported JSON files, or any secrets. `.gitignore` already excludes common file names, but still check `git status` before committing.

## License

The code in this project is licensed under the [MIT License](LICENSE). Third-party software is subject to its own terms:

- [Chart.js](https://www.chartjs.org): MIT License.
- [JetBrains Mono](https://www.jetbrains.com/lp/mono/): SIL Open Font License 1.1.

This project is not affiliated with Google, Yahoo, or Oracle.
