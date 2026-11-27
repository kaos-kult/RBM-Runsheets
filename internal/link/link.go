// Package link is the server ↔ player sync protocol (design section 7).
//
// Only the server opens connections across the VLAN boundary. Every request
// is signed with the player's key and carries a strictly increasing counter,
// so replays are refused without comparing clocks (design 7.1).
package link

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"

	"rbm/internal/model"
)

const (
	HeaderPlayer  = "X-RBM-Player"
	HeaderCounter = "X-RBM-Counter"
	HeaderTime    = "X-RBM-Time"
	HeaderSig     = "X-RBM-Sig"
	// ProtocolVersion is the URL prefix; a newer server can still talk to
	// older players during an upgrade (design 15.4).
	ProtocolVersion = "/v1"
)

// Sign returns the hex HMAC-SHA256 of a request.
func Sign(key []byte, method, path string, counter int64, t time.Time, body []byte) string {
	sum := sha256.Sum256(body)
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "%s\n%s\n%d\n%d\n%x", method, path, counter, t.UnixMilli(), sum)
	return hex.EncodeToString(m.Sum(nil))
}

// Check verifies a signature in constant time.
func Check(key []byte, method, path, counter, tms, sig string, body []byte) (int64, time.Time, bool) {
	c, err1 := strconv.ParseInt(counter, 10, 64)
	t, err2 := strconv.ParseInt(tms, 10, 64)
	if err1 != nil || err2 != nil || c <= 0 {
		return 0, time.Time{}, false
	}
	at := time.UnixMilli(t)
	want := Sign(key, method, path, c, at, body)
	return c, at, hmac.Equal([]byte(want), []byte(sig))
}

// Status is a player's answer to GET /v1/status.
type Status struct {
	Player       string    `json:"player"`
	Studio       string    `json:"studio"`
	Version      string    `json:"version"`
	Time         time.Time `json:"time"` // the player's raw clock (design 7.1)
	PlanVersion  string    `json:"planVersion"`
	LastSeq      int64     `json:"lastSeq"`
	AckedSeq     int64     `json:"ackedSeq"`
	DiskFreeMB   int64     `json:"diskFreeMb"`
	AudioOutput  string    `json:"audioOutput"`
	BreakPlaying bool      `json:"breakPlaying"`
	Mode         string    `json:"mode"`
}

// PlayerConfig is the per-player part of a plan bundle.
type PlayerConfig struct {
	ID     string `json:"id"`
	Studio string `json:"studio"`
	Mode   string `json:"mode"` // on_air / test (design 6.4)
}

// Bundle is the plan a player works from for the next days (design 7.3).
type Bundle struct {
	Version    string             `json:"version"`
	Made       time.Time          `json:"made"`
	Player     PlayerConfig       `json:"player"`
	Station    *model.Station     `json:"station"`
	Allotments []*model.Allotment `json:"allotments"`
	Audio      []string           `json:"audio"` // every SHA-256 the bundle needs
}

// Relay is what the server tells a player about the other studio (design 7.2 step 8).
type Relay struct {
	Made         time.Time         `json:"made"`
	Plays        []model.Play      `json:"plays"`        // other studios' plays, current and previous clock hour
	PromosPlayed []model.Play      `json:"promosPlayed"` // station-wide promo plays in the repeat window
	Acks         []model.LogRecord `json:"acks"`         // start-of-show acknowledgements today
}
