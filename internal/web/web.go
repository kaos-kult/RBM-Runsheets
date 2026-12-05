// Package web serves the management pages on the management VLAN (design
// section 8): server-rendered HTML, plain CSS, no front-end build step.
package web

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"rbm/internal/clock"
	"rbm/internal/model"
	"rbm/internal/server"
	"rbm/internal/store"
)

//go:embed templates/*.html static/*
var files embed.FS

// User is a management sign-in (design 8). Stored as an entity of kind "user".
type User struct {
	Name string `json:"name"`
	Role string `json:"role"` // admin / manager
	Salt string `json:"salt"`
	Hash string `json:"hash"`
}

const kindUser = "user"
const pbkdf2Iter = 210_000

func hashPassword(pw, salt string) string {
	k, err := pbkdf2.Key(sha256.New, pw, []byte(salt), pbkdf2Iter, 32)
	if err != nil {
		panic(err)
	}
	return hex.EncodeToString(k)
}

// SetUser creates or updates a user with a new password.
func SetUser(db *store.Server, name, role, password, by string) error {
	if name == "" || len(password) < 8 {
		return fmt.Errorf("a name and a password of at least 8 characters are needed")
	}
	if role != "admin" && role != "manager" {
		return fmt.Errorf("role must be admin or manager")
	}
	salt := randomHex(16)
	return db.PutEntity(kindUser, strings.ToLower(name), User{Name: name, Role: role, Salt: salt, Hash: hashPassword(password, salt)}, by)
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

type session struct {
	user    User
	expires time.Time
}

// App is the management web application.
type App struct {
	S    *server.Server
	tmpl *template.Template

	mu       sync.Mutex
	sessions map[string]session
}

// New builds the app around a running server.
func New(s *server.Server) (*App, error) {
	t, err := template.New("").Funcs(funcs).ParseFS(files, "templates/*.html")
	if err != nil {
		return nil, err
	}
	return &App{S: s, tmpl: t, sessions: map[string]session{}}, nil
}

var funcs = template.FuncMap{
	"mmss": func(ms int) string {
		s := (ms + 500) / 1000
		return fmt.Sprintf("%d:%02d", s/60, s%60)
	},
	"secs":  func(ms int) string { return fmt.Sprintf("%.1f", float64(ms)/1000) },
	"local": func(t time.Time) string { return fmtLocal(t) },
	"day": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(clock.Sydney).Format("Mon 2 Jan")
	},
	"hm":    func(t time.Time) string { return t.In(clock.Sydney).Format("15:04") },
	"label": func(t time.Time) string { return clock.Label(t) },
	"pct": func(a, b int) string {
		if b == 0 {
			return "–"
		}
		return fmt.Sprintf("%.0f%%", 100*float64(a)/float64(b))
	},
	"heat": func(ms, target int) template.CSS {
		if ms <= 0 {
			return "background:#f3ecd9;color:#9c8a6a"
		}
		if ms > model.HardCapMS {
			return "background:#b3261e;color:#fff"
		}
		if ms > target {
			return "background:#e8a33d;color:#111"
		}
		f := math.Min(1, float64(ms)/float64(target))
		g := int(236 - 170*f)
		col := "#111"
		if f > 0.7 {
			col = "#fff"
		}
		// cream to walnut, to match the valve-radio look
		return template.CSS(fmt.Sprintf("background:rgb(%d,%d,%d);color:%s", int(250-150*f), g, int(205-170*f), col))
	},
	"join": strings.Join,
	"add":  func(a, b int) int { return a + b },
	"sub":  func(a, b int) int { return a - b },
	"dateIn": func(d clock.Date) string {
		if d.IsZero() {
			return ""
		}
		return d.String()
	},
	"gain":  func(g float64) string { return fmt.Sprintf("%+.1f dB", g) },
	"oneDP": func(v float64) string { return fmt.Sprintf("%.1f", v) },
	"query": url.QueryEscape,
	"list":  func(v ...string) []string { return v },
	// Plain names for stored codes, so the pages never show "programme_promo".
	"kindName":     func(k model.Kind) string { return kindName(k) },
	"groupName":    groupName,
	"strengthName": func(s model.Strength) string { return strengthName[s] },
	"variantName":  func(v string) string { return variantName[v] },
	"stateName":    func(s string) string { return stateName(s) },
	"studioName":   studioName,
	"modeName": func(m model.PromoMode) string {
		if m == model.Manual {
			return "Manual"
		}
		return "Automatic"
	},
	"niceDate": func(d clock.Date) string {
		if d.IsZero() {
			return ""
		}
		return clock.At(d, 12*60).Format("Mon 2 Jan 2006")
	},
	"navItems": func() [][3]string {
		return [][3]string{{"This week", "/", "dashboard"}, {"Deals", "/deals", "deals"}, {"Recordings", "/recordings", "recordings"},
			{"Programmes", "/programmes", "programmes"}, {"Plan", "/plan", "plan"}, {"Log", "/log", "log"},
			{"Compliance", "/compliance", "compliance"}, {"Reports", "/reports", "reports"}, {"Settings", "/settings", "settings"}}
	},
}

func fmtLocal(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.In(clock.Sydney).Format("Mon 2 Jan 15:04")
}

// Handler is the management site.
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServerFS(files))
	mux.HandleFunc("GET /login", a.loginPage)
	mux.HandleFunc("POST /login", a.login)
	mux.HandleFunc("POST /logout", a.logout)

	page := func(pattern string, h func(w http.ResponseWriter, r *http.Request, u User)) {
		mux.HandleFunc(pattern, a.auth(h, "manager"))
	}
	admin := func(pattern string, h func(w http.ResponseWriter, r *http.Request, u User)) {
		mux.HandleFunc(pattern, a.auth(h, "admin"))
	}
	page("GET /{$}", a.dashboard)
	page("GET /deals", a.deals)
	page("GET /deals/{id}", a.dealForm)
	page("POST /deals/{id}", a.dealSave)
	page("POST /deals/{id}/confirm", a.dealConfirm)
	page("GET /recordings", a.recordings)
	page("POST /recordings/upload", a.recordingUpload)
	page("GET /recordings/{id}", a.recordingForm)
	page("POST /recordings/{id}", a.recordingSave)
	page("POST /recordings/{id}/status", a.recordingStatus)
	page("POST /recordings-confirm", a.recordingsConfirm)
	page("GET /audio/{sha}", a.audio)
	page("GET /programmes", a.programmes)
	page("GET /programmes/{id}", a.programmeForm)
	page("POST /programmes/{id}", a.programmeSave)
	page("POST /programmes/{id}/reset-mode", a.programmeResetMode)
	page("POST /programmes/{id}/end", a.programmeEnd)
	page("POST /guide/check", a.guideCheck)
	page("POST /guide/apply", a.guideApply)
	page("POST /guide/ignore", a.guideIgnore)
	page("POST /changes", a.changeAdd)
	page("POST /changes/delete", a.changeDelete)
	page("GET /plan", a.planPage)
	page("GET /plan/hour", a.planHour)
	page("GET /log", a.logPage)
	page("POST /log/note", a.logNote)
	page("POST /reports/done", a.reportDone)
	page("GET /compliance", a.compliance)
	page("GET /reports", a.reports)
	page("GET /reports/sponsor", a.sponsorReport)
	page("GET /reports/week", a.weekReport)
	page("GET /settings", a.settingsPage)
	page("GET /help", func(w http.ResponseWriter, r *http.Request, u User) { a.renderTitled(w, "help", "Help", nil, &u) })
	page("POST /settings", a.settingsSave)
	admin("GET /players", a.playersPage)
	admin("POST /players/{id}", a.playerSave)
	admin("GET /users", a.usersPage)
	admin("POST /users", a.userSave)
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		h.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------- auth

const cookieName = "rbm_session"

func (a *App) auth(h func(http.ResponseWriter, *http.Request, User), role string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		var u User
		ok := false
		if err == nil {
			a.mu.Lock()
			s, found := a.sessions[c.Value]
			if found && time.Now().Before(s.expires) {
				s.expires = time.Now().Add(12 * time.Hour)
				a.sessions[c.Value] = s
				u, ok = s.user, true
			}
			a.mu.Unlock()
		}
		if !ok {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		if role == "admin" && u.Role != "admin" {
			http.Error(w, "Only an administrator can open this page.", http.StatusForbidden)
			return
		}
		// Changes must come from these pages: same-origin POSTs only.
		if r.Method == http.MethodPost {
			if o := r.Header.Get("Origin"); o != "" && !sameHost(o, r.Host) {
				http.Error(w, "Request from another site refused.", http.StatusForbidden)
				return
			}
		}
		h(w, r, u)
	}
}

func sameHost(origin, host string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Host == host
}

func (a *App) loginPage(w http.ResponseWriter, r *http.Request) {
	a.render(w, "login", map[string]any{"Next": r.URL.Query().Get("next"), "Error": r.URL.Query().Get("e")}, nil)
}

func (a *App) login(w http.ResponseWriter, r *http.Request) {
	name := strings.ToLower(strings.TrimSpace(r.FormValue("name")))
	var u User
	found, _ := a.S.DB.GetEntity(kindUser, name, &u)
	if !found || subtle.ConstantTimeCompare([]byte(hashPassword(r.FormValue("password"), u.Salt)), []byte(u.Hash)) != 1 {
		time.Sleep(time.Second) // slow down guessing
		http.Redirect(w, r, "/login?e=1&next="+url.QueryEscape(r.FormValue("next")), http.StatusSeeOther)
		return
	}
	tok := randomHex(32)
	a.mu.Lock()
	a.sessions[tok] = session{user: u, expires: time.Now().Add(12 * time.Hour)}
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	next := r.FormValue("next")
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		next = "/"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (a *App) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		a.mu.Lock()
		delete(a.sessions, c.Value)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// ---------------------------------------------------------------- rendering

type pageData struct {
	Title string
	Nav   string
	User  *User
	Flash string
	Data  any
}

func (a *App) render(w http.ResponseWriter, name string, data any, u *User) {
	a.renderTitled(w, name, "", data, u)
}

func (a *App) renderTitled(w http.ResponseWriter, name, title string, data any, u *User) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	pd := pageData{Title: title, Nav: name, User: u, Data: data}
	if err := a.tmpl.ExecuteTemplate(w, name, pd); err != nil {
		http.Error(w, "page error: "+err.Error(), 500)
	}
}

func (a *App) fail(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// back redirects to a page with a short message.
func back(w http.ResponseWriter, r *http.Request, to, msg string) {
	sep := "?"
	if strings.Contains(to, "?") {
		sep = "&"
	}
	http.Redirect(w, r, to+sep+"msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func formInt(r *http.Request, name string) int {
	v, _ := strconv.Atoi(strings.TrimSpace(r.FormValue(name)))
	return v
}

func formFloat(r *http.Request, name string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue(name)), 64)
	return v
}

func formDate(r *http.Request, name string) (clock.Date, error) {
	return clock.ParseDate(strings.TrimSpace(r.FormValue(name)))
}

// formList reads a list field: one value per item (the programme pickers), or
// items separated by ";" in one box. Repeats are dropped.
func formList(r *http.Request, name string) []string {
	_ = r.ParseForm()
	var out []string
	seen := map[string]bool{}
	for _, v := range r.Form[name] {
		for _, p := range strings.Split(v, ";") {
			if p = strings.TrimSpace(p); p != "" && !seen[strings.ToLower(p)] {
				seen[strings.ToLower(p)] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// weekParam reads ?week=YYYY-MM-DD, defaulting to the current broadcast week.
func weekParam(r *http.Request, now time.Time) clock.Date {
	if d, err := clock.ParseDate(r.URL.Query().Get("week")); err == nil && !d.IsZero() {
		return clock.WeekOf(d)
	}
	return clock.WeekOf(clock.BroadcastDay(now))
}

func sortedKeys[V any](m map[string]V) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}
