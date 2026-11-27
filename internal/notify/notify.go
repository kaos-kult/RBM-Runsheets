// Package notify sends alerts by ntfy, and by email if an SMTP relay is
// configured (design section 11). Standard library only.
package notify

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/smtp"
	"strings"
	"time"
)

// Config is where alerts go.
type Config struct {
	NtfyURL   string `json:"ntfyUrl"`   // e.g. https://ntfy.sh (or a self-hosted server)
	NtfyTopic string `json:"ntfyTopic"` // a long random string; ntfy.sh topics are public
	NtfyToken string `json:"ntfyToken"` // optional access token
	SMTPHost  string `json:"smtpHost"`
	SMTPPort  int    `json:"smtpPort"`
	SMTPUser  string `json:"smtpUser"`
	SMTPPass  string `json:"smtpPass"`
	From      string `json:"from"`
	To        string `json:"to"` // comma-separated
	// HeartbeatURL is pinged every 5 minutes while the server is healthy, so
	// an outside service can alert if the NUC itself dies (design 11).
	HeartbeatURL string `json:"heartbeatUrl"`
}

// Sender delivers alerts.
type Sender struct {
	Cfg  Config
	HTTP *http.Client
}

func New(cfg Config) *Sender {
	return &Sender{Cfg: cfg, HTTP: &http.Client{Timeout: 20 * time.Second}}
}

// Configured reports whether any delivery route is set up.
func (s *Sender) Configured() bool {
	return s.Cfg.NtfyTopic != "" || s.Cfg.SMTPHost != ""
}

// Send delivers one alert on every configured route. It fails if any route fails.
func (s *Sender) Send(ctx context.Context, title, body, priority string) error {
	var errs []string
	if s.Cfg.NtfyTopic != "" {
		if err := s.ntfy(ctx, title, body, priority); err != nil {
			errs = append(errs, "ntfy: "+err.Error())
		}
	}
	if s.Cfg.SMTPHost != "" {
		if err := s.mail(title, body); err != nil {
			errs = append(errs, "email: "+err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func (s *Sender) ntfy(ctx context.Context, title, body, priority string) error {
	base := s.Cfg.NtfyURL
	if base == "" {
		base = "https://ntfy.sh"
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(base, "/")+"/"+s.Cfg.NtfyTopic, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Title", title)
	if priority != "" {
		req.Header.Set("Priority", priority) // urgent / high / default / low
	}
	req.Header.Set("Tags", "radio")
	if s.Cfg.NtfyToken != "" {
		req.Header.Set("Authorization", "Bearer "+s.Cfg.NtfyToken)
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("ntfy answered %s", resp.Status)
	}
	return nil
}

func (s *Sender) mail(title, body string) error {
	port := s.Cfg.SMTPPort
	if port == 0 {
		port = 587
	}
	var msg bytes.Buffer
	fmt.Fprintf(&msg, "From: %s\r\nTo: %s\r\nSubject: [RBM] %s\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n",
		s.Cfg.From, s.Cfg.To, title, body)
	var auth smtp.Auth
	if s.Cfg.SMTPUser != "" {
		auth = smtp.PlainAuth("", s.Cfg.SMTPUser, s.Cfg.SMTPPass, s.Cfg.SMTPHost)
	}
	var to []string
	for _, t := range strings.Split(s.Cfg.To, ",") {
		if t = strings.TrimSpace(t); t != "" {
			to = append(to, t)
		}
	}
	return smtp.SendMail(fmt.Sprintf("%s:%d", s.Cfg.SMTPHost, port), auth, s.Cfg.From, to, msg.Bytes())
}

// Heartbeat pings the outside check. It carries no station data.
func (s *Sender) Heartbeat(ctx context.Context) error {
	if s.Cfg.HeartbeatURL == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", s.Cfg.HeartbeatURL, nil)
	if err != nil {
		return err
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("heartbeat answered %s", resp.Status)
	}
	return nil
}
