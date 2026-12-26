# Asset Ledger (資產總帳)

[繁體中文](README.md) | English

A bookkeeping tool for tracking stocks, cryptocurrencies, and cash, with market data from Yahoo Finance. It comes as a portable desktop version and a web version, and both use the same data format.

> `203.0.113.10` and `my-ledger.example.com` in this document are examples. Replace them with your own IP and domain.
>
> The app's interface is in Traditional Chinese. Where this document refers to an on-screen label, the original text is shown in parentheses.

## Table of Contents

- [What's Included](#whats-included)
- [Desktop Version](#desktop-version)
- [Web Version](#web-version)
- [Moving Your Data](#moving-your-data)
- [Building from Source](#building-from-source)
- [Troubleshooting](#troubleshooting)
- [Security Notes](#security-notes)
- [License](#license)
- [Third-Party Software](#third-party-software)

## What's Included

| Folder | Purpose |
|---|---|
| `AssetLedger-PC/` | Portable desktop version (Windows / macOS / Linux) |
| `web/assetledger/` | Web version installer files (Linux ARM64 / x86-64) |
| `AssetLedger-source/` | Source code and build instructions |

## Desktop Version

1. Copy `AssetLedger-PC/` to your computer or a USB drive. No installation is needed.
2. Open the program for your system:

| System | Program |
|---|---|
| Windows | `AssetLedger.exe` |
| macOS | `AssetLedger.app` |
| Linux | `AssetLedger-linux` |

Data is stored in the `data/` folder next to the program, so copying that folder is all you need to do for a backup. For browser selection and how to open the app for the first time on macOS and Windows, see [`AssetLedger-PC/README.txt`](AssetLedger-PC/README.txt) (in Chinese).

## Web Version

Users sign in with a Google account, and each person's data is stored separately. You need a VM running Ubuntu 22.04 / 24.04.

### Prerequisites

1. Get a domain, for example a subdomain from [DuckDNS](https://www.duckdns.org), and point it to the VM's public IP.
2. Open TCP ports 80 and 443 (on Oracle Cloud, add ingress rules to the security list).
3. Create a project in the [Google Cloud Console](https://console.cloud.google.com) and set up Google Auth Platform. Choose "External" as the user type and publish the app. You do not need to upload a logo.
4. Create a "Web application" client and set the redirect URI to `https://my-ledger.example.com/auth/callback` (replace with your domain).

| Google field | Value |
|---|---|
| Application home page | `https://my-ledger.example.com/login` |
| Privacy policy | `https://my-ledger.example.com/privacy` |
| Terms of service | `https://my-ledger.example.com/terms` |
| Authorized domain | `my-ledger.example.com` |
| Redirect URI | `https://my-ledger.example.com/auth/callback` |

### Installation: With the Oracle VM Management Tool

If you use [oracle-vm](https://github.com/AndyHuang0212/oracle-vm):

1. Place the `web/assetledger` folder at `web/assetledger` next to `vm.bat`.
2. Run `vm.bat` and choose `4` to upload.
3. In `vm`, press `w` → assetledger, then enter the domain, client ID, client secret, and the Gmail addresses allowed to sign in.

### Installation: Standalone

Upload the entire `web/assetledger` folder to the VM, then run this inside the folder:

```bash
sudo bash install.sh
```

The script installs Caddy, obtains an HTTPS certificate, and sets up the service and daily backups.

### Management and Updates

Entering `*` for the allowed Gmail addresses opens the site to all Google accounts. Make sure you really need this before using it.

| Item | Description |
|---|---|
| Manage | In `vm`, press `w` → assetledger, or run `sudo ledgerctl help`: account list, open access / allowlist, blocking, backup, restore |
| Update | Upload the new version of the folder, then run `sudo bash install.sh --update` (oracle-vm users can just choose `4` in `vm.bat`) |
| Reconfigure | `sudo bash install.sh --reconfigure` |
| Backups | Daily at 04:30 Taiwan time (UTC+8) to `/var/backups/assetledger`, kept for 14 days |
| Data and settings | `/var/lib/assetledger`, `/etc/assetledger` (contains secrets) |

## Moving Your Data

On one side, use Settings → Export JSON (設定 → 匯出 JSON). On the other, use Settings → Import JSON (設定 → 匯入 JSON). Importing replaces the data currently stored there.

## Building from Source

Requires Go 1.24.7 or later. For the steps, see [`AssetLedger-source/README.md`](AssetLedger-source/README.md) (in Chinese).

## Troubleshooting

| Problem | Solution |
|---|---|
| `redirect_uri_mismatch` when signing in | The redirect URI in the Google client must match the site exactly. Wait a few minutes after changing it |
| The site won't open | Check that the domain points to the VM and that ports 80 and 443 are open, then use the status and log commands listed by `sudo ledgerctl help` |
| Prices aren't updating | Check your network connection. When market data can't be fetched, the last known price is shown |
| "Failed to read data" (資料讀取失敗) appears | For the desktop version, see `AssetLedger-PC/README.txt` |

## Security Notes

- Never publish your Google client secret or DuckDNS token. If either leaks, reset it immediately.
- Do not commit `data/`, exported JSON files, or any secrets. `.gitignore` already excludes common file names, but still check `git status` before committing.

## License

The code in this project is licensed under the [MIT License](LICENSE). The third-party software listed below is subject to its own license terms.

## Third-Party Software

- [Chart.js](https://www.chartjs.org): MIT License.
- [JetBrains Mono](https://www.jetbrains.com/lp/mono/): SIL Open Font License 1.1.

This project is not affiliated with Google, Yahoo, or Oracle.
