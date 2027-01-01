package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"dred/internal/catalog"
)

func canRecommend(p catalog.Project) bool {
	return p.Kind == catalog.KindAddon || (p.Kind == catalog.KindNative && !p.Discovery)
}

func (s *Server) componentSettings(ctx context.Context, d *editData) error {
	if !canRecommend(d.P) {
		return nil
	}
	var err error
	d.CanBeComponent = builtNative(d.P)
	if d.CanBeComponent {
		d.Component, err = s.store.Component(ctx, d.P.ID)
		if err != nil || d.Component != nil {
			return err
		}
	}
	d.Offers, err = s.store.ComponentOffers(ctx, d.P.ID, true)
	return err
}

// Project detail only. A component is a leaf even if it previously recommended others.
func (s *Server) componentAPI(ctx context.Context, p catalog.Project, a *apiProject) error {
	if !canRecommend(p) {
		return nil
	}
	var err error
	if p.Kind == catalog.KindNative {
		a.Component, err = s.store.Component(ctx, p.ID)
		if err != nil || a.Component != nil {
			return err
		}
	}
	a.Components, err = s.store.ComponentOffers(ctx, p.ID, false)
	return err
}

func (s *Server) saveComponents(w http.ResponseWriter, r *http.Request) {
	p, ok := s.editableProject(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.checkPost(r) {
		s.errorPage(w, r, 403, "Form expired", "Reload the page and try again.")
		return
	}
	invalid := func(message string) { s.errorPage(w, r, 422, "Check optional components", message) }
	d := editData{P: p}
	if err := s.componentSettings(r.Context(), &d); err != nil {
		s.serverError(w, r, err)
		return
	}
	g := r.PostFormValue
	win, linux := g("windows") == "on", g("linux") == "on"
	enabled := g("enabled") == "on"
	if enabled && !win && !linux {
		invalid("Choose at least one supported system.")
		return
	}
	var err error
	var action string
	switch g("setting") {
	case "component":
		if !d.CanBeComponent {
			invalid("Only a native project built by DRED can be a component.")
			return
		}
		var rules *catalog.ComponentRules
		if enabled {
			rules = &catalog.ComponentRules{Windows: win, Linux: linux, WindowsNote: strings.TrimSpace(g("windows_note")), LinuxNote: strings.TrimSpace(g("linux_note"))}
			if utf8.RuneCountInString(rules.WindowsNote) > 300 || utf8.RuneCountInString(rules.LinuxNote) > 300 {
				invalid("Use up to 300 characters per note.")
				return
			}
			for _, line := range strings.Split(g("conflicts"), "\n") {
				name := strings.TrimSpace(line)
				if name == "" {
					continue
				}
				if !nativePathRe.MatchString(name) || len(name) > 200 || !strings.HasSuffix(strings.ToLower(name), ".dll") || len(rules.Conflicts) >= maxNativeFiles {
					invalid("List up to 20 relative DLL paths, one per line, using / between folders.")
					return
				}
				rules.Conflicts = append(rules.Conflicts, name)
			}
		}
		err = s.store.SetComponent(r.Context(), p.ID, rules)
		action = "component settings"
		if !enabled {
			if errors.Is(err, catalog.ErrConflict) {
				invalid("A project with upstream binary packages must stay a shared component.")
				return
			}
			action = "component registration removed"
		}
	case "offer":
		var offer *catalog.ComponentOffer
		for i := range d.Offers {
			if d.Offers[i].ID == g("id") {
				offer = &d.Offers[i]
				break
			}
		}
		if offer == nil || (win && !offer.Rules.Windows) || (linux && !offer.Rules.Linux) {
			invalid("This component or system is unavailable. Reload the project and try again.")
			return
		}
		offer.Enabled, offer.Preselected, offer.Windows, offer.Linux = enabled, g("preselected") == "on", win, linux
		offer.Description = strings.TrimSpace(g("description"))
		if utf8.RuneCountInString(offer.Description) > 500 {
			invalid("Use up to 500 characters for the recommendation.")
			return
		}
		err = s.store.SetComponentOffer(r.Context(), p.ID, *offer)
		action = "recommended " + offer.ID
		if !enabled {
			action = "stopped recommending " + offer.ID
		}
	default:
		invalid("Choose a component.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, viewerFrom(r).User.ID, "project.components", "project:"+p.ID, action)
	http.Redirect(w, r, "/p/"+p.ID+"/edit#components", http.StatusSeeOther)
}
