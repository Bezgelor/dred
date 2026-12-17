package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"dred/internal/catalog"
)

// announceRelease posts one line about a newly published release of a public
// project to the configured Discord channel webhook, in the background: a
// slow or failing Discord never holds up a release. Mentions are switched
// off, so a project name cannot ping a channel.
func (s *Server) announceRelease(p catalog.Project, rel catalog.Release) {
	hook := s.cfg.Announce.DiscordWebhook
	if hook == "" || !p.State.Public() || rel.State != catalog.ReleasePublished {
		return
	}
	name := strings.NewReplacer("*", "\\*", "_", "\\_", "`", "\\`", "~", "\\~", "|", "\\|", ">", "\\>").Replace(p.Name)
	line := fmt.Sprintf("**%s** %s is out", name, rel.Version)
	if rel.Channel != catalog.ChannelRelease {
		line += " (" + string(rel.Channel) + ")"
	}
	line += ": " + s.cfg.BaseURL + "/p/" + p.ID + "/v/" + rel.Version.String()
	body, _ := json.Marshal(map[string]any{"content": line, "allowed_mentions": map[string]any{"parse": []string{}}})
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook, bytes.NewReader(body))
		if err != nil {
			s.log.Error("announce", "project", p.ID, "err", "bad webhook URL")
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := s.hookClient.Do(req)
		if err != nil {
			// The error text can hold the webhook URL, which is a secret.
			s.log.Error("announce", "project", p.ID, "version", rel.Version.String(), "err", "request failed")
			return
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			s.log.Error("announce", "project", p.ID, "version", rel.Version.String(), "status", resp.StatusCode)
		}
	}()
}
