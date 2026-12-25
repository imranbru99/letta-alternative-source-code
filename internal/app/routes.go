package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/imranbru99/letta-alternative-source-code/internal/platform"
)

func (s *service) home(c *ctx) (string, Row, error) {
	db, ws := s.a.DB, c.WSID()
	as, err := db.All("SELECT * FROM agents WHERE workspace_id=? ORDER BY (SELECT COALESCE(MAX(id),0) FROM turns WHERE agent_id=agents.id) DESC,name LIMIT 8", ws)
	if err != nil {
		return "", nil, err
	}
	for _, a := range as {
		if a["win"], err = s.window(c.WS, a); err != nil {
			return "", nil, err
		}
	}
	d := Row{"Title": "Home", "Agents": as, "Model": s.model(c.WS, nil).Ready()}
	if d["Changes"], err = s.changes(ws, "e.kind<>?", "create", 6); err != nil {
		return "", nil, err
	}
	d["Waiting"], err = s.requests(ws, "waiting", 3)
	return "dash", d, err
}

func (s *service) requests(ws int64, status string, n int) ([]Row, error) {
	return s.a.DB.All("SELECT r.*,a.name AS agent,t.name AS tool,t.about FROM asks r JOIN agents a ON a.id=r.agent_id JOIN tools t ON t.id=r.tool_id WHERE r.workspace_id=?1 AND (?2='' OR r.status=?2) ORDER BY r.status='waiting' DESC,r.id DESC LIMIT ?3", ws, status, n)
}

// lines prepares stored messages for display.
func (s *service) lines(id int64, before int64, n int) ([]Row, error) {
	ts, err := s.a.DB.All("SELECT * FROM (SELECT * FROM turns WHERE agent_id=? AND (?=0 OR id<?) ORDER BY id DESC LIMIT ?) ORDER BY id", id, before, before, n)
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		if e := t.I("edit_id"); e > 0 {
			r, err := s.a.DB.One("SELECT e.*,b.label FROM edits e JOIN blocks b ON b.id=e.block_id WHERE e.id=?", e)
			if err != nil {
				return nil, err
			}
			if r != nil {
				t["change"], t["diff"] = r, Diff(r.S("before"), r.S("after"))
			}
		}
	}
	return ts, nil
}

func (s *service) talk(c *ctx, a Row) error {
	w, err := s.window(c.WS, a)
	if err != nil {
		return err
	}
	ls, err := s.lines(a.I("id"), 0, 40)
	if err != nil {
		return err
	}
	bs, err := s.held(a.I("id"))
	if err != nil {
		return err
	}
	return c.Render("agent", Row{"Title": a.S("name"), "A": a, "W": w, "Lines": ls, "Blocks": fill(bs), "Model": s.model(c.WS, a).Ready(), "Tab": "talk", "Max": maxMessage,
		"More": len(ls) == 40, "Waiting": s.a.DB.Int("SELECT COUNT(*) FROM asks WHERE agent_id=? AND status='waiting'", a.I("id"))})
}

func (s *service) template(c *ctx, r Row) error {
	f, err := parseFile([]byte(r.S("file")))
	if err != nil {
		return err
	}
	return c.Render("template", Row{"Title": r.S("name"), "T": r, "F": f})
}

func (s *service) agent(c *ctx) (Row, error) { return s.a.Record("agents", c.WSID(), c.ID("id")) }

func (s *service) block(c *ctx, id int64) (Row, error) {
	b, err := s.a.Record("blocks", c.WSID(), id)
	if err == nil {
		fill([]Row{b})
	}
	return b, err
}

func (s *service) showBlock(c *ctx, b Row, mine string) error {
	es, err := s.changes(c.WSID(), "e.block_id=?", b.I("id"), 60)
	if err != nil {
		return err
	}
	hs, err := s.a.DB.All("SELECT a.id,a.name FROM holds h JOIN agents a ON a.id=h.agent_id WHERE h.block_id=? ORDER BY a.name", b.I("id"))
	if err != nil {
		return err
	}
	d := Row{"Title": b.S("label"), "Block": b, "Changes": es, "Holders": hs}
	if mine != "" {
		d["Mine"], d["Compare"] = mine, Diff(b.S("text"), mine)
	}
	return c.Render("block", d)
}

var unsafeName = regexp.MustCompile(`[^a-z0-9]+`)

// live opens an event stream for an answer.
func live(c *ctx) func(string, any) {
	fl, _ := c.W.(http.Flusher)
	c.W.Header().Set("Content-Type", "text/event-stream")
	c.W.Header().Set("Cache-Control", "no-cache")
	c.W.Header().Set("X-Accel-Buffering", "no")
	return func(name string, v any) {
		if t, ok := v.(string); ok {
			v = Row{"text": t}
		}
		b, _ := json.Marshal(v)
		fmt.Fprintf(c.W, "event: %s\ndata: %s\n\n", name, b)
		if fl != nil {
			fl.Flush()
		}
	}
}

func explain(err error) string {
	var ue platform.UserError
	if errors.As(err, &ue) {
		return ue.Error()
	}
	slog.Error("answer", "err", err)
	return "Something went wrong. Please try again."
}

func (s *service) routes() {
	a, db := s.a, s.a.DB
	me := func(c *ctx) actor { return actor{name: c.User.S("name")} }
	to := func(c *ctx, tab string) string { return "/app/agents/" + c.R.PathValue("id") + tab }

	a.Member("POST /app/agents/{id}/say", "editor", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		if !strings.Contains(c.R.Header.Get("Accept"), "event-stream") {
			if _, err := s.say(c.R.Context(), c.WS, r, c.User.S("name"), c.F("text"), func(string, any) {}); err != nil {
				return err
			}
			return c.Go(to(c, ""), "")
		}
		ev := live(c)
		if _, err := s.say(c.R.Context(), c.WS, r, c.User.S("name"), c.F("text"), ev); err != nil {
			ev("problem", explain(err))
			return nil
		}
		ev("done", Row{"ok": true})
		return nil
	})
	a.Member("GET /app/agents/{id}/context", "viewer", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		w, err := s.window(c.WS, r)
		if err != nil {
			return err
		}
		d, ts, err := s.history(r.I("id"), 5000)
		if err != nil {
			return err
		}
		n := 0
		for _, t := range ts {
			if t.S("role") == "person" {
				n++
			}
		}
		last, err := db.One("SELECT counted,created_at FROM turns WHERE agent_id=? AND counted>0 ORDER BY id DESC LIMIT 1", r.I("id"))
		if err != nil {
			return err
		}
		return c.Render("context", Row{"Title": r.S("name"), "A": r, "W": w, "Digest": d, "Tab": "context", "Model": s.model(c.WS, r).Ready(), "CanTidy": n > keepTurns, "Last": last})
	})
	a.Member("GET /app/agents/{id}/context.json", "viewer", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		w, err := s.window(c.WS, r)
		if err != nil {
			return err
		}
		return c.JSON(200, s.model(c.WS, r).Body(w.Messages, w.Tools))
	})
	a.Member("POST /app/agents/{id}/tidy", "editor", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		free, ok := s.lock(r.I("id"))
		if !ok {
			return errBusy
		}
		defer free()
		if c.F("undo") != "" {
			n, err := db.Changed("DELETE FROM digests WHERE id=(SELECT MAX(id) FROM digests WHERE agent_id=?)", r.I("id"))
			if err != nil {
				return err
			}
			if n == 0 {
				return platform.UserError("There is no summary to undo.")
			}
			c.Audit("agent.summary.undo", r.S("name"))
			return c.Go(to(c, "/context"), "The latest summary is gone. The original messages are back in the context.")
		}
		if err := s.tidy(c.R.Context(), c.WS, r, c.F("text"), c.User.S("name")); err != nil {
			return err
		}
		c.Audit("agent.summary", r.S("name"))
		return c.Go(to(c, "/context"), "Older messages are now represented by a summary. The originals stay in the history.")
	})
	a.Member("GET /app/agents/{id}/archive", "viewer", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		id, q := r.I("id"), c.F("q")
		d := Row{"Title": r.S("name"), "A": r, "Tab": "archive", "Q": q, "Total": db.Int("SELECT COUNT(*) FROM archive WHERE agent_id=?", id)}
		e := s.embedder(c.WSID())
		d["Meaning"] = e.Ready()
		if e.Ready() {
			d["Pending"] = db.Int("SELECT COUNT(*) FROM archive WHERE agent_id=? AND vector_by<>?", id, space(e))
		}
		if q != "" {
			hs, note, err := s.find(c.R.Context(), c.WSID(), id, q, 30)
			if err != nil {
				return err
			}
			d["Hits"], d["Note"] = hs, note
		} else if d["Rows"], err = db.All("SELECT id,text,tags,author,created_at FROM archive WHERE agent_id=? ORDER BY id DESC LIMIT 100", id); err != nil {
			return err
		}
		return c.Render("archive", d)
	})
	a.Member("POST /app/agents/{id}/archive", "editor", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		if n := num(c.F("delete")); n > 0 {
			k, err := db.Changed("DELETE FROM archive WHERE id=? AND agent_id=?", n, r.I("id"))
			if err != nil {
				return err
			}
			if k == 0 {
				return platform.ErrNotFound
			}
			c.Audit("archive.delete", r.S("name"))
			return c.Go(to(c, "/archive"), "Entry deleted.")
		}
		if _, err := s.archive(c.WSID(), r.I("id"), c.F("text"), c.F("tags"), c.User.S("name")); err != nil {
			return err
		}
		return c.Go(to(c, "/archive"), "Stored in the archive.")
	})
	a.Member("GET /app/agents/{id}/history", "viewer", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		d := Row{"Title": r.S("name"), "A": r, "Tab": "history", "Q": c.F("q")}
		if c.F("q") != "" {
			d["Rows"], err = s.recall(r.I("id"), c.F("q"), 50)
		} else {
			var ls []Row
			ls, err = s.lines(r.I("id"), num(c.F("before")), 50)
			if d["Rows"] = ls; len(ls) == 50 {
				d["Before"] = ls[0].I("id")
			}
		}
		if err != nil {
			return err
		}
		g, err := db.One("SELECT upto,folded FROM digests WHERE agent_id=? ORDER BY id DESC LIMIT 1", r.I("id"))
		d["Digest"], d["Upto"] = g, g.I("upto")
		if err != nil {
			return err
		}
		return c.Render("history", d)
	})
	a.Member("GET /app/agents/{id}/parts", "viewer", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		bs, err := s.held(r.I("id"))
		if err != nil {
			return err
		}
		d := Row{"Title": r.S("name"), "A": r, "Tab": "parts", "Blocks": fill(bs)}
		if d["Others"], err = db.All("SELECT id,label,description FROM blocks WHERE workspace_id=? AND id NOT IN (SELECT block_id FROM holds WHERE agent_id=?) ORDER BY label,id LIMIT 500", c.WSID(), r.I("id")); err != nil {
			return err
		}
		if d["Tools"], err = db.All("SELECT t.id,t.name,t.about,t.method,t.approval,t.status,EXISTS(SELECT 1 FROM grants g WHERE g.tool_id=t.id AND g.agent_id=?) AS has FROM tools t WHERE t.workspace_id=? ORDER BY t.name", r.I("id"), c.WSID()); err != nil {
			return err
		}
		return c.Render("parts", d)
	})
	a.Member("POST /app/agents/{id}/parts", "editor", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		id, back := r.I("id"), to(c, "/parts")
		switch c.F("do") {
		case "attach":
			if err := s.attach(c.WSID(), id, num(c.F("block"))); err != nil {
				return err
			}
			return c.Go(back, "Block attached.")
		case "detach":
			if _, err := db.Run("DELETE FROM holds WHERE agent_id=? AND block_id=?", id, num(c.F("block"))); err != nil {
				return err
			}
			return c.Go(back, "Block detached. It is still in the workspace.")
		case "up":
			err := s.tx(func(t tx) error { // move before the previous block
				_, err := t.Exec("UPDATE holds SET pos=(SELECT n*2 FROM (SELECT block_id,ROW_NUMBER() OVER(ORDER BY pos,block_id) AS n FROM holds WHERE agent_id=?1) x WHERE x.block_id=holds.block_id) WHERE agent_id=?1", id)
				if err == nil {
					_, err = t.Exec("UPDATE holds SET pos=pos-3 WHERE agent_id=? AND block_id=?", id, num(c.F("block")))
				}
				return err
			})
			if err != nil {
				return err
			}
			return c.Go(back, "")
		case "tools":
			_ = c.R.ParseForm()
			err := s.tx(func(t tx) error {
				if _, err := t.Exec("DELETE FROM grants WHERE agent_id=?", id); err != nil {
					return err
				}
				for _, v := range c.R.PostForm["tool"] {
					if _, err := t.Exec("INSERT OR IGNORE INTO grants(agent_id,tool_id) SELECT ?,id FROM tools WHERE id=? AND workspace_id=?", id, num(v), c.WSID()); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			c.Audit("agent.tools", r.S("name"))
			return c.Go(back, "Tools saved.")
		}
		return platform.ErrNotFound
	})
	a.Member("GET /app/agents/{id}/export", "viewer", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		f, err := s.export(r, c.F("archive") != "", c.F("talk") != "")
		if err != nil {
			return err
		}
		name := strings.Trim(unsafeName.ReplaceAllString(strings.ToLower(r.S("name")), "-"), "-")
		if name == "" {
			name = "agent"
		}
		c.W.Header().Set("Content-Type", "application/json; charset=utf-8")
		c.W.Header().Set("Content-Disposition", `attachment; filename="`+name+`.json"`)
		_, err = io.WriteString(c.W, f.json())
		return err
	})
	a.Member("POST /app/agents/{id}/template", "editor", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		f, err := s.export(r, false, false)
		if err != nil {
			return err
		}
		id, err := db.Insert("templates", Row{"workspace_id": c.WSID(), "created_by": c.UID(), "created_at": platform.Now(), "updated_at": platform.Now(), "name": f.Name, "about": f.About, "file": f.json()})
		if err != nil {
			return err
		}
		c.Audit("templates.create", f.Name)
		return c.Go(fmt.Sprintf("/app/templates/%d", id), "Saved as a template, without archive and messages.")
	})
	a.Member("GET /app/agents/import", "editor", func(c *ctx) error {
		return c.Render("import", Row{"Title": "Import an agent"})
	})
	a.Member("POST /app/agents/import", "editor", func(c *ctx) error {
		if err := c.R.ParseMultipartForm(6 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			return platform.UserError("The file is too large. Agent files may have up to 5 MB.")
		}
		raw := []byte(c.F("file"))
		if c.R.MultipartForm != nil && len(c.R.MultipartForm.File["file"]) > 0 {
			f, err := c.R.MultipartForm.File["file"][0].Open()
			if err != nil {
				return err
			}
			defer f.Close()
			if raw, err = io.ReadAll(f); err != nil {
				return err
			}
		}
		return s.bring(c, raw)
	})
	a.Member("POST /app/templates/{id}/use", "editor", func(c *ctx) error {
		t, err := a.Record("templates", c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		return s.bring(c, []byte(t.S("file")))
	})

	a.Member("GET /app/blocks", "viewer", func(c *ctx) error {
		q := c.F("q")
		bs, err := db.All("SELECT b.*,(SELECT COUNT(*) FROM holds h WHERE h.block_id=b.id) AS agents FROM blocks b WHERE b.workspace_id=?1 AND (?2='' OR b.label LIKE '%'||?2||'%' OR b.description LIKE '%'||?2||'%' OR b.text LIKE '%'||?2||'%') ORDER BY b.label,b.id LIMIT 300", c.WSID(), q)
		if err != nil {
			return err
		}
		return c.Render("blocks", Row{"Title": "Blocks", "Blocks": fill(bs), "Q": q})
	})
	a.Member("GET /app/blocks/create", "editor", func(c *ctx) error {
		as, err := db.All("SELECT id,name FROM agents WHERE workspace_id=? ORDER BY name", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("blockform", Row{"Title": "New block", "Block": Row{"size": 2000, "access": "open"}, "Agents": as, "Agent": num(c.F("agent"))})
	})
	a.Member("POST /app/blocks/create", "editor", func(c *ctx) error {
		var id int64
		g := num(c.F("agent"))
		if g > 0 {
			if _, err := a.Record("agents", c.WSID(), g); err != nil {
				return err
			}
		}
		err := s.tx(func(t tx) error {
			var err error
			if id, err = addBlock(t, c.WSID(), c.UID(), c.User.S("name"), c.F("label"), c.F("description"), c.F("text"), c.F("access"), num(c.F("size"))); err == nil && g > 0 {
				err = hold(t, g, id)
			}
			return err
		})
		if err != nil {
			var ue platform.UserError
			if !errors.As(err, &ue) {
				return err
			}
			as, _ := db.All("SELECT id,name FROM agents WHERE workspace_id=? ORDER BY name", c.WSID())
			return c.Render("blockform", Row{"Title": "New block", "Block": Row{"label": c.F("label"), "description": c.F("description"), "text": c.F("text"), "access": c.F("access"), "size": c.F("size")}, "Agents": as, "Agent": g, "Why": ue.Error()})
		}
		c.Audit("block.create", c.F("label"))
		if g > 0 {
			return c.Go(fmt.Sprintf("/app/agents/%d/parts", g), "Block created and attached.")
		}
		return c.Go(fmt.Sprintf("/app/blocks/%d", id), "Block created.")
	})
	a.Member("GET /app/blocks/{id}", "viewer", func(c *ctx) error {
		b, err := s.block(c, c.ID("id"))
		if err != nil {
			return err
		}
		return s.showBlock(c, b, "")
	})
	a.Member("POST /app/blocks/{id}", "editor", func(c *ctx) error {
		id, back := c.ID("id"), "/app/blocks/"+c.R.PathValue("id")
		if _, err := s.block(c, id); err != nil {
			return err
		}
		switch c.F("do") {
		case "text":
			text := tidyText(c.R.FormValue("text"))
			_, err := s.edit(c.WSID(), id, me(c), "set", setText(text, num(c.F("version"))))
			var ue platform.UserError
			if errors.As(err, &ue) && ue != platform.UserError("Nothing changed: the text is the same.") {
				b, err := s.block(c, id)
				if err != nil {
					return err
				}
				c.W.Header().Set("Content-Type", "text/html; charset=utf-8")
				c.W.WriteHeader(http.StatusConflict)
				return s.keep(c, b, text, ue)
			}
			if err != nil {
				return err
			}
			return c.Go(back, "Saved.")
		case "restore":
			if _, err := s.restore(c.WSID(), id, num(c.F("edit")), me(c)); err != nil {
				return err
			}
			return c.Go(back, "The earlier text is back.")
		case "settings":
			if err := s.setBlock(c.WSID(), id, c.F("label"), c.F("description"), c.F("access"), num(c.F("size"))); err != nil {
				return err
			}
			c.Audit("block.update", c.F("label"))
			return c.Go(back, "Saved.")
		case "delete":
			if _, err := db.Run("DELETE FROM blocks WHERE id=? AND workspace_id=?", id, c.WSID()); err != nil {
				return err
			}
			c.Audit("block.delete", c.R.PathValue("id"))
			return c.Go("/app/blocks", "Block and its history deleted.")
		}
		return platform.ErrNotFound
	})
	a.Member("GET /app/changes", "viewer", func(c *ctx) error {
		g := num(c.F("agent"))
		es, err := s.changes(c.WSID(), "(?2=0 OR e.agent_id=?2)", g, 100)
		if err != nil {
			return err
		}
		as, err := db.All("SELECT id,name FROM agents WHERE workspace_id=? ORDER BY name", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("changes", Row{"Title": "Memory log", "Changes": es, "Agents": as, "Agent": g})
	})
	a.Member("GET /app/requests", "viewer", func(c *ctx) error {
		rs, err := s.requests(c.WSID(), "", 200)
		if err != nil {
			return err
		}
		return c.Render("requests", Row{"Title": "Requests", "Rows": rs})
	})
	a.Member("POST /app/requests/{id}", "editor", func(c *ctx) error {
		st, err := s.decide(c.R.Context(), c.WSID(), c.ID("id"), c.User.S("name"), c.F("no") == "")
		if err != nil {
			return err
		}
		c.Audit("request."+st, c.R.PathValue("id"))
		switch st {
		case "declined":
			return c.Go("/app/requests", "Declined. Nothing was sent.")
		case "failed":
			return c.Fail("/app/requests", "The request was sent but did not succeed. The agent will see the result.")
		}
		return c.Go("/app/requests", "Sent. The agent sees the result in its next answer.")
	})
	a.Member("GET /app/meaning", "manager", func(c *ctx) error {
		r, err := db.One("SELECT base,model,key<>'' AS has FROM meaning WHERE workspace_id=?", c.WSID())
		if err != nil {
			return err
		}
		e, d := s.embedder(c.WSID()), Row{"Title": "Search by meaning", "M": r, "Shared": os.Getenv("EMBED_MODEL")}
		if e.Ready() {
			d["Ready"], d["Done"] = true, db.Int("SELECT COUNT(*) FROM archive WHERE workspace_id=? AND vector_by=?", c.WSID(), space(e))
			d["Total"] = db.Int("SELECT COUNT(*) FROM archive WHERE workspace_id=?", c.WSID())
			if t, ok := s.rest.Load(c.WSID()); ok && time.Now().Before(t.(time.Time)) {
				d["Trouble"] = true
			}
		}
		return c.Render("meaning", d)
	})
	a.Member("POST /app/meaning", "manager", func(c *ctx) error {
		if err := s.setMeaning(c.R.Context(), c.WSID(), c.F("base"), c.F("model"), c.F("key"), c.F("clear") == ""); err != nil {
			return err
		}
		c.Audit("meaning.update", c.F("base"))
		if c.F("base") == "" {
			return c.Go("/app/meaning", "Disconnected. Search uses words.")
		}
		return c.Go("/app/meaning", "Connected. The archive is being indexed in the background.")
	})
}

// keep shows the block page again with the text a person typed, so that nothing they wrote is lost.
func (s *service) keep(c *ctx, b Row, mine string, why platform.UserError) error {
	b["typed"], b["why"], b["stale"] = mine, why.Error(), why == errStale
	return s.showBlock(c, b, mine)
}

func (s *service) attach(ws, agent, block int64) error {
	if _, err := s.a.Record("blocks", ws, block); err != nil {
		return err
	}
	return s.tx(func(t tx) error { return hold(t, agent, block) })
}

// bring creates an agent from a file and says which tools were left out.
func (s *service) bring(c *ctx, raw []byte) error {
	f, err := parseFile(raw)
	if err != nil {
		return err
	}
	id, err := s.create(c.WS, c.UID(), c.User.S("name"), f)
	if err != nil {
		return err
	}
	c.Audit("agents.import", f.Name)
	msg := "The agent is ready."
	if len(f.Tools) > 0 {
		names := []string{}
		for _, t := range f.Tools {
			names = append(names, platform.Trunc(40, t.Name))
		}
		msg += " It was used with these tools: " + platform.Trunc(200, strings.Join(names, ", ")) + ". Tools are not connected by a file. Add them under Parts."
	}
	return c.Go(fmt.Sprintf("/app/agents/%d", id), msg)
}
