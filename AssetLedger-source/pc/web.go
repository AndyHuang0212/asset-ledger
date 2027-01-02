// 資產總帳 — 網站模式（./assetledger web）
//
// 在 Oracle VM 上由 systemd 執行，前面由 Caddy 提供 HTTPS。
//   - Google 帳號登入（OAuth 2.0 授權碼流程 + PKCE），只允許白名單內的 Gmail
//   - 每個 Google 帳號一份資料：DATA_DIR/users/<Google 帳號 ID>.json
//   - 登入狀態存在 DATA_DIR/sessions.json（只存雜湊），VM 重開不用重新登入
//
// 設定（環境變數，通常放在 /etc/assetledger/ledger.env）：
//
//	PUBLIC_URL            https://你的子網域.duckdns.org
//	GOOGLE_CLIENT_ID      Google OAuth 用戶端 ID
//	GOOGLE_CLIENT_SECRET  Google OAuth 用戶端密鑰
//	LISTEN                預設 127.0.0.1:8780
//	DATA_DIR              預設 /var/lib/assetledger
//	ALLOWED_EMAILS_FILE   預設 /etc/assetledger/allowed_emails.txt（一行一個 Gmail，改了立即生效）
package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type webConfig struct {
	PublicURL    string
	Origin       string
	Secure       bool
	ClientID     string
	ClientSecret string
	Listen       string
	DataDir      string
	AllowedFile  string
	AuthURL      string
	TokenURL     string
}

type session struct {
	Sub     string    `json:"sub"`
	Email   string    `json:"email"`
	Name    string    `json:"name"`
	Expires time.Time `json:"expires"`
	Created time.Time `json:"created"`
}

type userInfo struct {
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	FirstSeen time.Time `json:"firstSeen"`
	LastLogin time.Time `json:"lastLogin"`
}

const (
	sessionCookie = "al_session"
	oauthCookie   = "al_oauth"
	sessionTTL    = 30 * 24 * time.Hour
	maxBody       = 8 << 20 // 約可存四萬筆紀錄（每天記帳也夠用十年以上）；開放所有人登入時，避免少數帳號塞滿 VM 硬碟（每人另有十多份備份）
)

var (
	wc           webConfig
	sessMu       sync.Mutex
	sessions     = map[string]*session{} // key = sha256(token)
	allowMu      sync.Mutex
	allowed      = map[string]bool{}
	blocked      = map[string]bool{}
	allowAll     bool
	allowMod     time.Time
	allowSize    int64
	allowChk     time.Time
	allowMissing bool
	userMu       sync.Mutex
	subRe        = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	loginFail    = struct {
		sync.Mutex
		m map[string][]time.Time
	}{m: map[string][]time.Time{}}
)

func envOr(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

func loadWebConfig() error {
	wc = webConfig{
		PublicURL:    strings.TrimRight(envOr("PUBLIC_URL", ""), "/"),
		ClientID:     envOr("GOOGLE_CLIENT_ID", ""),
		ClientSecret: envOr("GOOGLE_CLIENT_SECRET", ""),
		Listen:       envOr("LISTEN", "127.0.0.1:8780"),
		DataDir:      envOr("DATA_DIR", "/var/lib/assetledger"),
		AllowedFile:  envOr("ALLOWED_EMAILS_FILE", "/etc/assetledger/allowed_emails.txt"),
		AuthURL:      envOr("GOOGLE_AUTH_URL", "https://accounts.google.com/o/oauth2/v2/auth"),
		TokenURL:     envOr("GOOGLE_TOKEN_URL", "https://oauth2.googleapis.com/token"),
	}
	var miss []string
	if wc.PublicURL == "" {
		miss = append(miss, "PUBLIC_URL")
	}
	if wc.ClientID == "" {
		miss = append(miss, "GOOGLE_CLIENT_ID")
	}
	if wc.ClientSecret == "" {
		miss = append(miss, "GOOGLE_CLIENT_SECRET")
	}
	if len(miss) > 0 {
		return fmt.Errorf("缺少設定：%s", strings.Join(miss, "、"))
	}
	u, err := url.Parse(wc.PublicURL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("PUBLIC_URL 格式錯誤：%s", wc.PublicURL)
	}
	wc.Origin = u.Scheme + "://" + u.Host
	wc.Secure = u.Scheme == "https"
	return nil
}

/* ---------------- 白名單 ---------------- */

// 白名單檔案格式（每行一個，# 之後是註解）：
//
//	someone@gmail.com   允許這個帳號
//	*                   開放所有 Google 帳號登入
//	!someone@gmail.com  封鎖這個帳號（開放模式下也擋）
func loadAllow() {
	if time.Since(allowChk) < 2*time.Second {
		return
	}
	allowChk = time.Now()
	st, err := os.Stat(wc.AllowedFile)
	if err != nil {
		// 檔案不見了：沒有人能登入（但不刪登入狀態，檔案放回來就恢復）；其他讀取錯誤沿用上一次的名單
		if errors.Is(err, fs.ErrNotExist) {
			allowed, blocked, allowAll, allowMod, allowMissing = map[string]bool{}, map[string]bool{}, false, time.Time{}, true
		}
		return
	}
	allowMissing = false
	// 同時比對大小：原地覆寫的編輯器截斷與寫入可能落在同一個 mtime，只比時間會卡在讀到的空名單
	if st.ModTime().Equal(allowMod) && st.Size() == allowSize {
		return
	}
	b, err := os.ReadFile(wc.AllowedFile)
	if err != nil {
		return
	}
	m, bl, all := map[string]bool{}, map[string]bool{}, false
	for _, line := range strings.Split(strings.TrimPrefix(string(b), "\ufeff"), "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		if i := strings.Index(line, "#"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		switch {
		case line == "*":
			all = true
		case strings.HasPrefix(line, "!") && strings.Contains(line, "@"):
			bl[strings.TrimSpace(line[1:])] = true
		case strings.Contains(line, "@"):
			m[line] = true
		}
	}
	allowed, blocked, allowAll, allowMod, allowSize = m, bl, all, st.ModTime(), st.Size()
}

func isAllowed(email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	allowMu.Lock()
	defer allowMu.Unlock()
	loadAllow()
	if email == "" || blocked[email] {
		return false
	}
	return allowAll || allowed[email]
}

func openToAll() bool {
	allowMu.Lock()
	defer allowMu.Unlock()
	loadAllow()
	return allowAll
}

/* ---------------- 登入狀態 ---------------- */

func randToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func sessionsFile() string { return filepath.Join(wc.DataDir, "sessions.json") }

func loadSessions() {
	b, err := os.ReadFile(sessionsFile())
	if err != nil {
		return
	}
	if err := json.Unmarshal(b, &sessions); err != nil {
		// 格式錯誤：保留原檔備查（之後存檔會覆寫），所有人需重新登入
		log.Println("sessions.json 格式錯誤，所有人需要重新登入：", err)
		_ = os.Rename(sessionsFile(), sessionsFile()+".bad")
		sessions = map[string]*session{}
	}
	// 檔案內容是 null 或有 null 項目時，後面寫入 map／讀 Expires 會 panic
	if sessions == nil {
		sessions = map[string]*session{}
	}
	for k, s := range sessions {
		if s == nil {
			delete(sessions, k)
		}
	}
}

// 呼叫前要持有 sessMu
func saveSessionsLocked() {
	now := time.Now()
	for k, s := range sessions {
		if now.After(s.Expires) {
			delete(sessions, k)
		}
	}
	b, _ := json.Marshal(sessions)
	if err := atomicWrite(sessionsFile(), b, 0o600); err != nil {
		log.Println("無法儲存登入狀態：", err)
	}
}

func currentSession(r *http.Request) *session {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	sessMu.Lock()
	s := sessions[hashToken(c.Value)]
	sessMu.Unlock()
	if s == nil || time.Now().After(s.Expires) {
		return nil
	}
	if !isAllowed(s.Email) {
		allowMu.Lock()
		missing := allowMissing
		allowMu.Unlock()
		if missing {
			return nil // 白名單檔不見了：暫時擋住，不刪登入狀態
		}
		// 從白名單移除：刪掉這個帳號所有的登入狀態，之後重新加入也要重新登入
		sessMu.Lock()
		for k, v := range sessions {
			if v.Email == s.Email {
				delete(sessions, k)
			}
		}
		saveSessionsLocked()
		sessMu.Unlock()
		return nil
	}
	return s
}

func setCookie(w http.ResponseWriter, name, val, path string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: val, Path: path, MaxAge: maxAge,
		HttpOnly: true, Secure: wc.Secure, SameSite: http.SameSiteLaxMode})
}

/* ---------------- 使用者資料 ---------------- */

func atomicWrite(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFileSync(path, b, mode)
}

func userFile(sub string) (string, error) {
	if !subRe.MatchString(sub) {
		return "", errors.New("帳號 ID 格式錯誤")
	}
	return filepath.Join(wc.DataDir, "users", sub+".json"), nil
}

func fileRev(path string) string {
	b, _ := os.ReadFile(path)
	return revOf(b)
}

func recordUser(sub, email, name string) {
	userMu.Lock()
	defer userMu.Unlock()
	p := filepath.Join(wc.DataDir, "users", "index.json")
	idx := map[string]*userInfo{}
	if b, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(b, &idx); err != nil {
			// 檔案損壞時不要只寫入這個帳號、把其他帳號的紀錄蓋掉
			log.Println("users/index.json 格式錯誤，略過更新：", err)
			return
		}
		if idx == nil {
			idx = map[string]*userInfo{}
		}
	}
	now := time.Now()
	u := idx[sub]
	if u == nil {
		u = &userInfo{FirstSeen: now}
		idx[sub] = u
	}
	u.Email, u.Name, u.LastLogin = email, name, now
	b, _ := json.Marshal(idx)
	_ = atomicWrite(p, b, 0o600)
}

/* ---------------- Google OAuth ---------------- */

func pkceChallenge(v string) string {
	h := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

func redirectURI() string { return wc.PublicURL + "/auth/callback" }

func handleAuthStart(w http.ResponseWriter, r *http.Request) {
	state, verifier := randToken(24), randToken(48)
	setCookie(w, oauthCookie, state+"."+verifier, "/auth", 600)
	q := url.Values{
		"client_id":             {wc.ClientID},
		"redirect_uri":          {redirectURI()},
		"response_type":         {"code"},
		"scope":                 {"openid email profile"},
		"state":                 {state},
		"code_challenge":        {pkceChallenge(verifier)},
		"code_challenge_method": {"S256"},
		"prompt":                {"select_account"},
	}
	http.Redirect(w, r, wc.AuthURL+"?"+q.Encode(), http.StatusFound)
}

type idClaims struct {
	Iss           string `json:"iss"`
	Aud           string `json:"aud"`
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified any    `json:"email_verified"`
	Name          string `json:"name"`
	Exp           int64  `json:"exp"`
}

func loginError(w http.ResponseWriter, r *http.Request, code, email string) {
	q := url.Values{"e": {code}}
	if email != "" {
		q.Set("email", email)
	}
	http.Redirect(w, r, "/login?"+q.Encode(), http.StatusFound)
}

// 每個帳號每分鐘的請求上限（一個帳號用太多，不會拖慢其他人或讓 VM 的 IP 被 Yahoo 限流）
var rate = struct {
	sync.Mutex
	m map[string][]time.Time
}{m: map[string][]time.Time{}}

func rateOK(key string, perMin int) bool { return rateOKn(key, perMin, 1) }

// 一次記 n 筆（例如一個請求查 n 個代號）
func rateOKn(key string, perMin, n int) bool {
	if n < 1 {
		n = 1
	}
	rate.Lock()
	defer rate.Unlock()
	now := time.Now()
	cut := now.Add(-time.Minute)
	if len(rate.m) > 5000 {
		for k, ts := range rate.m {
			if len(ts) == 0 || ts[len(ts)-1].Before(cut) {
				delete(rate.m, k)
			}
		}
	}
	keep := rate.m[key][:0]
	for _, t := range rate.m[key] {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	if len(keep)+n > perMin {
		rate.m[key] = keep
		return false
	}
	for i := 0; i < n; i++ {
		keep = append(keep, now)
	}
	rate.m[key] = keep
	return true
}

func limited(kind string, perMin int, h func(http.ResponseWriter, *http.Request, *session)) func(http.ResponseWriter, *http.Request, *session) {
	return func(w http.ResponseWriter, r *http.Request, s *session) {
		if !rateOK(s.Sub+"|"+kind, perMin) {
			sendJSON(w, map[string]any{"error": "查詢太頻繁，請稍後再試"}, 429)
			return
		}
		h(w, r, s)
	}
}

func tooManyFailures(ip string) bool {
	loginFail.Lock()
	defer loginFail.Unlock()
	cut := time.Now().Add(-15 * time.Minute)
	keep := loginFail.m[ip][:0]
	for _, t := range loginFail.m[ip] {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(loginFail.m, ip)
		return false
	}
	loginFail.m[ip] = keep
	return len(keep) >= 10
}

func noteFailure(ip string) {
	loginFail.Lock()
	now := time.Now()
	if len(loginFail.m) > 1000 {
		for k, ts := range loginFail.m {
			if len(ts) == 0 || now.Sub(ts[len(ts)-1]) > 15*time.Minute {
				delete(loginFail.m, k)
			}
		}
	}
	loginFail.m[ip] = append(loginFail.m[ip], now)
	loginFail.Unlock()
}

// 只有請求來自本機（Caddy）時才採信 X-Forwarded-For，並取最後一段（Caddy 加上的那一段）
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if v := r.Header.Get("X-Forwarded-For"); v != "" {
			parts := strings.Split(v, ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	return host
}

func handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if tooManyFailures(ip) {
		loginError(w, r, "toomany", "")
		return
	}
	q := r.URL.Query()
	c, err := r.Cookie(oauthCookie)
	setCookie(w, oauthCookie, "", "/auth", -1)
	if q.Get("error") != "" {
		loginError(w, r, "denied", "")
		return
	}
	parts := []string{}
	if err == nil {
		parts = strings.SplitN(c.Value, ".", 2)
	}
	if len(parts) != 2 || q.Get("state") == "" || q.Get("state") != parts[0] {
		loginError(w, r, "state", "")
		return
	}
	form := url.Values{
		"code":          {q.Get("code")},
		"client_id":     {wc.ClientID},
		"client_secret": {wc.ClientSecret},
		"redirect_uri":  {redirectURI()},
		"grant_type":    {"authorization_code"},
		"code_verifier": {parts[1]},
	}
	resp, err := httpClient.PostForm(wc.TokenURL, form)
	if err != nil {
		log.Println("Google token 請求失敗：", err)
		loginError(w, r, "failed", "")
		return
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	var tok struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
		Desc    string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &tok)
	if resp.StatusCode != 200 || tok.IDToken == "" {
		log.Printf("Google token 回應 %d：%s %s", resp.StatusCode, tok.Error, tok.Desc)
		noteFailure(ip)
		loginError(w, r, "failed", "")
		return
	}
	// id_token 是本伺服器透過 HTTPS 直接向 Google 取得，依 OpenID Connect 規範可不另驗簽章，
	// 但仍檢查發行者、對象與期限。
	seg := strings.Split(tok.IDToken, ".")
	if len(seg) != 3 {
		loginError(w, r, "failed", "")
		return
	}
	payload, err := base64.RawURLEncoding.DecodeString(seg[1])
	var cl idClaims
	if err != nil || json.Unmarshal(payload, &cl) != nil {
		loginError(w, r, "failed", "")
		return
	}
	verified := cl.EmailVerified == true || cl.EmailVerified == "true"
	issOK := cl.Iss == "https://accounts.google.com" || cl.Iss == "accounts.google.com" || (os.Getenv("GOOGLE_ISSUER") != "" && cl.Iss == os.Getenv("GOOGLE_ISSUER"))
	if !issOK || cl.Aud != wc.ClientID || time.Now().Unix() > cl.Exp || cl.Sub == "" || !subRe.MatchString(cl.Sub) {
		log.Printf("id_token 檢查失敗 iss=%s aud=%s", cl.Iss, cl.Aud)
		loginError(w, r, "failed", "")
		return
	}
	email := strings.ToLower(cl.Email)
	if !verified || !isAllowed(email) {
		log.Printf("拒絕登入（不在白名單）：%s 來自 %s", email, ip)
		noteFailure(ip)
		loginError(w, r, "notallowed", email)
		return
	}
	token := randToken(32)
	now := time.Now()
	sessMu.Lock()
	sessions[hashToken(token)] = &session{Sub: cl.Sub, Email: email, Name: cl.Name, Created: now, Expires: now.Add(sessionTTL)}
	saveSessionsLocked()
	sessMu.Unlock()
	recordUser(cl.Sub, email, cl.Name)
	setCookie(w, sessionCookie, token, "/", int(sessionTTL.Seconds()))
	log.Printf("登入：%s 來自 %s", email, ip)
	http.Redirect(w, r, "/", http.StatusFound)
}

func handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !sameOrigin(r) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		sessMu.Lock()
		delete(sessions, hashToken(c.Value))
		saveSessionsLocked()
		sessMu.Unlock()
	}
	setCookie(w, sessionCookie, "", "/", -1)
	http.Redirect(w, r, "/login?e=bye", http.StatusFound)
}

/* ---------------- 頁面 ---------------- */

var loginMsgs = map[string]string{
	"notallowed": "這個 Google 帳號（%s）沒有使用權限。請聯絡管理員把它加入白名單。",
	"denied":     "已取消登入。",
	"state":      "登入逾時或連結失效，請再按一次登入。",
	"failed":     "登入失敗，請稍後再試。",
	"toomany":    "失敗次數太多，請 15 分鐘後再試。",
	"bye":        "已登出。",
}

func handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if currentSession(r) != nil && r.URL.Query().Get("e") == "" {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	msg, cls := "", "err"
	if m, ok := loginMsgs[r.URL.Query().Get("e")]; ok {
		msg = m
		if strings.Contains(m, "%s") {
			msg = fmt.Sprintf(m, html.EscapeString(r.URL.Query().Get("email")))
		} else {
			msg = html.EscapeString(m)
		}
		if r.URL.Query().Get("e") == "bye" {
			cls = "ok"
		}
	}
	box := ""
	if msg != "" {
		box = `<p class="msg ` + cls + `">` + msg + `</p>`
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	who := "只有管理員加入白名單的 Gmail 可以登入。"
	if openToAll() {
		who = "任何 Google 帳號都可以登入，每個帳號各有一份獨立的資料。"
	}
	_, _ = io.WriteString(w, strings.NewReplacer("{{MSG}}", box, "{{WHO}}", who).Replace(loginHTML))
}

const loginHTML = `<!doctype html><html lang="zh-Hant"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<title>登入 · 資產總帳</title>
<link rel="icon" type="image/png" sizes="48x48" href="/icons/icon-48.png">
<link rel="icon" type="image/png" sizes="192x192" href="/icons/icon-192.png">
<link rel="apple-touch-icon" href="/icons/icon-192.png">
<style>
:root{--bg:#eef0ec;--surface:#fbfcfa;--line:#d3d8cf;--fg:#1a201c;--muted:#5c665f;--accent:#8a5a14;--red:#c0353a;--green:#127a50;color-scheme:light}
@media (prefers-color-scheme:dark){:root{--bg:#121513;--surface:#1a1e1b;--line:#323935;--fg:#e7ebe7;--muted:#99a39c;--accent:#d6a34e;--red:#f0716f;--green:#3cbf85;color-scheme:dark}}
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--fg);
font:15px/1.6 system-ui,-apple-system,"PingFang TC","Microsoft JhengHei","Noto Sans CJK TC",sans-serif;padding:24px max(16px,env(safe-area-inset-right)) 24px max(16px,env(safe-area-inset-left))}
.card{width:min(380px,100%);background:var(--surface);border:1px solid var(--line);border-radius:14px;padding:28px 26px}
.brand{display:flex;align-items:baseline;gap:8px;margin-bottom:6px}.brand b{font-size:22px;letter-spacing:.04em}
.brand span{font:11px ui-monospace,Menlo,Consolas,monospace;color:var(--accent)}
p{margin:0 0 18px;color:var(--muted)}
a.g{display:flex;align-items:center;justify-content:center;gap:10px;border:1px solid var(--line);border-radius:10px;padding:11px 14px;
color:var(--fg);text-decoration:none;font-weight:600;background:var(--bg)}
a.g:hover{border-color:var(--muted)}a.g:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
.msg{padding:10px 12px;border-radius:8px;font-size:14px;margin:0 0 16px}
.msg.err{color:var(--red);background:color-mix(in srgb,var(--red) 10%,transparent)}
.msg.ok{color:var(--green);background:color-mix(in srgb,var(--green) 10%,transparent)}
small{display:block;margin-top:16px;color:var(--muted);font-size:12.5px}
nav{display:flex;gap:16px;margin-top:14px;font-size:12.5px}nav a{color:var(--muted)}
</style></head><body><main class="card">
<div class="brand"><b>資產總帳</b><span>LEDGER</span></div>
<p>記帳與投資放在一起管理，登入後只會看到自己的資料。</p>
{{MSG}}
<a class="g" href="/auth/google"><svg width="18" height="18" viewBox="0 0 48 48" aria-hidden="true"><path fill="#FFC107" d="M43.6 20.5H42V20H24v8h11.3C33.7 32.7 29.3 36 24 36c-6.6 0-12-5.4-12-12s5.4-12 12-12c3.1 0 5.8 1.2 7.9 3.1l5.7-5.7C34 6.1 29.3 4 24 4 12.9 4 4 12.9 4 24s8.9 20 20 20 20-8.9 20-20c0-1.2-.1-2.3-.4-3.5z"/><path fill="#FF3D00" d="M6.3 14.7l6.6 4.8C14.7 15.1 19 12 24 12c3.1 0 5.8 1.2 7.9 3.1l5.7-5.7C34 6.1 29.3 4 24 4 16.3 4 9.7 8.3 6.3 14.7z"/><path fill="#4CAF50" d="M24 44c5.2 0 9.9-2 13.4-5.2l-6.2-5.2C29.2 35.1 26.7 36 24 36c-5.3 0-9.7-3.3-11.3-8l-6.5 5C9.5 39.6 16.2 44 24 44z"/><path fill="#1976D2" d="M43.6 20.5H42V20H24v8h11.3c-.8 2.2-2.2 4.2-4.1 5.6l6.2 5.2C37 39.2 44 34 44 24c0-1.2-.1-2.3-.4-3.5z"/></svg>使用 Google 帳號登入</a>
<small>{{WHO}}</small>
<nav><a href="/privacy">隱私權政策</a><a href="/terms">服務條款</a></nav>
</main></body></html>`

/* ---------------- 隱私權政策與服務條款（公開頁面，供 Google 同意畫面連結） ---------------- */

const docCSS = `:root{--bg:#eef0ec;--surface:#fbfcfa;--line:#d3d8cf;--fg:#1a201c;--muted:#5c665f;--accent:#8a5a14;color-scheme:light}
@media (prefers-color-scheme:dark){:root{--bg:#121513;--surface:#1a1e1b;--line:#323935;--fg:#e7ebe7;--muted:#99a39c;--accent:#d6a34e;color-scheme:dark}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.75 system-ui,-apple-system,"PingFang TC","Microsoft JhengHei","Noto Sans CJK TC",sans-serif;
padding:32px max(16px,env(safe-area-inset-right)) 48px max(16px,env(safe-area-inset-left))}
main{max-width:680px;margin:0 auto;background:var(--surface);border:1px solid var(--line);border-radius:14px;padding:28px clamp(18px,4vw,36px)}
h1{font-size:22px;margin:0 0 4px}h2{font-size:16px;margin:24px 0 6px}p,li{color:var(--fg)}ul{padding-left:1.3em}
.sub{color:var(--muted);font-size:13px;margin:0 0 8px}a{color:var(--accent)}`

func docPage(title, body string) http.HandlerFunc {
	page := `<!doctype html><html lang="zh-Hant"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<title>` + title + ` · Asset Ledger</title><link rel="icon" type="image/png" sizes="48x48" href="/icons/icon-48.png"><style>` + docCSS + `</style></head><body><main>
<h1>` + title + `</h1><p class="sub">Asset Ledger（資產總帳）· 最後更新 2027-01-02</p>` + body + `
<p class="sub" style="margin-top:28px"><a href="/login">回到登入頁</a> · <a href="/privacy">隱私權政策</a> · <a href="/terms">服務條款</a></p>
</main></body></html>`
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = io.WriteString(w, page)
	}
}

const privacyBody = `
<p>Asset Ledger 是由個人架設、免費提供的生活記帳與投資記錄網站，不是商業服務。本政策說明網站會處理哪些資料。</p>
<h2>使用 Google 登入時取得的資料</h2>
<p>網站只向 Google 要求基本登入資訊（openid、電子郵件、基本個人資料），實際使用的是你的<b>電子郵件地址</b>（確認可否登入、分開每位使用者的資料）與 Google 帳號的顯示名稱；伺服器另外記錄你最後一次登入的時間，方便管理員管理帳號。網站不會取得你的密碼，也不會讀取 Gmail、雲端硬碟或其他 Google 服務的內容。</p>
<h2>你輸入的資料</h2>
<p>你建立的帳戶、收支紀錄、借還款紀錄、投資組合、交易紀錄與備註會存放在這台伺服器上，只有你登入後看得到。伺服器每天自動備份，備份只有管理員能存取，保留 14 天。</p>
<h2>報價查詢</h2>
<p>為了顯示價格與走勢，伺服器會用你持有的資產代號（例如 AAPL、2330.TW）向 Yahoo Finance 查詢報價。查詢內容只有代號，不包含你的身分、持股數量或金額。</p>
<h2>Cookie</h2>
<p>登入後網站會設定一個工作階段 Cookie 以維持登入狀態，登出後立即失效，最長 30 天後需要重新登入。網站沒有廣告、分析或追蹤程式。</p>
<h2>資料分享</h2>
<p>你的資料不會出售、出租或提供給任何第三方。</p>
<h2>刪除資料</h2>
<p>你可以隨時在「設定」匯出自己的資料。若要刪除帳號與所有資料，請聯絡網站管理員，刪除後備份會在 14 天內一併淘汰。</p>
<h2>聯絡方式</h2>
<p>有任何問題，請聯絡網站管理員。</p>`

const termsBody = `
<p>使用 Asset Ledger 即表示你同意以下條款。</p>
<h2>服務性質</h2>
<p>本網站由個人免費提供，使用 Google 帳號登入。管理員可以限制可登入的帳號，也可以隨時調整、暫停或結束服務，或移除帳號的使用權限。</p>
<h2>不是投資建議</h2>
<p>網站顯示的價格、匯率、配息與分割資訊來自 Yahoo Finance 等公開來源，可能延遲、缺漏或有誤。所有損益與統計僅供個人記帳參考，不構成任何投資、稅務或法律建議。</p>
<h2>資料與備份</h2>
<p>伺服器會每日備份，但不保證資料永不遺失。重要紀錄請定期在「設定 → 匯出」自行保存一份。</p>
<h2>使用規範</h2>
<p>請只用於記錄自己的資產，不要嘗試存取他人資料、干擾伺服器運作或大量自動化請求。</p>
<h2>免責</h2>
<p>本服務依現狀提供，不提供任何明示或默示的保證。在法律允許的範圍內，管理員不對使用本服務或資料錯誤造成的損失負責。</p>`

/* ---------------- 路由 ---------------- */

func secHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func requireUser(next func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := currentSession(r)
		if s == nil {
			sendJSON(w, map[string]any{"error": "請先登入"}, http.StatusUnauthorized)
			return
		}
		next(w, r, s)
	}
}

func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	return o == "" || o == wc.Origin
}

func webHandler() http.Handler {
	sub, _ := fs.Sub(wwwFS, "www")
	files := http.FileServer(http.FS(sub))
	mux := http.NewServeMux()

	mux.HandleFunc("/login", handleLoginPage)
	mux.HandleFunc("/privacy", docPage("隱私權政策", privacyBody))
	mux.HandleFunc("/terms", docPage("服務條款", termsBody))
	mux.HandleFunc("/auth/google", handleAuthStart)
	mux.HandleFunc("/auth/callback", handleAuthCallback)
	mux.HandleFunc("/auth/logout", handleLogout)

	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) { sendJSON(w, map[string]any{"ok": true}, 200) })
	mux.HandleFunc("/api/bye", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("/api/me", requireUser(func(w http.ResponseWriter, r *http.Request, s *session) {
		sendJSON(w, map[string]any{"email": s.Email, "name": s.Name, "mode": "web"}, 200)
	}))
	mux.HandleFunc("/api/data", requireUser(func(w http.ResponseWriter, r *http.Request, s *session) {
		path, err := userFile(s.Sub)
		if err != nil {
			sendJSON(w, map[string]any{"error": err.Error()}, 400)
			return
		}
		if r.Method == http.MethodPost {
			if !sameOrigin(r) || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				sendJSON(w, map[string]any{"error": "拒絕跨站請求"}, 403)
				return
			}
			if !rateOK(s.Sub+"|save", 60) {
				sendJSON(w, map[string]any{"error": "存檔太頻繁，請稍後再試"}, 429)
				return
			}
			// 先讀完內容再上鎖，慢速上傳不會卡住其他人
			body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
			if err != nil || len(body) > maxBody || !isJSONObject(body) {
				sendJSON(w, map[string]any{"error": "資料格式錯誤或太大"}, 400)
				return
			}
			userMu.Lock()
			defer userMu.Unlock()
			if cur, _ := os.ReadFile(path); dataVersion(cur) > dataVersion(body) {
				sendJSON(w, map[string]any{"error": outdatedMsg}, http.StatusUpgradeRequired)
				return
			}
			if want := r.Header.Get("X-Rev"); want != "" && want != fileRev(path) {
				sendJSON(w, map[string]any{"error": "conflict", "rev": fileRev(path)}, http.StatusConflict)
				return
			}
			if err := saveWithBackups(path, body, 0o600, 14); err != nil {
				log.Println("寫入失敗：", s.Email, err)
				sendJSON(w, map[string]any{"error": "伺服器無法寫入資料"}, 500)
				return
			}
			sendJSON(w, map[string]any{"ok": true, "rev": fileRev(path)}, 200)
			return
		}
		userMu.Lock()
		b, err := os.ReadFile(path)
		userMu.Unlock()
		rev := revOf(b)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Println("讀取失敗：", s.Email, err)
			sendJSON(w, map[string]any{"error": "伺服器無法讀取資料，請稍後再試"}, 500)
			return
		}
		if err != nil {
			b = []byte("{}")
		} else if !isJSONObject(b) {
			// 檔案壞掉時不要回傳：網頁會當成空資料，下次存檔就把檔案蓋掉了
			log.Println("資料檔格式錯誤：", s.Email, path)
			sendJSON(w, map[string]any{"error": "伺服器上的資料檔格式錯誤，請聯絡網站管理者（可以用 ledgerctl restore 還原備份）"}, 500)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Rev", rev)
		_, _ = w.Write(b)
	}))
	mux.HandleFunc("/api/quote", requireUser(limited("y", 600, func(w http.ResponseWriter, r *http.Request, s *session) {
		// 一個請求最多 200 個代號：另外依代號數計算額度，避免單一帳號佔滿全站的 Yahoo 連線
		raw := r.URL.Query().Get("symbols")
		if !rateOKn(s.Sub+"|yq", 1500, min(200, strings.Count(raw, ",")+1)) {
			sendJSON(w, map[string]any{"error": "查詢太頻繁，請稍後再試"}, 429)
			return
		}
		sendJSON(w, quoteMany(r.Context(), raw), 200)
	})))
	mux.HandleFunc("/api/history", requireUser(limited("y", 600, func(w http.ResponseWriter, r *http.Request, s *session) {
		handleHistory(w, r)
	})))
	mux.HandleFunc("/api/events", requireUser(limited("y", 600, func(w http.ResponseWriter, r *http.Request, s *session) {
		handleEvents(w, r)
	})))
	mux.HandleFunc("/api/search", requireUser(limited("y", 600, func(w http.ResponseWriter, r *http.Request, s *session) {
		sendJSON(w, search(r.Context(), r.URL.Query().Get("q")), 200)
	})))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") })
	indexRaw, _ := fs.ReadFile(sub, "index.html")
	indexWeb := []byte(strings.Replace(string(indexRaw), "<meta charset=\"utf-8\">",
		"<meta charset=\"utf-8\">\n<meta name=\"ledger-mode\" content=\"web\">", 1))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			if currentSession(r) == nil {
				http.Redirect(w, r, "/login", http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(indexWeb)
			return
		} else if strings.HasPrefix(r.URL.Path, "/vendor/") {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		} else if strings.HasPrefix(r.URL.Path, "/api/") {
			sendJSON(w, map[string]any{"error": "not found"}, 404)
			return
		}
		files.ServeHTTP(w, r)
	}))
	return secHeaders(mux)
}

func runWeb() {
	log.SetFlags(log.LstdFlags)
	if err := loadWebConfig(); err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wc.DataDir, "users"), 0o700); err != nil {
		log.Fatal("無法建立資料夾：", err)
	}
	loadSessions()
	if _, err := os.Stat(wc.AllowedFile); err != nil {
		log.Println("警告：找不到白名單檔案", wc.AllowedFile, "，目前沒有人能登入")
	}
	log.Printf("資產總帳網站模式啟動：%s（對外網址 %s）", wc.Listen, wc.PublicURL)
	srv := &http.Server{Addr: wc.Listen, Handler: webHandler(), ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 60 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 120 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
