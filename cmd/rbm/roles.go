package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"rbm/internal/importer"
	"rbm/internal/link"
	"rbm/internal/model"
	"rbm/internal/player"
	"rbm/internal/server"
	"rbm/internal/store"
	"rbm/internal/supervise"
	"rbm/internal/textfile"
	"rbm/internal/web"
	"rbm/internal/winaudio"
)

// Config is rbm.json (design 15.1). One file per machine.
type Config struct {
	Role   string        `json:"role"` // server / player
	Server server.Config `json:"server"`
	Player PlayerConfig  `json:"player"`
	path   string
}

// PlayerConfig is a studio PC's settings, written by `rbm pair`.
type PlayerConfig struct {
	ID      string `json:"id"`
	Studio  string `json:"studio"`
	Listen  string `json:"listen"`  // sync endpoint, e.g. ":8710"
	Key     string `json:"key"`     // hex key shared with the server
	PeerKey string `json:"peerKey"` // hex key shared with the other studio (design 7.4)
	DataDir string `json:"dataDir"`
	// PeerAddress is the other studio PC's sync address, e.g. 10.0.2.12:8710.
	PeerAddress string `json:"peerAddress"`
	// UIListen is the studio screen, on this PC only (design 14).
	UIListen string `json:"uiListen"`
	// Audio is "default" (the PC's default output) or "none" (testing).
	Audio string `json:"audio"`
	// Screen is how the studio screen opens on Windows: "kiosk" (full screen,
	// the default) or "window" (a normal window that can be moved and
	// minimised, for a PC presenters also use for other things).
	Screen string `json:"screen"`
	// Kiosk overrides the browser command entirely. Empty finds Brave, Chrome
	// or Edge on Windows and opens no browser elsewhere; ["none"] turns it off.
	Kiosk []string `json:"kiosk"`
}

func loadConfig(path string) (*Config, error) {
	b, err := textfile.Read(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.path = path
	base := filepath.Dir(path)
	abs := func(p *string, def string) {
		if *p == "" {
			*p = def
		}
		if !filepath.IsAbs(*p) {
			*p = filepath.Join(base, *p)
		}
	}
	abs(&c.Server.DataDir, "data")
	abs(&c.Player.DataDir, "data")
	if c.Player.Listen == "" {
		c.Player.Listen = ":8710"
	}
	if c.Server.Listen == "" {
		c.Server.Listen = "127.0.0.1:8700"
	}
	return &c, nil
}

func fail(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "rbm:", err)
		os.Exit(1)
	}
}

func openServerDB(c *Config) *store.Server {
	db, err := store.OpenServer(filepath.Join(c.Server.DataDir, "rbm.db"))
	fail(err)
	return db
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

// rbm server --config rbm.json
func runServer(args []string) {
	fs := flag.NewFlagSet("server", flag.ExitOnError)
	cfgPath := fs.String("config", "rbm.json", "config file")
	fs.Parse(args)
	c, err := loadConfig(*cfgPath)
	fail(err)
	setupLogging(c, "server")
	db := openServerDB(c)
	defer db.Close()
	s := server.New(c.Server, db, log.New(logOut, "rbm server ", log.LstdFlags))
	ctx, stop := signalContext()
	defer stop()
	app, err := web.New(s)
	fail(err)
	hs := &http.Server{Addr: c.Server.Listen, Handler: app.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		// At boot the NUC's address may not exist yet, so keep trying instead
		// of giving up: the planner and sync carry on meanwhile.
		ln, err := net.Listen("tcp", c.Server.Listen)
		for waited := 0; err != nil; waited++ {
			if waited%12 == 0 {
				s.Log.Printf("management pages can't listen on %s yet (%v); retrying", c.Server.Listen, err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			ln, err = net.Listen("tcp", c.Server.Listen)
		}
		s.Log.Printf("management pages on http://%s", c.Server.Listen)
		if err := hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			s.Log.Printf("management pages: %v", err)
		}
	}()
	go func() { <-ctx.Done(); hs.Shutdown(context.Background()) }()
	s.Log.Printf("version %s, data in %s", version, c.Server.DataDir)
	fail(s.Run(ctx))
}

// rbm user --config rbm.json --name Alice --role admin   (password read from standard input)
func runUser(args []string) {
	fs := flag.NewFlagSet("user", flag.ExitOnError)
	cfgPath := fs.String("config", "rbm.json", "server config file")
	name := fs.String("name", "", "user name")
	role := fs.String("role", "manager", "admin or manager")
	fs.Parse(args)
	c, err := loadConfig(*cfgPath)
	fail(err)
	fmt.Fprint(os.Stderr, "Password (at least 8 characters): ")
	var pw string
	fmt.Scanln(&pw)
	db := openServerDB(c)
	defer db.Close()
	fail(web.SetUser(db, *name, *role, pw, "rbm user"))
	fmt.Fprintf(os.Stderr, "User %s saved.\n", *name)
}

// rbm player --config rbm.json
// Runs the supervisor, which keeps the player worker and the kiosk browser
// running (design 6.1). `--worker` is the player itself.
func runPlayer(args []string) {
	fs := flag.NewFlagSet("player", flag.ExitOnError)
	cfgPath := fs.String("config", "rbm.json", "config file")
	worker := fs.Bool("worker", false, "run the player itself (started by the supervisor)")
	background := fs.Bool("background", false, "no console window (how the start-up task runs it)")
	fs.Parse(args)
	c, err := loadConfig(*cfgPath)
	fail(err)
	if c.Player.UIListen == "" {
		c.Player.UIListen = "127.0.0.1:8711"
	}
	if *worker {
		setupLogging(c, "player")
		runPlayerWorker(c)
		return
	}
	setupLogging(c, "supervisor")
	if *background {
		// No console window for a presenter to close, which would stop the player.
		hideConsole()
	}
	exe, err := os.Executable()
	fail(err)
	kiosk := c.Player.Kiosk
	if len(kiosk) == 0 && runtime.GOOS == "windows" {
		if b := findBrowser(); b != "" {
			kiosk = screenCommand(b, "http://"+c.Player.UIListen, filepath.Join(c.Player.DataDir, "browser"), c.Player.Screen)
		} else {
			log.Printf("no Brave, Chrome or Edge found: the studio screen won't open by itself (open http://%s)", c.Player.UIListen)
		}
	}
	if len(kiosk) == 1 && kiosk[0] == "none" {
		kiosk = nil
	}
	ctx, stop := signalContext()
	defer stop()
	fail(supervise.Run(ctx, supervise.Options{Worker: []string{exe, "player", "--config", c.path, "--worker"}, Kiosk: kiosk,
		Background: *background, KeepRestored: screenTitle(kiosk), Maximise: c.Player.Screen == "window" && len(c.Player.Kiosk) == 0, ReadyURL: "http://" + c.Player.UIListen + "/state",
		Log: log.New(logOut, "rbm supervisor ", log.LstdFlags)}))
}

func runPlayerWorker(c *Config) {
	pc := c.Player
	key, err := hex.DecodeString(pc.Key)
	if err != nil || len(key) < 16 {
		fail(errors.New("player.key missing or invalid: run `rbm pair` on the server"))
	}
	ps, err := store.OpenPlayer(filepath.Join(pc.DataDir, "player.db"), pc.ID)
	fail(err)
	defer ps.Close()
	var out player.Output
	if pc.Audio == "none" {
		out = &player.FakeOutput{Speed: 1}
	} else {
		out = player.OpenDefault()
	}
	lg := log.New(logOut, "rbm player ", log.LstdFlags)
	eng, err := player.New(player.Config{ID: pc.ID, Studio: pc.Studio, Version: version, Store: ps,
		AudioDir: filepath.Join(pc.DataDir, "audio"), Out: out, Log: lg})
	fail(err)
	if !out.OK() {
		lg.Printf("NO SOUND OUTPUT: the screen will say so")
	}
	syncH := link.NewPlayerHandler(link.PlayerOptions{ID: pc.ID, Studio: pc.Studio, Version: version, Key: key,
		Store: ps, AudioDir: filepath.Join(pc.DataDir, "audio"), BreakPlaying: eng.BreakPlaying,
		AudioOutput: eng.AudioOutput, OnBundle: eng.OnBundle, OnRelay: eng.OnRelay})
	mux := http.NewServeMux()
	if peerKey, err := hex.DecodeString(pc.PeerKey); err == nil && len(peerKey) >= 16 {
		mux.Handle("/v1/peer", link.PeerHandler(peerKey, eng.OnPeer))
		if pc.PeerAddress != "" {
			go sendToPeer(eng, pc, peerKey, lg)
		}
	}
	mux.Handle("/", syncH)
	ctx, stop := signalContext()
	defer stop()
	syncSrv := &http.Server{Addr: pc.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	uiSrv := &http.Server{Addr: pc.UIListen, Handler: eng.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		syncSrv.Shutdown(context.Background())
		uiSrv.Shutdown(context.Background())
	}()
	go func() {
		for range time.Tick(time.Hour) {
			eng.PruneRecords()
		}
	}()
	if winaudio.Supported {
		go func() {
			for {
				if st, err := winaudio.Read(); err == nil {
					eng.CheckDevice(player.DeviceStatus{Name: st.Name, Volume: st.Volume, Muted: st.Muted})
				} else {
					lg.Printf("sound device check: %v", err)
				}
				time.Sleep(30 * time.Second)
			}
		}()
	}
	go func() {
		lg.Printf("studio screen on http://%s", pc.UIListen)
		if err := uiSrv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			lg.Printf("studio screen: %v", err)
			stop()
		}
	}()
	lg.Printf("rbm player %s (Studio %s) syncing on %s", pc.ID, pc.Studio, pc.Listen)
	if err := syncSrv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		fail(err)
	}
}

// sendToPeer tells the other studio this hour's plays every 5 seconds (design 7.4).
func sendToPeer(eng *player.Engine, pc PlayerConfig, key []byte, lg *log.Logger) {
	addr := pc.PeerAddress
	if !strings.HasPrefix(addr, "http") {
		addr = "http://" + addr
	}
	ps := link.NewPeerSender(addr, pc.Studio, key)
	failing := false
	for range time.Tick(5 * time.Second) {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		err := ps.Send(ctx, eng.PeerSummary())
		cancel()
		if err != nil && !failing {
			lg.Printf("other studio unreachable: %v", err)
		}
		failing = err != nil
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// rbm pair --config rbm.json --studio A --address 10.0.2.11:8710
// Registers a studio player and prints the config to paste on that PC (design 7.1).
func runPair(args []string) {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	cfgPath := fs.String("config", "rbm.json", "server config file")
	studio := fs.String("studio", "", "studio letter, e.g. A")
	address := fs.String("address", "", "the studio PC's address and port on the presenter VLAN, e.g. 10.0.2.11:8710")
	outPath := fs.String("out", "", "write the studio's rbm.json to this file (instead of printing it)")
	fs.Parse(args)
	if *studio == "" || *address == "" {
		fail(errors.New("--studio and --address are required"))
	}
	c, err := loadConfig(*cfgPath)
	fail(err)
	db := openServerDB(c)
	defer db.Close()
	peer, _ := db.Meta("studio_key")
	if peer == "" {
		peer = randomHex(32)
		fail(db.SetMeta("studio_key", peer))
	}
	id := "studio-" + *studio
	p := &store.PlayerInfo{ID: id, Studio: *studio, Address: *address, Key: randomHex(32), Mode: "test"}
	fail(db.PutPlayer(p))
	out := Config{Role: "player", Player: PlayerConfig{ID: id, Studio: *studio, Listen: ":8710", Key: p.Key, PeerKey: peer, DataDir: "data"}}
	b, _ := json.MarshalIndent(struct {
		Role   string       `json:"role"`
		Player PlayerConfig `json:"player"`
	}{out.Role, out.Player}, "", "  ")
	fmt.Fprintf(os.Stderr, "Paired %s. It starts in TEST mode; switch it to on air when ready (design 6.4).\n", id)
	if *outPath != "" {
		// Written directly as plain UTF-8: PowerShell's > would write UTF-16.
		fail(os.WriteFile(*outPath, append(b, '\n'), 0o600))
		fmt.Fprintf(os.Stderr, "Wrote %s. Copy it to that studio PC as rbm.json.\n", *outPath)
		return
	}
	fmt.Fprintln(os.Stderr, "Save this as rbm.json next to rbm.exe on that studio PC:")
	fmt.Println(string(b))
}

// rbm import-json --config rbm.json station.json
// Loads station data exported from the register (until the full importer exists).
func runImportJSON(args []string) {
	fs := flag.NewFlagSet("import-json", flag.ExitOnError)
	cfgPath := fs.String("config", "rbm.json", "server config file")
	fs.Parse(args)
	if fs.NArg() != 1 {
		fail(errors.New("usage: rbm import-json --config rbm.json station.json"))
	}
	c, err := loadConfig(*cfgPath)
	fail(err)
	st, err := model.Load(fs.Arg(0))
	fail(err)
	n := st.SuggestBreakIDs()
	db := openServerDB(c)
	defer db.Close()
	fail(db.ImportStation(st, "import"))
	fmt.Printf("Imported %d programmes, %d deals, %d recordings, %d due rules.\n",
		len(st.Programmes), len(st.Deals), len(st.Recordings), len(st.DueRules))
	if n > 0 {
		fmt.Printf("Ticked %d station IDs to open breaks: check them under Recordings.\n", n)
	}
}

// rbm import --config rbm.json --station station.json --library "Promo Audio Files"
// One-off import of today's station with its real audio (design 18).
func runImport(args []string) {
	fs := flag.NewFlagSet("import", flag.ExitOnError)
	cfgPath := fs.String("config", "rbm.json", "server config file")
	stationPath := fs.String("station", "", "station data prepared from the run sheets and register (JSON)")
	library := fs.String("library", "", "the promo library folder (read only)")
	keep := fs.Bool("keep-status", false, "keep statuses as they are instead of importing everything as draft (testing only)")
	verbose := fs.Bool("v", false, "list every file")
	fs.Parse(args)
	if *stationPath == "" || *library == "" {
		fail(errors.New("--station and --library are required"))
	}
	c, err := loadConfig(*cfgPath)
	fail(err)
	st, err := model.Load(*stationPath)
	fail(err)
	db := openServerDB(c)
	defer db.Close()
	o := importer.Options{Library: *library, AudioDir: filepath.Join(c.Server.DataDir, "audio"), Draft: !*keep}
	if *verbose {
		o.Log = os.Stdout
	}
	rep, err := importer.Run(db, st, o)
	fail(err)
	fmt.Printf("Imported %d recordings (%d with audio), %d programmes, %d deals, %d due rules.\n",
		rep.Recordings, rep.Audio, len(st.Programmes), len(st.Deals), len(st.DueRules))
	fmt.Printf("Loudness target set to %.1f LUFS (the library's median).\n", rep.TargetLUFS)
	if rep.BreakIDs > 0 {
		fmt.Printf("Ticked %d station IDs to open breaks: check them under Recordings.\n", rep.BreakIDs)
	}
	if o.Draft {
		fmt.Println("Deals and recordings are drafts: confirm them on the management pages before anything plays.")
	}
	for _, p := range rep.Problems {
		fmt.Println("  !", p)
	}
}

// rbm audio-check: show the default sound output as the player sees it.
// Run it on each studio PC during set-up (design 15.2a).
func runAudioCheck(args []string) {
	if !winaudio.Supported {
		fail(errors.New("the sound device check only works on Windows"))
	}
	st, err := winaudio.Read()
	fail(err)
	fmt.Printf("Default output: %s\nVolume: %.0f%%\nMuted: %v\n", st.Name, st.Volume*100, st.Muted)
	if st.Muted || st.Volume < 0.99 {
		fmt.Println("Set the Windows volume to 100% and unmute it.")
		os.Exit(1)
	}
	fmt.Println("OK")
}

// findBrowser returns the first Chromium-based browser installed: Brave,
// Chrome, then Edge, system-wide or for this user only.
func findBrowser() string {
	var roots []string
	for _, v := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		if d := os.Getenv(v); d != "" {
			roots = append(roots, d)
		}
	}
	for _, rel := range []string{
		`BraveSoftware\Brave-Browser\Application\brave.exe`,
		`Google\Chrome\Application\chrome.exe`,
		`Microsoft\Edge\Application\msedge.exe`,
	} {
		for _, r := range roots {
			if p := filepath.Join(r, rel); fileExists(p) {
				return p
			}
		}
	}
	return ""
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// screenCommand opens the studio screen in its own browser profile, apart
// from anyone's everyday browsing. Sharing a profile would hand the page to
// an already-open browser as a new tab, and the supervisor would keep
// "reopening" it (design 6.1).
func screenCommand(browser, url, profile, mode string) []string {
	cmd := []string{browser, "--user-data-dir=" + profile, "--no-first-run", "--no-default-browser-check",
		"--disable-session-crashed-bubble", "--hide-crash-restore-bubble"}
	if mode == "window" {
		// No --window-size: with it Brave opens a 1920×1080 window offset by
		// its invisible border, running under the taskbar, instead of maximised.
		// The supervisor also keeps it maximised (Options.Maximise).
		return append(cmd, "--app="+url, "--start-maximized")
	}
	return append(cmd, "--kiosk", url, "--edge-kiosk-type=fullscreen")
}

// screenTitle is the studio screen's window title when the player opens the
// screen itself (empty when no browser is opened, so nothing is watched).
func screenTitle(kiosk []string) string {
	if len(kiosk) == 0 {
		return ""
	}
	return "RBM studio" // the page's <title> (internal/player/studio.html)
}
