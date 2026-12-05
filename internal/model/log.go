package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

// LogRecord is one entry in a player's append-only log: a play, or an event
// such as a promo-mode change, a start-of-show acknowledgement or a fault.
// Records are hash-chained per player (design section 10).
type LogRecord struct {
	Seq      int64     `json:"seq"`
	Player   string    `json:"player"`
	Type     string    `json:"type"` // play / event
	At       time.Time `json:"at"`
	Play     *Play     `json:"play,omitempty"`
	Event    *Event    `json:"event,omitempty"`
	PrevHash string    `json:"prevHash"`
	Hash     string    `json:"hash"`
}

// Event is a non-play log entry.
type Event struct {
	Kind      string `json:"kind"` // promo_mode / show_ack / fault / wrong_programme / restart / device / volume / clock
	Programme string `json:"programme,omitempty"`
	Value     string `json:"value,omitempty"`
	Note      string `json:"note,omitempty"`
}

// ComputeHash returns the chain hash of r: SHA-256 over the previous hash and
// the record's canonical JSON with both hash fields empty.
func (r LogRecord) ComputeHash() string {
	c := r
	c.Hash = ""
	c.PrevHash = ""
	c.At = c.At.UTC()
	if c.Play != nil {
		p := *c.Play
		p.Started = p.Started.UTC()
		c.Play = &p
	}
	b, err := json.Marshal(c)
	if err != nil {
		panic(err) // plain data; cannot fail
	}
	h := sha256.New()
	h.Write([]byte(r.PrevHash))
	h.Write([]byte{'\n'})
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

// Seal sets r's chain fields after the given previous hash.
func (r *LogRecord) Seal(prev string) {
	r.PrevHash = prev
	r.Hash = r.ComputeHash()
}

// Verify reports whether r's hash is correct for its contents and prev hash.
func (r LogRecord) Verify() bool { return r.Hash == r.ComputeHash() }
