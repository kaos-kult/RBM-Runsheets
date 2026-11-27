package link

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"rbm/internal/model"
)

// PeerSummary is what one studio tells the other every few seconds, so the
// two-studio safeguard works even when the NUC is down (design 7.4).
type PeerSummary struct {
	From  string            `json:"from"` // studio letter
	Made  time.Time         `json:"made"`
	Plays []model.Play      `json:"plays"` // this and the previous clock hour, plus promos in the repeat window
	Acks  []model.LogRecord `json:"acks"`  // start-of-show acknowledgements this broadcast day
}

const peerPath = ProtocolVersion + "/peer"

// PeerSender posts summaries to the other studio.
type PeerSender struct {
	URL  string // http://10.0.2.12:8710
	Key  []byte
	From string
	HTTP *http.Client

	mu      sync.Mutex
	counter int64
}

func NewPeerSender(url, from string, key []byte) *PeerSender {
	return &PeerSender{URL: url, From: from, Key: key, HTTP: &http.Client{Timeout: 3 * time.Second}}
}

// Send posts one summary.
func (p *PeerSender) Send(ctx context.Context, s *PeerSummary) error {
	body, err := json.Marshal(s)
	if err != nil {
		return err
	}
	p.mu.Lock()
	n := time.Now().UnixMilli()
	if n <= p.counter {
		n = p.counter + 1
	}
	p.counter = n
	p.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, "PUT", p.URL+peerPath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	now := time.Now()
	req.Header.Set(HeaderPlayer, "peer-"+p.From)
	req.Header.Set(HeaderCounter, strconv.FormatInt(n, 10))
	req.Header.Set(HeaderTime, strconv.FormatInt(now.UnixMilli(), 10))
	req.Header.Set(HeaderSig, Sign(p.Key, "PUT", peerPath, n, time.UnixMilli(now.UnixMilli()), body))
	resp, err := p.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("peer answered %d: %s", resp.StatusCode, b)
	}
	return nil
}

// PeerHandler accepts summaries from the other studio. It is mounted next to
// the sync endpoint and uses the separate studio key.
func PeerHandler(key []byte, accept func(*PeerSummary)) http.Handler {
	var mu sync.Mutex
	last := map[string]int64{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			http.Error(w, "method", 405)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
		if err != nil {
			http.Error(w, "body", 400)
			return
		}
		c, _, ok := Check(key, r.Method, r.URL.RequestURI(), r.Header.Get(HeaderCounter), r.Header.Get(HeaderTime), r.Header.Get(HeaderSig), body)
		if !ok {
			http.Error(w, "bad signature", 403)
			return
		}
		from := r.Header.Get(HeaderPlayer)
		mu.Lock()
		fresh := c > last[from]
		if fresh {
			last[from] = c
		}
		mu.Unlock()
		if !fresh {
			http.Error(w, "replayed request", 409)
			return
		}
		var s PeerSummary
		if err := json.Unmarshal(body, &s); err != nil {
			http.Error(w, "bad summary", 400)
			return
		}
		accept(&s)
		w.WriteHeader(204)
	})
}
