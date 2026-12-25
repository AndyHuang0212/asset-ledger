資產總帳 — 網站版（Oracle VM）

完整步驟請看 https://github.com/AndyHuang0212/asset-ledger 的 README.md「網站版」章節。
搭配 Oracle VM 管理工具（oracle-vm）時，這是 vm 的「網站程式」：資料夾名稱 assetledger 就是網站名稱，裡面的 install.sh 負責安裝和更新。簡要：

1. DuckDNS 建子網域，current ip 設成 VM 的公用 IP
2. Oracle 安全清單新增 TCP 80、443 兩條輸入規則
3. Google Cloud 建「網頁應用程式」OAuth 用戶端，
   重新導向 URI：https://你的子網域.duckdns.org/auth/callback，然後發布應用程式
4. 把這個 assetledger 資料夾放進隨身碟上 vm.bat 旁邊的 web 資料夾（web\assetledger），
   點兩下 vm.bat 選 4，它會先傳到 VM 的 ~/web-inbox，再放進 ~/web/assetledger
5. 開 vm 按 w → assetledger（尚未安裝）：輸入網域、用戶端 ID、密鑰、可以登入的 Gmail（輸入 * 開放所有人）
6. 開 https://你的子網域.duckdns.org 用 Google 登入

管理：vm 按 w → assetledger（帳號、開放／白名單、封鎖、備份、還原、更新）
      指令版：sudo ledgerctl help
位置：安裝檔 ~/web/assetledger，程式 /var/www/assetledger，資料 /var/lib/assetledger，
      設定 /etc/assetledger（含密鑰，只有 root 能讀）
備份：每天台灣時間 04:30 自動備份到 /var/backups/assetledger（只有 root 能讀，保留 14 天）
更新：新版 assetledger 資料夾放回 web\assetledger，vm.bat 選 4，會自動更新並沿用設定

不使用 oracle-vm 時：把整個資料夾上傳到 VM，在資料夾裡執行 sudo bash install.sh（更新加 --update）
