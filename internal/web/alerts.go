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

// RunModerationAlerts runs one worker per DRED server. Read the actual queue
// so scans, manual uploads and automatic builds all follow the same rules.
// Only acknowledge accepted posts. A failed request is retried next minute.
func (s *Server) RunModerationAlerts(ctx context.Context) {
	if s.cfg.Announce.ModerationWebhook == "" {
		return
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		s.sendModerationAlerts(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) sendModerationAlerts(ctx context.Context) {
	if err := s.deliverAlerts(ctx); err != nil && ctx.Err() == nil {
		s.log.Error("moderation alerts", "err", err)
	}
}

func (s *Server) deliverAlerts(ctx context.Context) error {
	now := s.now()
	batch, err := s.store.ModerationAlerts(ctx, now.Add(-buildTTL))
	if err != nil {
		return err
	}
	queue := s.cfg.BaseURL + "/staff/queue"
	if !batch.OldestAlert.IsZero() && now.Sub(batch.OldestAlert) >= 24*time.Hour {
		count, err := s.store.PendingReviews(ctx)
		if err != nil {
			return err
		}
		if count > 0 {
			if err := s.postAlert(ctx, fmt.Sprintf("**DRED review reminder**\nPending releases · %d\nReview <%s>", count, queue)); err != nil {
				return err
			}
			if err := s.store.MarkReviewReminder(ctx, now); err != nil {
				return err
			}
		}
	}
	for _, rel := range batch.Reviews {
		p, err := s.store.Project(ctx, rel.ProjectID)
		if err != nil {
			return err
		}
		link := fmt.Sprintf("%s?project=%s&version=%s#held-%d", queue, p.ID, rel.Version, rel.ID)
		msg := fmt.Sprintf("**Review needed** · %s %s\n%s\nReview <%s>", alertText(p.Name), rel.Version, alertText(rel.HoldReason), link)
		if b, ok := s.releaseBuild(ctx, rel); ok {
			msg += alertSource(s.reviewBuild(ctx, p, b, rel.Version))
		} else if strings.HasPrefix(rel.SourceURL, "https://github.com/") && len(rel.SourceURL) <= 512 && !strings.ContainsAny(rel.SourceURL, "<> \r\n") {
			msg += "\nSource <" + rel.SourceURL + ">"
		}
		if err := s.postAlert(ctx, msg); err != nil {
			return err
		}
		if err := s.store.MarkReviewAlert(ctx, rel.ID, now); err != nil {
			return err
		}
	}
	for _, rel := range batch.Approvals {
		p, err := s.store.Project(ctx, rel.ProjectID)
		if err != nil {
			return err
		}
		link := fmt.Sprintf("%s/p/%s/v/%s", s.cfg.BaseURL, p.ID, rel.Version)
		msg := fmt.Sprintf("**Approved** · %s %s\nRelease <%s>", alertText(p.Name), rel.Version, link)
		if err := s.postAlert(ctx, msg); err != nil {
			return err
		}
		if err := s.store.MarkApprovalAlert(ctx, rel.ID); err != nil {
			return err
		}
	}
	for _, b := range batch.Failures {
		p, err := s.store.Project(ctx, b.ProjectID)
		if err != nil {
			return err
		}
		reason := b.Message
		if b.State != catalog.BuildFailed {
			reason = "The build timed out after six hours."
		}
		link := s.cfg.BaseURL + "/p/" + p.ID + "/edit"
		if p.Kind == catalog.KindNative {
			link += "#native"
		}
		msg := fmt.Sprintf("**Build failed** · %s %s\n%s\nReview project <%s>", alertText(p.Name), b.Version, alertText(reason), link)
		if b.LogSHA256 != "" {
			msg += "\nBuild log <" + s.cfg.BaseURL + buildLogPath(b) + ">"
		}
		if v, err := catalog.ParseVersion(b.Version); err == nil {
			msg += alertSource(s.reviewBuild(ctx, p, b, v))
		}
		if err := s.postAlert(ctx, msg); err != nil {
			return err
		}
		if err := s.store.MarkBuildAlert(ctx, b, now); err != nil {
			return err
		}
	}
	return nil
}

// Keep names and short reasons on one line. Never forward a log or a job token.
func alertText(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	value = strings.NewReplacer("@", "＠", "<", "‹", ">", "›", "[", "(", "\x60", "'", "*", "∗", "_", "＿", "|", "¦", "\\", "/", "https:", "https∶", "http:", "http∶").Replace(value)
	return fmt.Sprintf("%.300s", value)
}

func alertSource(rv *nativeReview) string {
	if rv.Compare != "" {
		return "\nCompare <" + rv.Compare + ">"
	}
	if strings.HasPrefix(rv.Source, "https://") {
		return "\nSource <" + rv.Source + ">"
	}
	return ""
}

func (s *Server) postAlert(ctx context.Context, msg string) error {
	body, _ := json.Marshal(map[string]any{"content": msg, "allowed_mentions": map[string]any{"parse": []string{}}, "flags": 4})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.Announce.ModerationWebhook, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("invalid moderation webhook")
	}
	// Ask Discord to confirm message creation before marking this delivery.
	query := req.URL.Query()
	query.Set("wait", "true")
	req.URL.RawQuery = query.Encode()
	req.Header.Set("Content-Type", "application/json")
	client := *s.hookClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// Transport errors contain the secret URL.
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("moderation webhook request failed")
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("moderation webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}
