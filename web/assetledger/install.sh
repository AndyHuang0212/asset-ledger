#!/usr/bin/env bash
# 資產總帳 — 網站版安裝／更新腳本（Ubuntu 22.04 / 24.04，ARM 或 x86）
#
#   sudo bash install.sh                 安裝；已經裝過時會問要不要沿用設定
#   sudo bash install.sh --update        只更新程式，沿用現有設定（不問任何問題）
#   sudo bash install.sh --reconfigure   重新輸入網域、Google 用戶端與可登入的帳號
#
# 符合 vm 的「網站程式」規格：資料夾名稱 assetledger = 網站名稱，vm 按 w 安裝、更新、管理。

set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
APP_DIR=/var/www/assetledger
ETC_DIR=/etc/assetledger
DATA_DIR=/var/lib/assetledger
ENV_FILE=$ETC_DIR/ledger.env
ALLOW_FILE=$ETC_DIR/allowed_emails.txt
SVC_USER=assetledger
PORT=8780
BACKUP_DIR=/var/backups/assetledger

c_ok()   { printf '\033[32m✔ %s\033[0m\n' "$*"; }
c_warn() { printf '\033[33m! %s\033[0m\n' "$*"; }
c_err()  { printf '\033[31m✘ %s\033[0m\n' "$*" >&2; }
step()   { printf '\n\033[1m== %s\033[0m\n' "$*"; }
# 讀一行輸入，去掉貼上時夾帶的 \r 與前後空白
ask() {
  local p="$1" d="${2:-}" v=""
  if [ -n "$d" ]; then read -r -p "$p [$d]: " v || true; else read -r -p "$p: " v || true; fi
  v=$(printf '%s' "$v" | tr -d '\r' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')
  printf '%s' "${v:-$d}"
}
valid_email() { [[ "$1" =~ ^[^@[:space:]]+@[^@[:space:]]+\.[a-z]{2,}$ ]]; }

MODE=ask
case "${1:-}" in
  "") ;;
  --update) MODE=update ;;
  --reconfigure) MODE=reconfigure ;;
  *) c_err "不認得的參數：$1（可用 --update 或 --reconfigure）"; exit 1 ;;
esac
[ "$(id -u)" -eq 0 ] || { c_err "請用 sudo 執行：sudo bash install.sh"; exit 1; }

case "$(uname -m)" in
  aarch64|arm64) BIN="$HERE/assetledger-linux-arm64" ;;
  x86_64|amd64)  BIN="$HERE/assetledger-linux-amd64" ;;
  *) c_err "不支援的 CPU 架構：$(uname -m)"; exit 1 ;;
esac
[ -f "$BIN" ] || { c_err "找不到 $BIN，請確認整個資料夾都上傳了"; exit 1; }

# ---------------------------------------------------------------- 設定
step "1/7 設定"
FRESH=1
PUBLIC_URL=""
if [ -f "$ENV_FILE" ]; then
  # 只讀需要的值，不把設定檔當成指令執行
  PUBLIC_URL=$(grep -m1 '^PUBLIC_URL=' "$ENV_FILE" | cut -d= -f2- | tr -d '\r ' || true)
fi
if [ -n "$PUBLIC_URL" ]; then
  echo "現有設定：$PUBLIC_URL"
  case $MODE in
    update) FRESH=0 ;;
    reconfigure) FRESH=1 ;;
    *) case "$(ask '沿用現有設定（只更新程式）？Y/n' Y)" in [nN]*) FRESH=1 ;; *) FRESH=0 ;; esac ;;
  esac
elif [ $MODE = update ]; then
  c_err "還沒安裝過，沒有設定可以沿用：請先執行 sudo bash install.sh"; exit 1
fi

if [ $FRESH -eq 1 ]; then
  echo "安裝前要先準備好："
  echo "  1. DuckDNS 子網域指向這台 VM 的公用 IP"
  echo "  2. Oracle 安全清單開 TCP 80、443"
  echo "  3. Google OAuth 用戶端 ID 與密鑰（重新導向 URI：https://你的網域/auth/callback）"
  echo "（在 PowerShell 視窗貼上：按滑鼠右鍵；沒準備好按 Ctrl+C 離開）"
  while :; do
    DOMAIN=$(ask "你的網域，例如 my-ledger.example.com")
    DOMAIN=${DOMAIN#https://}; DOMAIN=${DOMAIN#http://}; DOMAIN=${DOMAIN%%/*}; DOMAIN=$(printf '%s' "$DOMAIN" | tr 'A-Z' 'a-z' | tr -d ' ')
    [[ "$DOMAIN" =~ ^[a-z0-9.-]+\.[a-z]{2,}$ ]] && break
    c_warn "網域格式不對，再輸入一次"
  done
  while :; do
    CID=$(ask "Google 用戶端 ID（結尾是 .apps.googleusercontent.com）" | tr -d ' ')
    [[ "$CID" =~ ^[A-Za-z0-9._-]+\.apps\.googleusercontent\.com$ ]] && break
    c_warn "看起來不是用戶端 ID，再貼一次"
  done
  while :; do
    read -r -s -p "Google 用戶端密鑰（輸入時不會顯示）: " CSECRET || true; echo
    CSECRET=$(printf '%s' "$CSECRET" | tr -d '\r ')
    [[ "$CSECRET" =~ ^[A-Za-z0-9._~-]{10,}$ ]] && break
    c_warn "密鑰格式不對（應該像 GOCSPX-xxxx），再貼一次"
  done
  while :; do
    RAW=$(ask "可以登入的 Gmail（多個用空白或逗號分開；輸入 * 開放所有 Google 帳號）")
    EMAILS=""; BAD=""
    set -f   # 輸入 * 時不要被展開成檔名
    for e in $(printf '%s' "$RAW" | tr 'A-Z,;' 'a-z  '); do
      if [ "$e" = "*" ] || valid_email "$e"; then EMAILS="$EMAILS $e"; else BAD="$BAD $e"; fi
    done
    set +f
    [ -n "$BAD" ] && c_warn "這些不是有效的 Email，已略過：$BAD"
    [ -n "$EMAILS" ] && break
    c_warn "至少要輸入一個 Gmail，或輸入 *"
  done
  PUBLIC_URL="https://$DOMAIN"
fi
DOMAIN=${PUBLIC_URL#https://}
# 別的網站（vm 新增的）已經用這個網域的話，Caddy 會拒絕整份設定、所有網站都停掉
OTHER=$(grep -lE "^[[:space:]]*(https?://)?${DOMAIN//./\\.}([[:space:],{]|$)" /etc/caddy/*.caddy 2>/dev/null | grep -v '/assetledger\.caddy$' || true)
[ -z "$OTHER" ] || { c_err "$DOMAIN 已經被 $OTHER 使用，請換一個網域"; exit 1; }

# ---------------------------------------------------------------- 檢查網域
step "2/7 檢查網域是否指向這台 VM"
MYIP=$(curl -fsS --max-time 8 https://api.ipify.org || true)
DNSIP=$(getent ahostsv4 "$DOMAIN" | awk 'NR==1{print $1}' || true)
echo "這台 VM 的公用 IP：${MYIP:-（查不到）}"
echo "$DOMAIN 指向：${DNSIP:-（查不到）}"
if [ -n "$MYIP" ] && [ "$MYIP" = "$DNSIP" ]; then c_ok "網域設定正確"
else
  c_warn "網域沒有指向這台 VM，HTTPS 憑證會申請失敗。"
  c_warn "請到 duckdns.org 把 current ip 改成 ${MYIP:-VM 的公用 IP} 再按 update ip。"
  if [ $MODE != update ]; then
    case "$(ask '仍要繼續安裝？y/N' N)" in [yY]*) ;; *) exit 1 ;; esac
  fi
fi

# ---------------------------------------------------------------- 程式與帳號
step "3/7 安裝程式"
id "$SVC_USER" >/dev/null 2>&1 || useradd --system --home "$DATA_DIR" --shell /usr/sbin/nologin "$SVC_USER"
install -d -m 755 "$APP_DIR"
install -d -m 700 -o "$SVC_USER" -g "$SVC_USER" "$DATA_DIR"
install -d -m 750 -o root -g "$SVC_USER" "$ETC_DIR"
systemctl stop assetledger 2>/dev/null || true
# 停掉服務後到重新啟動前若中途失敗（例如磁碟滿），把服務開回來，不要讓網站一直停著
trap 'systemctl start assetledger 2>/dev/null || true' ERR
install -m 755 "$BIN" "$APP_DIR/assetledger"
install -m 755 "$HERE/ledgerctl" /usr/local/bin/ledgerctl

if [ $FRESH -eq 1 ]; then
  # 設定檔含密鑰：只有 root 能讀（systemd 以 root 身分讀取 EnvironmentFile）
  ( umask 077
    cat > "$ENV_FILE" <<EOF
# 資產總帳網站版設定。修改後執行：sudo systemctl restart assetledger
PUBLIC_URL=$PUBLIC_URL
GOOGLE_CLIENT_ID=$CID
GOOGLE_CLIENT_SECRET=$CSECRET
LISTEN=127.0.0.1:$PORT
DATA_DIR=$DATA_DIR
ALLOWED_EMAILS_FILE=$ALLOW_FILE
EOF
  )
  if [ ! -f "$ALLOW_FILE" ]; then
    printf '%s\n' "# 可以登入資產總帳的帳號，一行一個；改完存檔約 2 秒內生效，不用重開。" \
                  "#   帳號@gmail.com    允許這個帳號" \
                  "#   *                 開放所有 Google 帳號" \
                  "#   !帳號@gmail.com   封鎖這個帳號（開放時也擋）" \
                  "# 平常用 vm 按 w 管理即可（或 sudo ledgerctl help）。" > "$ALLOW_FILE"
  fi
  [ -n "$(tail -c1 "$ALLOW_FILE")" ] && echo >> "$ALLOW_FILE"
  set -f
  for e in $EMAILS; do
    grep -qxF "$e" <(tr -d '\r' < "$ALLOW_FILE" | sed 's/[[:space:]]*$//') || echo "$e" >> "$ALLOW_FILE"
  done
  set +f
fi
chown root:root "$ENV_FILE"; chmod 600 "$ENV_FILE"
[ -f "$ALLOW_FILE" ] || : > "$ALLOW_FILE"
chown root:"$SVC_USER" "$ALLOW_FILE"; chmod 640 "$ALLOW_FILE"
c_ok "程式：$APP_DIR/assetledger"
c_ok "設定：$ENV_FILE"
if tr -d '\r' < "$ALLOW_FILE" | sed 's/#.*//;s/[[:space:]]//g' | grep -x '\*' >/dev/null; then
  c_ok "登入模式：開放所有 Google 帳號（sudo ledgerctl close 可恢復白名單）"
else
  c_ok "白名單：$ALLOW_FILE（$(tr -d '\r' < "$ALLOW_FILE" | sed 's/#.*//;s/[[:space:]]//g' | grep '@' | grep -vc '^!' || true) 個帳號）"
fi

cat > /etc/systemd/system/assetledger.service <<EOF
[Unit]
Description=AssetLedger web
After=network-online.target
Wants=network-online.target

[Service]
User=$SVC_USER
Group=$SVC_USER
EnvironmentFile=$ENV_FILE
ExecStart=$APP_DIR/assetledger web
Restart=always
RestartSec=3
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectClock=true
ProtectHostname=true
RestrictNamespaces=true
RestrictSUIDSGID=true
RestrictRealtime=true
LockPersonality=true
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
SystemCallArchitectures=native
SystemCallFilter=@system-service
ReadWritePaths=$DATA_DIR
UMask=0077
MemoryMax=300M

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable --now assetledger >/dev/null
trap - ERR
okapp=0
for i in $(seq 1 10); do
  if curl -fsS --max-time 3 "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1; then okapp=1; break; fi
  sleep 1
done
if [ $okapp -eq 1 ]; then c_ok "資產總帳服務已啟動"
else c_err "服務沒有啟動成功，最後幾行紀錄："; journalctl -u assetledger -n 20 --no-pager; exit 1; fi

# ---------------------------------------------------------------- Caddy
step "4/7 安裝 Caddy（HTTPS）"
if ! command -v caddy >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  ok=0
  apt-get install -y -q debian-keyring debian-archive-keyring apt-transport-https curl gnupg >/dev/null || true
  KEYRING=/usr/share/keyrings/caddy-stable-archive-keyring.gpg
  if curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | gpg --dearmor --yes -o "$KEYRING" \
     && chmod 644 "$KEYRING" \
     && curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' > /etc/apt/sources.list.d/caddy-stable.list \
     && chmod 644 /etc/apt/sources.list.d/caddy-stable.list \
     && apt-get update -q >/dev/null && apt-get install -y -q caddy >/dev/null; then ok=1
  else
    c_warn "Caddy 官方套件庫無法使用，改用 Ubuntu 內建的 Caddy"
    rm -f /etc/apt/sources.list.d/caddy-stable.list "$KEYRING"
    apt-get update -q >/dev/null && apt-get install -y -q caddy >/dev/null && ok=1
  fi
  [ $ok -eq 1 ] || { c_err "Caddy 安裝失敗"; exit 1; }
fi
c_ok "$(caddy version | head -1)"

SITE=/etc/caddy/assetledger.caddy
CF=/etc/caddy/Caddyfile
# 先留一份，設定有錯就換回來，其他網站不受影響
OLD_SITE=$(mktemp); OLD_CF=$(mktemp)
cp "$SITE" "$OLD_SITE" 2>/dev/null || rm -f "$OLD_SITE"
cp "$CF" "$OLD_CF" 2>/dev/null || rm -f "$OLD_CF"
caddy_restore() {
  if [ -f "$OLD_CF" ]; then cp "$OLD_CF" "$CF"; else rm -f "$CF"; fi
  if [ -f "$OLD_SITE" ]; then cp "$OLD_SITE" "$SITE"; else rm -f "$SITE"; fi
  rm -f "$OLD_SITE" "$OLD_CF"
  systemctl reload caddy 2>/dev/null || systemctl restart caddy 2>/dev/null || true
}
cat > "$SITE" <<EOF
# vm 網站：assetledger（資產總帳，由 install.sh 產生；vm 按 w 管理）
# service: assetledger
# manage: /usr/local/bin/ledgerctl
$DOMAIN {
	encode zstd gzip
	header Strict-Transport-Security "max-age=31536000"
	reverse_proxy 127.0.0.1:$PORT
}
EOF
chmod 644 "$SITE"
# Caddyfile 還是套件附的範例（:80 靜態頁）或空的時整個換掉，否則只加一行 import（和 vm 的規則相同）
if [ "$(grep -v '^[[:space:]]*#' "$CF" 2>/dev/null | tr -d '[:space:]')" = ":80{root*/usr/share/caddyfile_server}" ] || [ ! -s "$CF" ]; then
  echo "import assetledger.caddy" > "$CF"
elif ! grep -qx '[[:space:]]*import assetledger\.caddy[[:space:]]*' "$CF"; then
  printf '\nimport assetledger.caddy\n' >> "$CF"
fi
chmod 644 "$CF"
if ! caddy validate --config "$CF" --adapter caddyfile >/dev/null 2>&1; then
  c_err "Caddy 設定有誤，已換回原本的設定："
  caddy validate --config "$CF" --adapter caddyfile 2>&1 | tail -3 || true
  caddy_restore; exit 1
fi
systemctl enable caddy >/dev/null 2>&1 || true
if ! { systemctl reload caddy 2>/dev/null || systemctl restart caddy; }; then
  c_err "Caddy 無法啟動，已換回原本的設定；最後幾行紀錄："; journalctl -u caddy -n 20 --no-pager || true
  caddy_restore; exit 1
fi
rm -f "$OLD_SITE" "$OLD_CF"
c_ok "Caddy 設定完成：$SITE"

# ---------------------------------------------------------------- 防火牆
step "5/7 開放 80、443 埠（VM 內的防火牆）"
for p in 80 443; do
  if iptables -C INPUT -m state --state NEW -p tcp --dport $p -j ACCEPT 2>/dev/null; then
    echo "埠 $p 已開放"
  else
    pos=$(iptables -L INPUT --line-numbers -n | awk '$2=="REJECT"{print $1; exit}')
    if [ -n "$pos" ]; then iptables -I INPUT "$pos" -m state --state NEW -p tcp --dport $p -j ACCEPT
    else iptables -A INPUT -m state --state NEW -p tcp --dport $p -j ACCEPT; fi
    c_ok "已開放埠 $p"
  fi
done
if command -v netfilter-persistent >/dev/null; then netfilter-persistent save >/dev/null 2>&1 && c_ok "防火牆規則已儲存（重開機後仍有效）"
else
  DEBIAN_FRONTEND=noninteractive apt-get install -y -q iptables-persistent >/dev/null && netfilter-persistent save >/dev/null 2>&1 && c_ok "防火牆規則已儲存"
fi
[ $FRESH -eq 1 ] && c_warn "Oracle 網頁上的「安全清單」也要開 80、443，這裡改不到"

# ---------------------------------------------------------------- 備份
step "6/7 每日備份"
install -d -m 700 -o root -g root "$BACKUP_DIR"
cat > "$APP_DIR/backup.sh" <<EOF
#!/bin/bash
# 每天把所有人的資料備份到 $BACKUP_DIR（只有 root 能讀），保留 14 天
set -eu
umask 077
f="$BACKUP_DIR/assetledger-\$(date +%Y%m%d-%H%M%S).tar.gz"
tar -czf "\$f" -C /var/lib assetledger || [ \$? -eq 1 ]   # 1 = 備份時檔案剛好被修改，仍然有效
find "$BACKUP_DIR" -maxdepth 1 -name 'assetledger-*.tar.gz' -mtime +13 -delete
echo "\$f"
EOF
chmod 755 "$APP_DIR/backup.sh"
# 台灣時間 04:30 換算成這台 VM 的時區（vm --setup 會把時區設成 UTC → 20:30）
H=$(date -d 'TZ="Asia/Taipei" 04:30' +%-H)
echo "30 $H * * * root $APP_DIR/backup.sh 2>&1 | logger -t assetledger-backup" > /etc/cron.d/assetledger-backup
chmod 644 /etc/cron.d/assetledger-backup
c_ok "每天台灣時間 04:30 備份到 $BACKUP_DIR（只有 root 能讀），保留 14 天"

# ---------------------------------------------------------------- 完成
step "7/7 檢查 HTTPS"
echo "申請憑證中，最多等 60 秒…"
okhttps=0
for i in $(seq 1 20); do
  if curl -fsS --max-time 5 -o /dev/null "https://$DOMAIN/login"; then okhttps=1; break; fi
  sleep 3
done
echo
if [ $okhttps -eq 1 ]; then
  c_ok "完成！用瀏覽器打開：https://$DOMAIN"
else
  c_warn "程式已安裝，但從 VM 還連不到 https://$DOMAIN"
  echo "  常見原因：Oracle 安全清單沒開 80/443、DuckDNS 的 IP 不對。"
  echo "  檢查完後執行：sudo systemctl restart caddy；看紀錄：sudo journalctl -u caddy -n 30"
fi
echo
if [ $FRESH -eq 1 ]; then
  echo "Google 用戶端的「已授權的重新導向 URI」必須是：https://$DOMAIN/auth/callback"
fi
echo "管理：在 vm 按 w（或 sudo ledgerctl help）"
