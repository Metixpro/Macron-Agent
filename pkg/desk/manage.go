package desk

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
)

type MemoryEntry struct {
	ID    int    `json:"id"`
	Scope string `json:"scope"` // "memory", "user", or "site"
	Host  string `json:"host,omitempty"`
	Text  string `json:"text"`
}

type SkillView struct {
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Description string   `json:"description"`
	Version     string   `json:"version,omitempty"`
	Enabled     bool     `json:"enabled"`
	Uses        int      `json:"uses"`
	Files       []string `json:"files,omitempty"`
}

type memoryHost interface {
	Memories() ([]MemoryEntry, error)
	AddMemory(scope, text string) (MemoryEntry, error)
	DeleteMemory(scope string, id int) error
}

type siteMemoryHost interface {
	SiteMemories() []MemoryEntry
	AddSiteMemory(host, text string) (MemoryEntry, error)
	DeleteSiteMemory(id int) error
}

type skillHost interface {
	Skills() []SkillView
	SetSkillEnabled(name string, on bool) error
	DeleteSkill(name string) error
}

func (s *Server) memoriesAPI(w http.ResponseWriter, _ *http.Request) {
	var list []MemoryEntry
	if mh, ok := s.host.(memoryHost); ok {
		got, err := mh.Memories()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		list = append(list, got...)
	}
	if smh, ok := s.host.(siteMemoryHost); ok {
		list = append(list, smh.SiteMemories()...)
	}
	if list == nil {
		list = []MemoryEntry{}
	}
	writeJSON(w, map[string]any{"memories": list})
}

func (s *Server) addMemoryAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Scope string `json:"scope"`
		Host  string `json:"host"`
		Text  string `json:"text"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" {
		writeErr(w, http.StatusBadRequest, errors.New("memory text is required"))
		return
	}
	if in.Scope == "site" {
		smh, ok := s.host.(siteMemoryHost)
		if !ok {
			writeErr(w, http.StatusNotImplemented, errors.New("site memories are not supported"))
			return
		}
		entry, err := smh.AddSiteMemory(in.Host, in.Text)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, entry)
		return
	}
	mh, ok := s.host.(memoryHost)
	if !ok {
		writeErr(w, http.StatusNotImplemented, errors.New("memory management is not supported"))
		return
	}
	if in.Scope != "user" {
		in.Scope = "memory"
	}
	entry, err := mh.AddMemory(in.Scope, in.Text)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, entry)
}

func (s *Server) deleteMemoryAPI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, errors.New("invalid memory id"))
		return
	}
	scope := r.URL.Query().Get("scope")
	if scope == "site" {
		smh, ok := s.host.(siteMemoryHost)
		if !ok {
			writeErr(w, http.StatusNotImplemented, errors.New("site memories are not supported"))
			return
		}
		if err := smh.DeleteSiteMemory(id); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
		return
	}
	mh, ok := s.host.(memoryHost)
	if !ok {
		writeErr(w, http.StatusNotImplemented, errors.New("memory management is not supported"))
		return
	}
	if scope != "user" {
		scope = "memory"
	}
	if err := mh.DeleteMemory(scope, id); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) skillsAPI(w http.ResponseWriter, _ *http.Request) {
	sh, ok := s.host.(skillHost)
	if !ok {
		writeJSON(w, map[string]any{"skills": []SkillView{}})
		return
	}
	list := sh.Skills()
	if list == nil {
		list = []SkillView{}
	}
	writeJSON(w, map[string]any{"skills": list})
}

func (s *Server) enableSkillAPI(w http.ResponseWriter, r *http.Request) {
	sh, ok := s.host.(skillHost)
	if !ok {
		writeErr(w, http.StatusNotImplemented, errors.New("skill management is not supported"))
		return
	}
	var in struct {
		On bool `json:"on"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	name := r.PathValue("name")
	if err := sh.SetSkillEnabled(name, in.On); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "skills": sh.Skills()})
}

func (s *Server) deleteSkillAPI(w http.ResponseWriter, r *http.Request) {
	sh, ok := s.host.(skillHost)
	if !ok {
		writeErr(w, http.StatusNotImplemented, errors.New("skill management is not supported"))
		return
	}
	name := r.PathValue("name")
	if err := sh.DeleteSkill(name); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "skills": sh.Skills()})
}
