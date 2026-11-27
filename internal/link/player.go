package link

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"crypto/sha256"

	"rbm/internal/store"
)

// PlayerOptions connects the endpoint to the rest of the player.
type PlayerOptions struct {
	ID, Studio, Version string
	Key                 []byte
	Store               *store.Player
	AudioDir            string
	// BreakPlaying reports whether a break is on air (status only; the engine
	// decides when to apply a new bundle).
	BreakPlaying func() bool
	AudioOutput  func() string
	// OnBundle is called after a new bundle is stored. The engine applies it
	// between breaks (R44).
	OnBundle func(b *Bundle)
	OnRelay  func(r *Relay)
	Now      func() time.Time
}

const (
	maxBody  = 8 << 20  // plan bundles, relay, acks
	maxAudio = 80 << 20 // one recording
)

var shaRx = regexp.MustCompile(`^[0-9a-f]{64}$`)

// AudioPath is where a player keeps the audio with the given hash.
func AudioPath(dir, sha string) string { return filepath.Join(dir, sha[:2], sha) }

// NewPlayerHandler serves the sync endpoint on a studio PC (design 7.2).
func NewPlayerHandler(o PlayerOptions) http.Handler {
	if o.Now == nil {
		o.Now = time.Now
	}
	mux := http.NewServeMux()
	p := ProtocolVersion
	mux.HandleFunc("GET "+p+"/status", func(w http.ResponseWriter, r *http.Request) {
		_, ver := o.Store.Bundle()
		st := Status{Player: o.ID, Studio: o.Studio, Version: o.Version, Time: o.Now(), PlanVersion: ver,
			LastSeq: o.Store.LastSeq(), AckedSeq: o.Store.AckedSeq(), DiskFreeMB: -1, Mode: o.Store.Meta("mode")}
		if o.BreakPlaying != nil {
			st.BreakPlaying = o.BreakPlaying()
		}
		if o.AudioOutput != nil {
			st.AudioOutput = o.AudioOutput()
		}
		writeJSON(w, st)
	})
	mux.HandleFunc("GET "+p+"/log", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		recs, err := o.Store.LogAfter(after, 500)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, recs)
	})
	mux.HandleFunc("POST "+p+"/log/ack", func(w http.ResponseWriter, r *http.Request) {
		upto, err := strconv.ParseInt(r.URL.Query().Get("upto"), 10, 64)
		if err != nil {
			http.Error(w, "bad upto", 400)
			return
		}
		if err := o.Store.Ack(upto); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET "+p+"/audio", func(w http.ResponseWriter, r *http.Request) {
		var have []string
		filepath.WalkDir(o.AudioDir, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && shaRx.MatchString(d.Name()) {
				have = append(have, d.Name())
			}
			return nil
		})
		writeJSON(w, have)
	})
	mux.HandleFunc("PUT "+p+"/audio/{sha}", func(w http.ResponseWriter, r *http.Request) {
		sha := r.PathValue("sha")
		if !shaRx.MatchString(sha) {
			http.Error(w, "bad hash", 400)
			return
		}
		body := r.Context().Value(bodyKey{}).([]byte)
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != sha {
			http.Error(w, "audio does not match its hash", 422)
			return
		}
		dst := AudioPath(o.AudioDir, sha)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		tmp := dst + ".part"
		if err := os.WriteFile(tmp, body, 0o644); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if err := os.Rename(tmp, dst); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("PUT "+p+"/plan", func(w http.ResponseWriter, r *http.Request) {
		body := r.Context().Value(bodyKey{}).([]byte)
		var b Bundle
		if err := json.Unmarshal(body, &b); err != nil || b.Version == "" || b.Station == nil {
			http.Error(w, "bad bundle", 400)
			return
		}
		if err := b.Station.Prepare(); err != nil {
			http.Error(w, "bundle station: "+err.Error(), 400)
			return
		}
		// Refuse a bundle unless every audio file it needs is here (design 7.2 step 7).
		var missing []string
		for _, sha := range b.Audio {
			if !shaRx.MatchString(sha) {
				missing = append(missing, sha)
				continue
			}
			if _, err := os.Stat(AudioPath(o.AudioDir, sha)); err != nil {
				missing = append(missing, sha)
			}
		}
		if len(missing) > 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(409)
			json.NewEncoder(w).Encode(map[string]any{"missing": missing})
			return
		}
		if err := o.Store.SetBundle(body, b.Version); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		o.Store.SetMeta("mode", b.Player.Mode)
		if o.OnBundle != nil {
			o.OnBundle(&b)
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("PUT "+p+"/relay", func(w http.ResponseWriter, r *http.Request) {
		body := r.Context().Value(bodyKey{}).([]byte)
		var rl Relay
		if err := json.Unmarshal(body, &rl); err != nil {
			http.Error(w, "bad relay", 400)
			return
		}
		if err := o.Store.SetRelay(body); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if o.OnRelay != nil {
			o.OnRelay(&rl)
		}
		w.WriteHeader(204)
	})
	return authenticate(o, mux)
}

type bodyKey struct{}

// authenticate checks every request's signature, then its counter.
func authenticate(o PlayerOptions, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := int64(maxBody)
		if r.Method == http.MethodPut && len(r.URL.Path) > len(ProtocolVersion+"/audio/") &&
			r.URL.Path[:len(ProtocolVersion+"/audio/")] == ProtocolVersion+"/audio/" {
			limit = maxAudio
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil || int64(len(body)) > limit {
			http.Error(w, "body too large", 413)
			return
		}
		if r.Header.Get(HeaderPlayer) != o.ID {
			http.Error(w, "wrong player", 403)
			return
		}
		c, _, ok := Check(o.Key, r.Method, r.URL.RequestURI(), r.Header.Get(HeaderCounter),
			r.Header.Get(HeaderTime), r.Header.Get(HeaderSig), body)
		if !ok {
			http.Error(w, "bad signature", 403)
			return
		}
		// The counter is checked only after the signature, so nobody can
		// push it forward and lock the server out.
		fresh, err := o.Store.AcceptCounter(c)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if !fresh {
			http.Error(w, "replayed request", 409)
			return
		}
		ctx := r.Context()
		r = r.WithContext(contextWith(ctx, body))
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// ErrMissingAudio is returned by PutPlan when the player lacks audio.
var ErrMissingAudio = errors.New("player is missing audio for this plan")
