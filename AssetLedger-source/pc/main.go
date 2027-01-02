// 資產總帳 — 電腦可攜版
//
// 單一執行檔，不需安裝。啟動後在本機 127.0.0.1 開一個小型伺服器，
// 用 Edge / Chrome 的「應用程式視窗」模式打開介面（找不到時改用預設瀏覽器），
// 資料寫在執行檔旁的 data 資料夾，所以整個資料夾放在隨身碟就能即插即用。
// 視窗關閉後程式會自動結束，可以安全退出隨身碟。
package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed www
var wwwFS embed.FS

const (
	appName     = "AssetLedger"
	defaultPort = 8765
	userAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36"
)

var (
	yahooHosts = []string{"https://query1.finance.yahoo.com", "https://query2.finance.yahoo.com"}
	subunit    = map[string]struct {
		cur string
		mul float64
	}{"GBp": {"GBP", 0.01}, "GBX": {"GBP", 0.01}, "ILA": {"ILS", 0.01}, "ZAc": {"ZAR", 0.01}}

	httpClient = &http.Client{Timeout: 15 * time.Second}

	cacheMu sync.Mutex
	cache   = map[string]cacheEntry{}

	dataMu   sync.Mutex
	dataDir  string
	dataFile string

	beatMu   sync.Mutex
	lastBeat time.Time
	byeAt    time.Time
	everBeat bool
)

/* ---------------- 資料位置 ---------------- */

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	dir := filepath.Dir(exe)
	// macOS: .../資產總帳.app/Contents/MacOS/xxx → 用 .app 所在的資料夾
	if runtime.GOOS == "darwin" {
		if i := strings.Index(dir, ".app/Contents/MacOS"); i >= 0 {
			dir = filepath.Dir(dir[:i+4])
		}
	}
	return dir
}

func writable(dir string) bool {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}

func chooseDataDir() string {
	if v := os.Getenv("LEDGER_DATA_DIR"); v != "" {
		return v
	}
	d := filepath.Join(exeDir(), "data")
	// macOS 從「下載」直接開 .app 時會被系統搬到唯讀的暫存位置
	if !strings.Contains(d, "AppTranslocation") && writable(d) {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "AssetLedger-data")
}

/* ---------------- Yahoo 行情 ---------------- */

// 同時對 Yahoo 的連線數上限（所有請求、所有使用者合計），避免 VM 的 IP 被限流
var yahooSem = make(chan struct{}, 12)

// 只快取「整理過的結果」，不快取 Yahoo 原始回應（歷史資料原始回應很大）
type cacheEntry struct {
	at  time.Time
	val any
}

// 資料版本號：內容的雜湊（空檔案或不存在 = "0"）
func contentRev(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:12])
}

func revOf(b []byte) string {
	if len(b) == 0 {
		return "0"
	}
	return contentRev(b)
}

// 資料格式版本。舊版介面（例如更新前就開著的分頁）不認得新版的紀錄，
// 讓它存檔會把那些紀錄刪掉，所以版本比現有資料舊的一律拒絕。
func dataVersion(b []byte) float64 {
	var v struct {
		Version float64 `json:"version"`
	}
	_ = json.Unmarshal(b, &v)
	return v.Version
}

const outdatedMsg = "這個畫面是舊版，請重新整理頁面或更新程式後再試"

func cached(key string, ttl time.Duration, fn func() (any, error)) (any, error) {
	cacheMu.Lock()
	if c, ok := cache[key]; ok && time.Since(c.at) < ttl {
		cacheMu.Unlock()
		return c.val, nil
	}
	cacheMu.Unlock()
	v, err := fn()
	if err != nil {
		return nil, err
	}
	cacheMu.Lock()
	cache[key] = cacheEntry{time.Now(), v}
	if len(cache) > 1500 { // 先丟過期的，還是太多就整批清掉一部分
		now := time.Now()
		for k, c := range cache {
			if now.Sub(c.at) > 30*time.Minute {
				delete(cache, k)
			}
		}
		for k := range cache {
			if len(cache) < 1000 {
				break
			}
			delete(cache, k)
		}
	}
	cacheMu.Unlock()
	return v, nil
}

func yfetch(ctx context.Context, path string) (map[string]any, error) {
	// 整體期限（含排隊等連線名額）：避免慢請求一直佔著或等著共用的名額
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	select {
	case yahooSem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-yahooSem }()
	lastErr := errors.New("無法連線到行情來源")
	for _, h := range yahooHosts {
		req, _ := http.NewRequestWithContext(ctx, "GET", h+path, nil)
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Accept", "application/json")
		resp, err := httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = errors.New("無法連線到行情來源")
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		var v map[string]any
		jerr := json.Unmarshal(body, &v)
		if resp.StatusCode != 200 {
			lastErr = fmt.Errorf("行情來源回應 %d", resp.StatusCode)
			if d := chartErr(v); d != "" {
				lastErr = errors.New(d)
			}
			if resp.StatusCode == 404 || resp.StatusCode == 400 {
				break
			}
			continue
		}
		if jerr != nil || v == nil {
			lastErr = errors.New("行情來源回應格式錯誤")
			continue
		}
		return v, nil
	}
	return nil, lastErr
}

func chartErr(v map[string]any) string {
	if c, ok := v["chart"].(map[string]any); ok {
		if e, ok := c["error"].(map[string]any); ok {
			if d, ok := e["description"].(string); ok {
				return d
			}
		}
	}
	return ""
}

func chartResult(v map[string]any) (map[string]any, error) {
	c, _ := v["chart"].(map[string]any)
	if c != nil {
		if r, ok := c["result"].([]any); ok && len(r) > 0 {
			if m, ok := r[0].(map[string]any); ok {
				return m, nil
			}
		}
	}
	if d := chartErr(v); d != "" {
		return nil, errors.New(d)
	}
	return nil, errors.New("查無此代號")
}

func num(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

var curRe = regexp.MustCompile(`^[A-Z]{3}$`)

func normCur(c string) (string, float64) {
	if s, ok := subunit[c]; ok {
		return s.cur, s.mul
	}
	c = strings.ToUpper(c)
	if !curRe.MatchString(c) {
		return "USD", 1
	}
	return c, 1
}

func series(res map[string]any) ([]float64, []any) {
	var ts []float64
	if a, ok := res["timestamp"].([]any); ok {
		for _, x := range a {
			f, _ := num(x)
			ts = append(ts, f)
		}
	}
	var closes []any
	if ind, ok := res["indicators"].(map[string]any); ok {
		if q, ok := ind["quote"].([]any); ok && len(q) > 0 {
			if q0, ok := q[0].(map[string]any); ok {
				closes, _ = q0["close"].([]any)
			}
		}
	}
	return ts, closes
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func quote(ctx context.Context, sym string) map[string]any {
	v, err := cached("q|"+sym, 30*time.Second, func() (any, error) {
		raw, err := yfetch(ctx, "/v8/finance/chart/"+url.PathEscape(sym)+"?range=5d&interval=60m&includePrePost=false")
		if err != nil {
			return nil, err
		}
		res, err := chartResult(raw)
		if err != nil {
			return nil, err
		}
		m, _ := res["meta"].(map[string]any)
		cur, mul := normCur(str(m["currency"]))
		ts, closes := series(res)
		target := float64(time.Now().Unix() - 86400)
		var prev any
		for i, t := range ts {
			if i < len(closes) {
				if c, ok := num(closes[i]); ok && t <= target {
					prev = c
				}
			}
		}
		if prev == nil {
			if c, ok := num(m["chartPreviousClose"]); ok {
				prev = c
			} else if c, ok := num(m["previousClose"]); ok {
				prev = c
			}
		}
		out := map[string]any{"symbol": sym, "currency": cur, "price": nil, "prev24h": nil,
			"type": str(m["instrumentType"]), "time": m["regularMarketTime"]}
		if p, ok := num(m["regularMarketPrice"]); ok {
			out["price"] = p * mul
		}
		if p, ok := prev.(float64); ok {
			out["prev24h"] = p * mul
		}
		name := sym
		if s := str(m["longName"]); s != "" {
			name = s
		} else if s := str(m["shortName"]); s != "" {
			name = s
		}
		out["name"] = name
		if s := str(m["fullExchangeName"]); s != "" {
			out["exchange"] = s
		} else {
			out["exchange"] = str(m["exchangeName"])
		}
		return out, nil
	})
	if err != nil {
		return map[string]any{"symbol": sym, "error": err.Error()}
	}
	return v.(map[string]any)
}

func quoteMany(ctx context.Context, raw string) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	seen := map[string]bool{}
	syms := []string{}
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s != "" && len(s) <= 40 && !seen[s] && len(syms) < 200 {
			seen[s] = true
			syms = append(syms, s)
		}
	}
	out := map[string]any{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, s := range syms {
		wg.Add(1)
		go func(s string) {
			defer wg.Done()
			q := quote(ctx, s)
			mu.Lock()
			out[s] = q
			mu.Unlock()
		}(s)
	}
	wg.Wait()
	return out
}

func history(ctx context.Context, sym string, p1, p2 int64, iv string) (map[string]any, error) {
	ttl := 30 * time.Minute
	if strings.HasSuffix(iv, "m") || iv == "1h" {
		ttl = 2 * time.Minute
	}
	p1 -= p1 % 300
	if p2%300 != 0 {
		p2 += 300 - p2%300
	}
	path := fmt.Sprintf("/v8/finance/chart/%s?period1=%d&period2=%d&interval=%s&includePrePost=false",
		url.PathEscape(sym), p1, p2, iv)
	v, err := cached("h|"+path, ttl, func() (any, error) {
		raw, err := yfetch(ctx, path)
		if err != nil {
			return nil, err
		}
		res, err := chartResult(raw)
		if err != nil {
			return nil, err
		}
		m, _ := res["meta"].(map[string]any)
		cur, mul := normCur(str(m["currency"]))
		ts, closes := series(res)
		tOut, cOut := []float64{}, []float64{}
		for i, t := range ts {
			if i < len(closes) {
				if c, ok := num(closes[i]); ok {
					tOut = append(tOut, t)
					cOut = append(cOut, c*mul)
				}
			}
		}
		return map[string]any{"symbol": sym, "currency": cur, "t": tOut, "c": cOut}, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(map[string]any), nil
}

func search(ctx context.Context, q string) []map[string]any {
	if r := []rune(q); len(r) > 60 {
		q = string(r[:60])
	}
	v, err := cached("s|"+q, time.Hour, func() (any, error) {
		raw, err := yfetch(ctx, "/v1/finance/search?q="+url.QueryEscape(q)+"&quotesCount=12&newsCount=0&listsCount=0")
		if err != nil {
			return nil, err
		}
		out := []map[string]any{}
		list, _ := raw["quotes"].([]any)
		for _, it := range list {
			m, _ := it.(map[string]any)
			sym := str(m["symbol"])
			if sym == "" {
				continue
			}
			name := sym
			if s := str(m["longname"]); s != "" {
				name = s
			} else if s := str(m["shortname"]); s != "" {
				name = s
			}
			ex := str(m["exchDisp"])
			if ex == "" {
				ex = str(m["exchange"])
			}
			out = append(out, map[string]any{"symbol": sym, "name": name, "type": str(m["quoteType"]), "exchange": ex})
		}
		return out, nil
	})
	if err != nil {
		return []map[string]any{}
	}
	return v.([]map[string]any)
}

// 配息與分割紀錄（除息日、每股金額；分割比例）。Yahoo 的配息金額與歷史價格都已依分割調整。
func corpEvents(ctx context.Context, sym string, p1 int64) (map[string]any, error) {
	p1 = p1 / 86400 * 86400 // 以天為單位快取
	path := fmt.Sprintf("/v8/finance/chart/%s?period1=%d&period2=%d&interval=1d&events=div,splits&includePrePost=false",
		url.PathEscape(sym), p1, time.Now().Unix()/3600*3600+3600)
	v, err := cached("e|"+path, 6*time.Hour, func() (any, error) {
		raw, err := yfetch(ctx, path)
		if err != nil {
			return nil, err
		}
		res, err := chartResult(raw)
		if err != nil {
			return nil, err
		}
		m, _ := res["meta"].(map[string]any)
		cur, mul := normCur(str(m["currency"]))
		divs, splits := []map[string]any{}, []map[string]any{}
		ev, _ := res["events"].(map[string]any)
		if d, ok := ev["dividends"].(map[string]any); ok {
			for _, x := range d {
				e, _ := x.(map[string]any)
				t, ok1 := num(e["date"])
				a, ok2 := num(e["amount"])
				if ok1 && ok2 && a > 0 {
					divs = append(divs, map[string]any{"t": t, "amount": a * mul})
				}
			}
		}
		if sp, ok := ev["splits"].(map[string]any); ok {
			for _, x := range sp {
				e, _ := x.(map[string]any)
				t, ok1 := num(e["date"])
				n, ok2 := num(e["numerator"])
				d, ok3 := num(e["denominator"])
				if ok1 && ok2 && ok3 && n > 0 && d > 0 && n != d {
					splits = append(splits, map[string]any{"t": t, "num": n, "den": d})
				}
			}
		}
		return map[string]any{"symbol": sym, "currency": cur, "dividends": divs, "splits": splits}, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(map[string]any), nil
}

func handleEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sym := q.Get("symbol")
	if sym == "" || len(sym) > 40 {
		sendJSON(w, map[string]any{"error": "代號錯誤"}, 400)
		return
	}
	p1, _ := strconv.ParseInt(q.Get("p1"), 10, 64)
	ev, err := corpEvents(r.Context(), sym, p1)
	if err != nil {
		sendJSON(w, map[string]any{"error": err.Error()}, 502)
		return
	}
	sendJSON(w, ev, 200)
}

// /api/history 的共用處理
func handleHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p1, _ := strconv.ParseInt(q.Get("p1"), 10, 64)
	p2, err := strconv.ParseInt(q.Get("p2"), 10, 64)
	if err != nil {
		p2 = time.Now().Unix()
	}
	iv := q.Get("interval")
	switch iv {
	case "15m", "30m", "60m", "90m", "1h", "1d", "1wk", "1mo":
	default:
		iv = "1d"
	}
	sym := q.Get("symbol")
	if sym == "" || len(sym) > 40 {
		sendJSON(w, map[string]any{"error": "代號錯誤"}, 400)
		return
	}
	h, err := history(r.Context(), sym, p1, p2, iv)
	if err != nil {
		sendJSON(w, map[string]any{"error": err.Error()}, 502)
		return
	}
	sendJSON(w, h, 200)
}

/* ---------------- 安全存檔 ---------------- */

// writeFileSync：寫到暫存檔、fsync、再改名蓋過，避免拔隨身碟或當機留下壞檔
func writeFileSync(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// Windows 上防毒或雲端同步可能短暫鎖住檔案：重試幾次，絕不先刪掉原檔
	for i := 0; ; i++ {
		err = os.Rename(tmp, path)
		if err == nil || i >= 6 {
			break
		}
		time.Sleep(time.Duration(150*(i+1)) * time.Millisecond)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// Linux／macOS：資料夾也要 fsync，斷電後改名才確定寫進磁碟
	if runtime.GOOS != "windows" {
		if d, e := os.Open(filepath.Dir(path)); e == nil {
			_ = d.Sync()
			d.Close()
		}
	}
	return nil
}

// saveWithBackups：存檔前把舊版留成 .backup.json，另外每天保留一份到 backups/（保留 keep 份）
func saveWithBackups(path string, body []byte, mode os.FileMode, keep int) error {
	if old, err := os.ReadFile(path); err == nil && len(old) > 0 {
		base := strings.TrimSuffix(filepath.Base(path), ".json")
		_ = writeFileSync(filepath.Join(filepath.Dir(path), base+".backup.json"), old, mode)
		dir := filepath.Join(filepath.Dir(path), "backups")
		daily := filepath.Join(dir, base+"-"+time.Now().Format("2006-01-02")+".json")
		if _, err := os.Stat(daily); errors.Is(err, fs.ErrNotExist) {
			if writeFileSync(daily, old, mode) == nil {
				if list, err := filepath.Glob(filepath.Join(dir, base+"-????-??-??.json")); err == nil && len(list) > keep {
					sort.Strings(list)
					for _, f := range list[:len(list)-keep] {
						_ = os.Remove(f)
					}
				}
			}
		}
	}
	return writeFileSync(path, body, mode)
}

// 只接受 JSON 物件
func isJSONObject(b []byte) bool {
	t := strings.TrimSpace(string(b[:min(len(b), 64)]))
	return strings.HasPrefix(t, "{") && json.Valid(b)
}

/* ---------------- HTTP ---------------- */

func sendJSON(w http.ResponseWriter, v any, status int) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func beat() {
	beatMu.Lock()
	lastBeat = time.Now()
	everBeat = true
	byeAt = time.Time{}
	beatMu.Unlock()
}

var listenPort int

// 本機版的防護：只接受 127.0.0.1／localhost 本身的請求，擋掉其他網站（含 DNS rebinding）
// 偷讀或改寫資料、或叫程式結束。
func localOnly(next http.Handler) http.Handler {
	hosts := map[string]bool{}
	origins := map[string]bool{"": true}
	for _, h := range []string{"127.0.0.1", "localhost"} {
		hp := fmt.Sprintf("%s:%d", h, listenPort)
		hosts[hp] = true
		origins["http://"+hp] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[strings.ToLower(r.Host)] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !origins[r.Header.Get("Origin")] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func handler() http.Handler {
	sub, _ := fs.Sub(wwwFS, "www")
	files := http.FileServer(http.FS(sub))
	mux := http.NewServeMux()
	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		beat()
		sendJSON(w, map[string]any{"ok": true, "app": appName, "dataDir": dataDir}, 200)
	})
	mux.HandleFunc("/api/bye", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		beatMu.Lock()
		byeAt = time.Now()
		beatMu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("/api/data", func(w http.ResponseWriter, r *http.Request) {
		beat()
		if r.Method == http.MethodPost {
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				sendJSON(w, map[string]any{"error": "格式錯誤"}, 415)
				return
			}
			body, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
			if err != nil || !isJSONObject(body) {
				sendJSON(w, map[string]any{"error": "資料格式錯誤"}, 400)
				return
			}
			dataMu.Lock()
			defer dataMu.Unlock()
			cur, _ := os.ReadFile(dataFile)
			if dataVersion(cur) > dataVersion(body) {
				sendJSON(w, map[string]any{"error": outdatedMsg}, http.StatusUpgradeRequired)
				return
			}
			if want := r.Header.Get("X-Rev"); want != "" {
				if have := revOf(cur); want != have {
					sendJSON(w, map[string]any{"error": "conflict", "rev": have}, http.StatusConflict)
					return
				}
			}
			if err := saveWithBackups(dataFile, body, 0o600, 30); err != nil {
				log.Println("存檔失敗：", err)
				sendJSON(w, map[string]any{"error": "無法寫入資料檔：" + err.Error()}, 500)
				return
			}
			sendJSON(w, map[string]any{"ok": true, "rev": contentRev(body)}, 200)
			return
		}
		dataMu.Lock()
		b, err := os.ReadFile(dataFile)
		dataMu.Unlock()
		w.Header().Set("X-Rev", revOf(b))
		if errors.Is(err, fs.ErrNotExist) {
			sendJSON(w, map[string]any{}, 200)
			return
		}
		if err != nil || !isJSONObject(b) {
			// 讀不到（被防毒或同步軟體鎖住、隨身碟出錯）或內容損壞：回報錯誤，絕不回空資料，
			// 否則前端會把空白存回去蓋掉真正的資料
			msg := "資料檔內容損壞"
			if err != nil {
				msg = err.Error()
			}
			log.Println("無法讀取資料檔：", msg)
			sendJSON(w, map[string]any{"error": "無法讀取資料檔：" + msg}, 500)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/api/quote", func(w http.ResponseWriter, r *http.Request) {
		sendJSON(w, quoteMany(r.Context(), r.URL.Query().Get("symbols")), 200)
	})
	mux.HandleFunc("/api/history", handleHistory)
	mux.HandleFunc("/api/events", handleEvents)
	mux.HandleFunc("/api/search", func(w http.ResponseWriter, r *http.Request) {
		sendJSON(w, search(r.Context(), r.URL.Query().Get("q")), 200)
	})
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		files.ServeHTTP(w, r)
	}))
	return localOnly(mux)
}

/* ---------------- 開視窗 ---------------- */

// 瀏覽器偏好：環境變數 LEDGER_BROWSER，或程式旁的 browser.txt（第一行）。
// 可填 chrome / edge / brave / chromium / default（系統預設瀏覽器），或瀏覽器執行檔的完整路徑。
func browserPref() string {
	if v := strings.TrimSpace(os.Getenv("LEDGER_BROWSER")); v != "" {
		return v
	}
	b, err := os.ReadFile(filepath.Join(exeDir(), "browser.txt"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(strings.TrimPrefix(string(b), "\ufeff"), "\n") {
		line = strings.Trim(strings.TrimSpace(line), `"`)
		if line != "" && !strings.HasPrefix(line, "#") {
			return line
		}
	}
	return ""
}

func browserPaths() map[string][]string {
	m := map[string][]string{}
	switch runtime.GOOS {
	case "windows":
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if base := os.Getenv(env); base != "" {
				m["chrome"] = append(m["chrome"], filepath.Join(base, `Google\Chrome\Application\chrome.exe`))
				m["edge"] = append(m["edge"], filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`))
				m["brave"] = append(m["brave"], filepath.Join(base, `BraveSoftware\Brave-Browser\Application\brave.exe`))
				m["chromium"] = append(m["chromium"], filepath.Join(base, `Chromium\Application\chrome.exe`))
			}
		}
	case "darwin":
		home, _ := os.UserHomeDir()
		for _, root := range []string{"/Applications", filepath.Join(home, "Applications")} {
			m["chrome"] = append(m["chrome"], filepath.Join(root, "Google Chrome.app/Contents/MacOS/Google Chrome"))
			m["edge"] = append(m["edge"], filepath.Join(root, "Microsoft Edge.app/Contents/MacOS/Microsoft Edge"))
			m["brave"] = append(m["brave"], filepath.Join(root, "Brave Browser.app/Contents/MacOS/Brave Browser"))
			m["chromium"] = append(m["chromium"], filepath.Join(root, "Chromium.app/Contents/MacOS/Chromium"))
		}
	default:
		look := func(k string, names ...string) {
			for _, n := range names {
				if p, err := exec.LookPath(n); err == nil {
					m[k] = append(m[k], p)
				}
			}
		}
		look("chrome", "google-chrome", "google-chrome-stable")
		look("chromium", "chromium", "chromium-browser")
		look("edge", "microsoft-edge", "microsoft-edge-stable")
		look("brave", "brave-browser")
	}
	return m
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// 回傳要用的瀏覽器路徑；"" 表示改用系統預設瀏覽器
func findBrowser() string {
	paths := browserPaths()
	order := []string{"chrome", "edge", "brave", "chromium"}
	pref := browserPref()
	switch strings.ToLower(pref) {
	case "":
	case "default", "system", "預設":
		return ""
	case "chrome", "google chrome", "edge", "msedge", "microsoft edge", "brave", "chromium":
		k := strings.ToLower(pref)
		switch k {
		case "google chrome":
			k = "chrome"
		case "msedge", "microsoft edge":
			k = "edge"
		}
		for _, c := range paths[k] {
			if isFile(c) {
				return c
			}
		}
		log.Println("browser.txt 指定的瀏覽器找不到：", pref, "，改用其他瀏覽器")
	default:
		if !filepath.IsAbs(pref) { // 例如隨身碟上的 Chrome\chrome.exe：以程式所在資料夾為準
			pref = filepath.Join(exeDir(), pref)
		}
		if isFile(pref) {
			return pref
		}
		log.Println("browser.txt 指定的路徑不存在：", pref, "，改用其他瀏覽器")
	}
	for _, k := range order {
		for _, c := range paths[k] {
			if isFile(c) {
				return c
			}
		}
	}
	return ""
}

func openWindow(u string) {
	if os.Getenv("LEDGER_NO_BROWSER") != "" {
		return
	}
	if b := findBrowser(); b != "" {
		cacheDir, err := os.UserCacheDir()
		if err != nil {
			cacheDir = os.TempDir()
		}
		prof := strings.ToLower(strings.TrimSuffix(filepath.Base(b), filepath.Ext(b)))
		prof = strings.NewReplacer(" ", "-", "/", "-", "\\", "-").Replace(prof)
		profile := filepath.Join(cacheDir, appName, "window-"+prof)
		cmd := exec.Command(b, "--app="+u, "--user-data-dir="+profile, "--no-first-run",
			"--no-default-browser-check", "--window-size=1280,860", "--disable-features=Translate")
		hideConsole(cmd)
		if cmd.Start() == nil {
			go cmd.Wait()
			return
		}
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		cmd = exec.Command("open", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	hideConsole(cmd)
	_ = cmd.Start()
}

/* ---------------- 主程式 ---------------- */

// 檢查某個埠上是否已經有「使用同一個資料夾」的資產總帳在執行
func alreadyRunning(port int) bool {
	if port <= 0 {
		return false
	}
	c := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping", port))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var v map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&v)
	return v["app"] == appName && v["dataDir"] == dataDir
}

func watchdog() {
	start := time.Now()
	lastTick := time.Now().Round(0) // Round(0) 去掉單調時鐘，用牆上時間判斷電腦是否睡眠過
	for range time.Tick(2 * time.Second) {
		now := time.Now().Round(0)
		if now.Sub(lastTick) > 30*time.Second {
			// 電腦剛從睡眠醒來：給視窗時間恢復，不要誤判成視窗已關閉
			beatMu.Lock()
			if everBeat {
				lastBeat = time.Now()
			}
			beatMu.Unlock()
		}
		lastTick = now
		beatMu.Lock()
		eb, lb, bye := everBeat, lastBeat, byeAt
		beatMu.Unlock()
		switch {
		case !eb && time.Since(start) > 10*time.Minute:
			os.Exit(0) // 從沒打開過介面
		case !bye.IsZero() && time.Since(bye) > 20*time.Second && lb.Before(bye):
			os.Exit(0) // 視窗關閉
		case eb && time.Since(lb) > 10*time.Minute:
			os.Exit(0) // 介面已經不在了
		}
	}
}

func openLog() {
	p := filepath.Join(dataDir, "app.log")
	if st, err := os.Stat(p); err == nil && st.Size() > 1<<20 {
		_ = os.Rename(p, p+".old")
	}
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		log.SetOutput(f)
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "web" {
		runWeb()
		return
	}
	dataDir = chooseDataDir()
	dataFile = filepath.Join(dataDir, "portfolio_data.json")
	_ = os.MkdirAll(dataDir, 0o700)
	portFile := filepath.Join(dataDir, ".port")

	// 同一個資料夾已經有程式在跑：只再開一個視窗，不要開第二個程式寫同一個檔案
	if b, err := os.ReadFile(portFile); err == nil {
		if p, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && alreadyRunning(p) {
			openWindow(fmt.Sprintf("http://127.0.0.1:%d/", p))
			return
		}
	}
	if alreadyRunning(defaultPort) {
		openWindow(fmt.Sprintf("http://127.0.0.1:%d/", defaultPort))
		return
	}
	openLog()

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", defaultPort))
	if err != nil {
		// 快速點兩下時，另一個資產總帳可能剛綁好 8765 還沒開始回應：稍等再確認一次，避免兩個程式寫同一個檔案
		for i := 0; i < 5; i++ {
			time.Sleep(200 * time.Millisecond)
			if alreadyRunning(defaultPort) {
				openWindow(fmt.Sprintf("http://127.0.0.1:%d/", defaultPort))
				return
			}
		}
		// 8765 被別的程式（或另一個隨身碟上的資產總帳）佔用：改用隨機埠
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Fatal(err)
		}
	}
	listenPort = ln.Addr().(*net.TCPAddr).Port
	_ = os.WriteFile(portFile, []byte(strconv.Itoa(listenPort)), 0o644)
	addr := fmt.Sprintf("http://127.0.0.1:%d/", listenPort)
	log.Println("資產總帳啟動：", addr, "資料夾：", dataDir)
	fmt.Println("資產總帳已啟動：", addr)
	fmt.Println("資料夾：", dataDir)
	fmt.Println("關閉資產總帳視窗後，程式會自動結束。")
	go watchdog()
	go func() {
		time.Sleep(300 * time.Millisecond)
		openWindow(addr)
	}()
	srv := &http.Server{Handler: handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.Serve(ln))
}
