package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/imranbru99/letta-alternative-source-code/internal/platform"
)

const format = "holdfast-agent"

// File is an agent as one JSON document.
type File struct {
	Format       string  `json:"format"`
	Version      int     `json:"version"`
	Name         string  `json:"name"`
	About        string  `json:"about,omitempty"`
	Instructions string  `json:"instructions,omitempty"`
	Window       int64   `json:"window"`
	MayEdit      bool    `json:"may_edit"`
	MayArchive   bool    `json:"may_archive"`
	AutoTidy     bool    `json:"auto_tidy"`
	Blocks       []Held  `json:"blocks"`
	Archive      []Fact  `json:"archive,omitempty"`
	Summary      string  `json:"summary,omitempty"`
	Messages     []Said  `json:"messages,omitempty"`
	Tools        []Named `json:"tools,omitempty"`
}

// Held is a memory block in a file.
type Held struct {
	Label  string `json:"label"`
	About  string `json:"description,omitempty"`
	Text   string `json:"text"`
	Size   int64  `json:"size"`
	Access string `json:"access"`
}

// Fact is an archive entry in a file.
type Fact struct {
	Text string `json:"text"`
	Tags string `json:"tags,omitempty"`
}

// Said is a message in a file. Role is person or agent.
type Said struct {
	Role   string `json:"role"`
	Author string `json:"author,omitempty"`
	Text   string `json:"text"`
	At     int64  `json:"at,omitempty"`
}

// Named is a tool the agent used. Files never contain addresses or secrets of tools.
type Named struct {
	Name  string `json:"name"`
	About string `json:"about,omitempty"`
}

func parseFile(b []byte) (File, error) {
	f, wrong := File{}, func(s string, args ...any) error {
		return platform.UserError("This agent file cannot be used: " + fmt.Sprintf(s, args...))
	}
	d := json.NewDecoder(bytes.NewReader(b))
	if err := d.Decode(&f); err != nil {
		return f, wrong("it is not valid JSON or has a value of the wrong type.")
	}
	if d.More() {
		return f, wrong("there is text after the end.")
	}
	if f.Format != format || f.Version != 1 {
		return f, wrong("the format must be %s, version 1.", format)
	}
	if f.Name = strings.TrimSpace(f.Name); f.Name == "" || len(f.Name) > 200 || len(f.About) > 500 || len([]rune(f.Instructions)) > 20000 {
		return f, wrong("the name is missing, or name, description or instructions are too long.")
	}
	if f.Window < 2000 || f.Window > 200000 {
		return f, wrong("window must be between 2,000 and 200,000.")
	}
	if len(f.Blocks) > perAgent || len(f.Archive) > 5000 || len(f.Messages) > 5000 || len(f.Tools) > 100 {
		return f, wrong("it has more than 40 blocks, 5,000 archive entries, 5,000 messages or 100 tools.")
	}
	seen := map[string]bool{}
	for i, h := range f.Blocks {
		if seen[h.Label] {
			return f, wrong("the block %s is listed twice.", platform.Trunc(40, h.Label))
		}
		seen[h.Label] = true
		if err := checkBlock(h.Label, h.About, tidyText(h.Text), h.Access, h.Size); err != nil {
			return f, wrong("block %d: %s", i+1, err)
		}
	}
	for i, a := range f.Archive {
		if err := checkEntry(tidyText(a.Text), a.Tags); err != nil {
			return f, wrong("archive entry %d: %s", i+1, err)
		}
	}
	for i, m := range f.Messages {
		if m.Role != "person" && m.Role != "agent" {
			return f, wrong("message %d: role must be person or agent.", i+1)
		}
		if err := checkMessage(tidyText(m.Text)); err != nil {
			return f, wrong("message %d: %s", i+1, err)
		}
	}
	if len([]rune(f.Summary)) > 6000 {
		return f, wrong("the summary is longer than 6,000 characters.")
	}
	return f, nil
}

// create stores a file as a new agent, completely or not at all. Tools are never connected:
// a file from somewhere else must not decide what an agent may call.
func (s *service) create(ws Row, user int64, by string, f File) (int64, error) {
	var id int64
	err := s.tx(func(t tx) error {
		if lim, ok := s.a.PlanOf(ws).Limits["agents"]; ok && lim >= 0 {
			if n, err := t.int("SELECT COUNT(*) FROM agents WHERE workspace_id=?", ws.I("id")); err != nil {
				return err
			} else if n >= lim {
				return platform.UserError(fmt.Sprintf("Your plan includes %d agents. Upgrade to add more.", lim))
			}
		}
		now := platform.Now()
		var err error
		id, err = t.insert("agents", Row{"workspace_id": ws.I("id"), "created_by": user, "created_at": now, "updated_at": now, "name": f.Name, "about": f.About, "instructions": tidyText(f.Instructions), "window": f.Window, "may_edit": f.MayEdit, "may_archive": f.MayArchive, "auto_tidy": f.AutoTidy, "status": "active"})
		if err != nil {
			return err
		}
		for _, h := range f.Blocks {
			b, err := addBlock(t, ws.I("id"), user, by, h.Label, h.About, h.Text, h.Access, h.Size)
			if err != nil {
				return err
			}
			if err := hold(t, id, b); err != nil {
				return err
			}
		}
		for _, a := range f.Archive {
			if _, err := t.insert("archive", Row{"workspace_id": ws.I("id"), "agent_id": id, "text": tidyText(a.Text), "tags": strings.Join(strings.Fields(a.Tags), " "), "author": by, "created_at": now}); err != nil {
				return err
			}
		}
		if f.Summary != "" {
			if _, err := t.insert("digests", Row{"agent_id": id, "text": tidyText(f.Summary), "upto": 0, "folded": 0, "author": by, "created_at": now}); err != nil {
				return err
			}
		}
		for _, m := range f.Messages {
			at := m.At
			if at <= 0 || at > now {
				at = now
			}
			if _, err := t.insert("turns", Row{"agent_id": id, "role": m.Role, "author": platform.Trunc(120, m.Author), "text": tidyText(m.Text), "created_at": at}); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

// export writes an agent as a file. Messages are included only on request.
func (s *service) export(a Row, archive, talk bool) (File, error) {
	db, id := s.a.DB, a.I("id")
	f := File{Format: format, Version: 1, Name: a.S("name"), About: a.S("about"), Instructions: a.S("instructions"), Window: a.I("window"), MayEdit: a.B("may_edit"), MayArchive: a.B("may_archive"), AutoTidy: a.B("auto_tidy"), Blocks: []Held{}}
	bs, err := s.held(id)
	if err != nil {
		return f, err
	}
	for _, b := range bs {
		f.Blocks = append(f.Blocks, Held{b.S("label"), b.S("description"), b.S("text"), b.I("size"), b.S("access")})
	}
	ts, err := db.All("SELECT t.name,t.about FROM grants g JOIN tools t ON t.id=g.tool_id WHERE g.agent_id=? ORDER BY t.name", id)
	if err != nil {
		return f, err
	}
	for _, t := range ts {
		f.Tools = append(f.Tools, Named{t.S("name"), t.S("about")})
	}
	if archive {
		rs, err := db.All("SELECT text,tags FROM archive WHERE agent_id=? ORDER BY id LIMIT 5000", id)
		if err != nil {
			return f, err
		}
		for _, r := range rs {
			f.Archive = append(f.Archive, Fact{r.S("text"), r.S("tags")})
		}
	}
	if talk {
		d, _, err := s.history(id, 1)
		if err != nil {
			return f, err
		}
		f.Summary = d.S("text")
		rs, err := db.All("SELECT * FROM (SELECT * FROM turns WHERE agent_id=? AND id>? AND role IN('person','agent') AND text<>'' ORDER BY id DESC LIMIT 5000) ORDER BY id", id, d.I("upto"))
		if err != nil {
			return f, err
		}
		for _, r := range rs {
			f.Messages = append(f.Messages, Said{r.S("role"), r.S("author"), r.S("text"), r.I("created_at")})
		}
	}
	return f, nil
}

func (f File) json() string {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	_ = e.Encode(f)
	return b.String()
}
