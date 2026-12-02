// VLESS-шлюз — VLESS из «Трафика», вынесенный с роутера в Docker (Synology и др.).
//
// Keenetic подключается к нему своим «Прокси-клиентом» (Proxy0 → адрес:1080),
// маршруты к нужным сетям ставит «Трафик» на роутере. Всё шифрование
// (Reality/TLS, сотни соединений офиса) — здесь, на процессоре NAS.
//
//   - вход SOCKS5/HTTP :1080 — только с адресов из «Принимать с» (по умолчанию
//     частные сети; рекомендуется адрес роутера), по желанию — логин/пароль;
//   - панель :8090 — пароль задаётся при первом входе; подписка в панели не
//     показывается и в журналах скрыта;
//   - GET /api/health — состояние для «Трафика» (без секретов);
//   - GET /api/hosts — адреса серверов VLESS (чтобы «Трафик» не завернул их
//     в сам шлюз), только с разрешённых адресов или после входа.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"


	"traflog/vless"
)

const version = "1.0.0"

//go:embed index.html
var indexHTML []byte

type gwConf struct {
	Vless     vless.Conf `json:"vless"`
	PanelHash string     `json:"panel_hash,omitempty"`
	Secret    string     `json:"secret"`
}

type gw struct {
	dir  string
	mu   sync.Mutex
	cfg  gwConf
	eng  *vless.Engine
	logs *ring

	rateMu sync.Mutex
	rate   [2]float64 // байт/с: к устройствам, от устройств
	peak   float64

	failMu sync.Mutex
	fails  map[string][]time.Time
}

const defaultAllow = "192.168.11.172/32"

func main() {
	data := flag.String("data", envOr("GW_DATA", "/data"), "папка данных")
	panel := flag.String("panel", envOr("GW_PANEL", ":8090"), "адрес панели")
	showVer := flag.Bool("version", false, "версия")
	flag.Parse()
	if *showVer {
		println("vlessgw " + version)
		return
	}
	os.MkdirAll(*data, 0o700)
	g := &gw{dir: *data, logs: newRing(400), fails: map[string][]time.Time{}}
	log.SetOutput(io.MultiWriter(os.Stderr, g.logs))
	log.SetFlags(log.LstdFlags)
	g.load()
	g.eng = vless.New(*data, g.vcfg)
	g.eng.Send = func(down bool, text string) { log.Printf("vless: %s", text) }

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go g.eng.Run(ctx)
	go g.meterLoop(ctx)

	hs := &http.Server{Addr: *panel, Handler: g.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		log.Printf("VLESS-шлюз %s: панель %s, данные %s", version, *panel, *data)
		if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	hs.Shutdown(sctx)
	g.eng.Stop()
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func (g *gw) path() string { return filepath.Join(g.dir, "gw.json") }

func (g *gw) load() {
	if b, err := os.ReadFile(g.path()); err == nil {
		json.Unmarshal(b, &g.cfg)
	}
	ch := false
	if g.cfg.Secret == "" {
		var r [32]byte
		rand.Read(r[:])
		g.cfg.Secret, ch = hex.EncodeToString(r[:]), true
	}
	if g.cfg.Vless.Port == 0 && g.cfg.Vless.Sub == "" && g.cfg.Vless.Links == "" { // первый запуск
		g.cfg.Vless = vless.Default()
		g.cfg.Vless.Enabled = true
		g.cfg.Vless.Listen = envOr("GW_LISTEN", "127.0.0.1")
		g.cfg.Vless.Port = 18080
		g.cfg.Vless.AllowFrom = defaultAllow
		ch = true
	}
	if vless.Fix(&g.cfg.Vless) {
		ch = true
	}
	if ch {
		g.save()
	}
}

func (g *gw) save() error {
	b, _ := json.MarshalIndent(g.cfg, "", "  ")
	tmp := g.path() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, g.path())
}

func (g *gw) vcfg() vless.Conf {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.Vless
}

// скорость — раз в 2 секунды по счётчикам sing-box
func (g *gw) meterLoop(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	var lu, ld int64
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			up, down, _ := g.eng.Counters()
			sec := now.Sub(last).Seconds()
			if sec > 0 && up >= lu && down >= ld {
				g.rateMu.Lock()
				g.rate = [2]float64{float64(down-ld) / sec, float64(up-lu) / sec}
				if g.rate[0] > g.peak {
					g.peak = g.rate[0]
				}
				g.rateMu.Unlock()
			}
			lu, ld, last = up, down, now
		}
	}
}

// ---------- журнал в памяти (для панели), ссылки подписки скрыты

type ring struct {
	mu    sync.Mutex
	lines []string
	max   int
}

func newRing(n int) *ring { return &ring{max: n} }

var reURL = regexp.MustCompile(`(https?://[^/\s"]+/)[^\s"]+`)

func (r *ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		r.lines = append(r.lines, reURL.ReplaceAllString(l, "${1}***"))
	}
	if len(r.lines) > r.max {
		r.lines = r.lines[len(r.lines)-r.max:]
	}
	return len(p), nil
}

func (r *ring) tail(n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n > len(r.lines) {
		n = len(r.lines)
	}
	return append([]string(nil), r.lines[len(r.lines)-n:]...)
}

// ---------- вход в панель

const pbkdf2Iter = 60000

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	key, _ := pbkdf2.Key(sha256.New, pw, salt, pbkdf2Iter, 32)
	enc := base64.RawStdEncoding
	return "pbkdf2$" + enc.EncodeToString(salt) + "$" + enc.EncodeToString(key)
}

func checkPassword(hash, pw string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 3 || parts[0] != "pbkdf2" {
		return false
	}
	enc := base64.RawStdEncoding
	salt, e1 := enc.DecodeString(parts[1])
	want, e2 := enc.DecodeString(parts[2])
	if e1 != nil || e2 != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, pbkdf2Iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

const cookieName = "vgw"

func (g *gw) sign(exp int64) string {
	g.mu.Lock()
	m := hmac.New(sha256.New, []byte(g.cfg.Secret))
	m.Write([]byte(g.cfg.PanelHash))
	g.mu.Unlock()
	m.Write([]byte(time.Unix(exp, 0).UTC().Format(time.RFC3339)))
	return hex.EncodeToString(m.Sum(nil))
}

func (g *gw) authed(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	exp, sig, ok := strings.Cut(c.Value, ".")
	if !ok {
		return false
	}
	t, err := time.Parse("20060102150405", exp)
	if err != nil || time.Now().After(t) {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(g.sign(t.Unix())))
}

func (g *gw) setCookie(w http.ResponseWriter) {
	t := time.Now().Add(30 * 24 * time.Hour).UTC().Truncate(time.Second)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: t.Format("20060102150405") + "." + g.sign(t.Unix()),
		Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Expires: t})
}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// fromAllowed — запрос с адреса, которому открыт вход шлюза (роутер).
func (g *gw) fromAllowed(r *http.Request) bool {
	ip := net.ParseIP(clientIP(r))
	if ip == nil {
		return false
	}
	allow := g.vcfg().AllowFrom
	if strings.TrimSpace(allow) == "" {
		return ip.IsPrivate() || ip.IsLoopback()
	}
	for _, f := range strings.FieldsFunc(allow, func(r rune) bool { return r == ',' || r == ' ' || r == ';' || r == '\n' }) {
		if _, n, err := net.ParseCIDR(f); err == nil && n.Contains(ip) {
			return true
		}
		if x := net.ParseIP(f); x != nil && x.Equal(ip) {
			return true
		}
	}
	return false
}

func (g *gw) tooMany(ip string) bool {
	g.failMu.Lock()
	defer g.failMu.Unlock()
	var keep []time.Time
	for _, t := range g.fails[ip] {
		if time.Since(t) < 10*time.Minute {
			keep = append(keep, t)
		}
	}
	g.fails[ip] = keep
	return len(keep) >= 5
}

func (g *gw) fail(ip string) {
	g.failMu.Lock()
	g.fails[ip] = append(g.fails[ip], time.Now())
	g.failMu.Unlock()
}

// ---------- HTTP

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (g *gw) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Write(indexHTML)
	})
	mux.HandleFunc("GET /api/health", g.apiHealth)
	mux.HandleFunc("GET /api/hosts", g.apiHosts)
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		set := g.cfg.PanelHash != ""
		g.mu.Unlock()
		writeJSON(w, 200, map[string]any{"authed": g.authed(r), "password_set": set, "version": version})
	})
	mux.HandleFunc("POST /api/login", g.apiLogin)
	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1})
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/status", g.auth(g.apiStatus))
	mux.HandleFunc("POST /api/settings", g.auth(g.apiSettings))
	mux.HandleFunc("POST /api/select", g.auth(g.apiSelect))
	mux.HandleFunc("POST /api/test", g.auth(func(w http.ResponseWriter, r *http.Request) {
		if err := g.eng.TestNow(r.Context()); err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		g.apiStatus(w, r)
	}))
	mux.HandleFunc("POST /api/reload", g.auth(func(w http.ResponseWriter, r *http.Request) {
		g.eng.Reload(true)
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/password", g.auth(g.apiPassword))
	return mux
}

func (g *gw) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !g.authed(r) {
			writeJSON(w, 401, map[string]string{"error": "auth"})
			return
		}
		h(w, r)
	}
}

func (g *gw) apiLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in)
	ip := clientIP(r)
	if g.tooMany(ip) {
		writeJSON(w, 429, map[string]string{"error": "Слишком много попыток — подождите 10 минут"})
		return
	}
	g.mu.Lock()
	hash := g.cfg.PanelHash
	g.mu.Unlock()
	if hash == "" { // первый вход — задаём пароль
		if len([]rune(in.Password)) < 8 {
			writeJSON(w, 400, map[string]string{"error": "Пароль — не короче 8 символов"})
			return
		}
		g.mu.Lock()
		g.cfg.PanelHash = hashPassword(in.Password)
		err := g.save()
		g.mu.Unlock()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		log.Printf("панель: пароль задан (%s)", ip)
		g.setCookie(w)
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	if !checkPassword(hash, in.Password) {
		g.fail(ip)
		log.Printf("панель: неверный пароль с %s", ip)
		writeJSON(w, 401, map[string]string{"error": "Неверный пароль"})
		return
	}
	g.setCookie(w)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (g *gw) apiPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Old, New string
	}
	json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in)
	g.mu.Lock()
	defer g.mu.Unlock()
	if !checkPassword(g.cfg.PanelHash, in.Old) {
		writeJSON(w, 400, map[string]string{"error": "Текущий пароль неверный"})
		return
	}
	if len([]rune(in.New)) < 8 {
		writeJSON(w, 400, map[string]string{"error": "Новый пароль — не короче 8 символов"})
		return
	}
	g.cfg.PanelHash = hashPassword(in.New)
	g.save()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

type health struct {
	OK       bool    `json:"ok"` // работает и есть живой сервер
	Running  bool    `json:"running"`
	Version  string  `json:"version"`
	Now      string  `json:"now,omitempty"`
	Delay    int     `json:"delay"` // мс, лучший живой сервер
	Alive    int     `json:"alive"`
	Total    int     `json:"total"`
	Conns    int     `json:"conns"`
	DownBps  float64 `json:"down_bps"`
	UpBps    float64 `json:"up_bps"`
	Listen   string  `json:"listen,omitempty"`
	Error    string  `json:"error,omitempty"`
	HasSub   bool    `json:"has_sub"`
	AuthUser bool    `json:"auth_user"` // на входе нужен логин/пароль
}

func (g *gw) health() health {
	st := g.eng.Status()
	_, _, conns := g.eng.Counters()
	h := health{Running: st.Running, Version: version, Now: st.Now, Total: len(st.Servers), Conns: conns,
		Listen: st.Listen, Error: st.Error, HasSub: st.HasSub, AuthUser: g.vcfg().User != ""}
	for _, s := range st.Servers {
		if s.Delay > 0 && !s.Down {
			h.Alive++
			if h.Delay == 0 || s.Delay < h.Delay {
				h.Delay = s.Delay
			}
		}
	}
	g.rateMu.Lock()
	h.DownBps, h.UpBps = g.rate[0], g.rate[1]
	g.rateMu.Unlock()
	h.OK = h.Running && (h.Alive > 0 || h.Total > 0 && st.AllDownFor == 0)
	return h
}

func (g *gw) apiHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, g.health())
}

func (g *gw) apiHosts(w http.ResponseWriter, r *http.Request) {
	if !g.fromAllowed(r) && !g.authed(r) {
		writeJSON(w, 403, map[string]string{"error": "доступ только с разрешённых адресов"})
		return
	}
	writeJSON(w, 200, map[string]any{"hosts": g.eng.ServerHosts()})
}

func (g *gw) apiStatus(w http.ResponseWriter, r *http.Request) {
	c := g.vcfg()
	g.rateMu.Lock()
	peak := g.peak
	g.rateMu.Unlock()
	writeJSON(w, 200, map[string]any{
		"status": g.eng.Status(), "health": g.health(), "peak_bps": peak,
		"settings": map[string]any{
			"has_sub": c.Sub != "", "sub_host": maskedHost(c.Sub), "has_links": c.Links != "",
			"exclude": c.Exclude, "allow_from": c.AllowFrom, "port": c.Port,
			"user": c.User, "has_pass": c.Pass != "", "test_min": c.TestMin, "refresh_hours": c.RefreshHours,
		},
		"log": g.logs.tail(80),
	})
}

func maskedHost(u string) string {
	if u == "" {
		return ""
	}
	return vless.MaskSub(u)
}

func (g *gw) apiSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Sub          *string `json:"subscription"`
		Links        *string `json:"links"`
		Exclude      *string `json:"exclude"`
		AllowFrom    *string `json:"allow_from"`
		Port         *int    `json:"port"`
		User         *string `json:"user"`
		Pass         *string `json:"pass"`
		TestMin      *int    `json:"test_min"`
		RefreshHours *int    `json:"refresh_hours"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in); err != nil {
		writeJSON(w, 400, map[string]string{"error": "неверный запрос"})
		return
	}
	g.mu.Lock()
	c := g.cfg.Vless
	if in.Sub != nil {
		s := strings.TrimSpace(*in.Sub)
		if s != "" && !strings.HasPrefix(s, "https://") {
			g.mu.Unlock()
			writeJSON(w, 400, map[string]string{"error": "Ссылка подписки должна начинаться с https://"})
			return
		}
		c.Sub = s
	}
	if in.Links != nil {
		c.Links = strings.TrimSpace(*in.Links)
	}
	if in.Exclude != nil {
		if _, err := regexp.Compile(*in.Exclude); err != nil {
			g.mu.Unlock()
			writeJSON(w, 400, map[string]string{"error": "Исключения: " + err.Error()})
			return
		}
		c.Exclude, c.ExcludeSet = *in.Exclude, true
	}
	if in.AllowFrom != nil {
		c.AllowFrom = strings.TrimSpace(*in.AllowFrom)
	}
	if in.Port != nil && *in.Port > 0 && *in.Port < 65536 {
		c.Port = *in.Port
	}
	if in.User != nil {
		c.User = strings.TrimSpace(*in.User)
		if c.User == "" {
			c.Pass = ""
		}
	}
	if in.Pass != nil && *in.Pass != "" {
		c.Pass = *in.Pass
	}
	if in.TestMin != nil && *in.TestMin > 0 {
		c.TestMin = *in.TestMin
	}
	if in.RefreshHours != nil && *in.RefreshHours > 0 {
		c.RefreshHours = *in.RefreshHours
	}
	c.Enabled, c.Listen = true, envOr("GW_LISTEN", "127.0.0.1")
	vless.Fix(&c)
	g.cfg.Vless = c
	err := g.save()
	g.mu.Unlock()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	log.Printf("панель: настройки сохранены (%s)", clientIP(r))
	g.eng.Reload(in.Sub != nil || in.Links != nil)
	g.apiStatus(w, r)
}

func (g *gw) apiSelect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tag string `json:"tag"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in)
	if err := g.eng.Select(in.Tag); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	g.mu.Lock()
	g.cfg.Vless.Selected = in.Tag
	if in.Tag == "auto" {
		g.cfg.Vless.Selected = ""
	}
	g.save()
	g.mu.Unlock()
	g.apiStatus(w, r)
}
