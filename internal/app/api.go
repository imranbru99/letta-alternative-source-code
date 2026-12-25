package app

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/imranbru99/letta-alternative-source-code/internal/agent"
	"github.com/imranbru99/letta-alternative-source-code/internal/platform"
)

func read(c *ctx, v any) error {
	if json.NewDecoder(c.R.Body).Decode(v) != nil {
		return platform.UserError("Send a JSON object with the documented fields.")
	}
	return nil
}

func (s *service) api() {
	a, db := s.a, s.a.DB
	key := func(c *ctx) actor { return actor{name: "API, key of " + c.User.S("name")} }
	show := func(c *ctx, code int, id int64) error {
		b, err := s.block(c, id)
		if err != nil {
			return err
		}
		return c.JSON(code, public(b))
	}
	a.API("GET /api/v1/blocks", "viewer", func(c *ctx) error {
		bs, err := db.All("SELECT * FROM blocks WHERE workspace_id=?1 AND (?2='' OR label=?2) ORDER BY id LIMIT 1000", c.WSID(), c.F("label"))
		if err != nil {
			return err
		}
		out := []Row{}
		for _, b := range fill(bs) {
			out = append(out, public(b))
		}
		return c.JSON(200, Row{"data": out})
	})
	a.API("GET /api/v1/blocks/{id}", "viewer", func(c *ctx) error { return show(c, 200, c.ID("id")) })
	a.API("POST /api/v1/blocks", "editor", func(c *ctx) error {
		in := struct {
			Label, Description, Text, Access string
			Size                             int64
		}{Access: "open", Size: 2000}
		if err := read(c, &in); err != nil {
			return err
		}
		var id int64
		err := s.tx(func(t tx) (err error) {
			id, err = addBlock(t, c.WSID(), c.UID(), key(c).name, in.Label, in.Description, in.Text, in.Access, in.Size)
			return err
		})
		if err != nil {
			return err
		}
		c.Audit("block.create", in.Label)
		return show(c, 201, id)
	})
	a.API("POST /api/v1/blocks/{id}/{do}", "editor", func(c *ctx) error {
		var in struct {
			Text, Old, New string
			Version, Edit  int64
		}
		if err := read(c, &in); err != nil {
			return err
		}
		var err error
		id := c.ID("id")
		switch c.R.PathValue("do") {
		case "set":
			_, err = s.edit(c.WSID(), id, key(c), "set", setText(in.Text, in.Version))
			if errors.Is(err, errStale) {
				b, err := s.block(c, id)
				if err != nil {
					return err
				}
				return c.JSON(http.StatusConflict, Row{"error": "the block has a newer version", "block": public(b)})
			}
		case "append":
			_, err = s.edit(c.WSID(), id, key(c), "append", appendText(in.Text))
		case "replace":
			_, err = s.edit(c.WSID(), id, key(c), "replace", replaceText(in.Old, in.New))
		case "restore":
			_, err = s.restore(c.WSID(), id, in.Edit, key(c))
		default:
			return platform.ErrNotFound
		}
		if err != nil {
			return err
		}
		return show(c, 200, id)
	})
	a.API("GET /api/v1/blocks/{id}/edits", "viewer", func(c *ctx) error {
		if _, err := s.block(c, c.ID("id")); err != nil {
			return err
		}
		es, err := db.All("SELECT id,version,kind,author,agent_id,before,after,created_at FROM edits WHERE block_id=? ORDER BY id DESC LIMIT 200", c.ID("id"))
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": es})
	})
	a.API("DELETE /api/v1/blocks/{id}", "editor", func(c *ctx) error {
		n, err := db.Changed("DELETE FROM blocks WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID())
		if err != nil {
			return err
		}
		if n == 0 {
			return platform.ErrNotFound
		}
		c.Audit("block.delete", c.R.PathValue("id"))
		c.W.WriteHeader(204)
		return nil
	})
	a.API("PUT /api/v1/agents/{id}/blocks/{block}", "editor", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		if err := s.attach(c.WSID(), r.I("id"), c.ID("block")); err != nil {
			return err
		}
		return c.JSON(200, Row{"ok": true})
	})
	a.API("DELETE /api/v1/agents/{id}/blocks/{block}", "editor", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		if _, err := db.Run("DELETE FROM holds WHERE agent_id=? AND block_id=?", r.I("id"), c.ID("block")); err != nil {
			return err
		}
		c.W.WriteHeader(204)
		return nil
	})
	a.API("GET /api/v1/agents/{id}/context", "viewer", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		w, err := s.window(c.WS, r)
		if err != nil {
			return err
		}
		parts := []Row{}
		for _, p := range w.Parts {
			parts = append(parts, Row{"kind": p.Kind, "title": p.Title, "tokens": p.Tokens})
		}
		return c.JSON(200, Row{"messages": w.Messages, "tools": agent.Schema(w.Tools), "window": w.Size, "used": w.Used, "reserved": w.Reserve, "left_out": w.Left, "too_large": w.Over, "parts": parts})
	})
	a.API("GET /api/v1/agents/{id}/messages", "viewer", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		q, before := c.F("q"), num(c.F("before"))
		var rs []Row
		if q != "" {
			rs, err = s.recall(r.I("id"), q, 50)
		} else {
			rs, err = db.All("SELECT id,role,author,text,calls,created_at FROM turns WHERE agent_id=? AND (?=0 OR id<?) ORDER BY id DESC LIMIT 100", r.I("id"), before, before)
		}
		if err != nil {
			return err
		}
		for _, m := range rs {
			if cs := calls(m); len(cs) > 0 {
				m["calls"] = cs
			} else {
				delete(m, "calls")
			}
		}
		if rs == nil {
			rs = []Row{}
		}
		return c.JSON(200, Row{"data": rs})
	})
	a.API("POST /api/v1/agents/{id}/messages", "editor", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		var in struct {
			Text, Author string
			Stream       bool
		}
		if err := read(c, &in); err != nil {
			return err
		}
		who := platform.Trunc(120, in.Author)
		if who == "" {
			who = c.User.S("name")
		}
		if in.Stream {
			if err := checkMessage(tidyText(in.Text)); err != nil {
				return err
			}
			ev := live(c)
			text, err := s.say(c.R.Context(), c.WS, r, who, in.Text, ev)
			if err != nil {
				ev("problem", explain(err))
				return nil
			}
			ev("done", Row{"answer": text})
			return nil
		}
		used := []any{}
		text, err := s.say(c.R.Context(), c.WS, r, who, in.Text, func(k string, v any) {
			if k == "tool" {
				used = append(used, v)
			}
		})
		if errors.Is(err, errBusy) {
			return c.JSON(http.StatusConflict, Row{"error": errBusy.Error()})
		}
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"answer": text, "tools": used})
	})
	a.API("POST /api/v1/agents/{id}/record", "editor", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		var in struct{ Messages []Said }
		if err := read(c, &in); err != nil {
			return err
		}
		n, err := s.record(r.I("id"), in.Messages)
		if err != nil {
			return err
		}
		return c.JSON(201, Row{"stored": n})
	})
	a.API("POST /api/v1/agents/{id}/use", "editor", func(c *ctx) error {
		var in struct {
			Name string
			Args map[string]string
		}
		if err := read(c, &in); err != nil {
			return err
		}
		out, edit, err := s.use(c.R.Context(), c.WSID(), c.ID("id"), in.Name, in.Args)
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"result": out, "edit": edit})
	})
	a.API("GET /api/v1/agents/{id}/archive", "viewer", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		if c.F("q") == "" {
			rs, err := db.All("SELECT id,text,tags,author,created_at FROM archive WHERE agent_id=? AND (?=0 OR id<?) ORDER BY id DESC LIMIT 100", r.I("id"), num(c.F("before")), num(c.F("before")))
			if err != nil {
				return err
			}
			return c.JSON(200, Row{"data": rs})
		}
		hs, note, err := s.find(c.R.Context(), c.WSID(), r.I("id"), c.F("q"), 30)
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": hs, "note": note})
	})
	a.API("POST /api/v1/agents/{id}/archive", "editor", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		var in struct{ Text, Tags string }
		if err := read(c, &in); err != nil {
			return err
		}
		id, err := s.archive(c.WSID(), r.I("id"), in.Text, in.Tags, key(c).name)
		if err != nil {
			return err
		}
		return c.JSON(201, Row{"id": id})
	})
	a.API("DELETE /api/v1/agents/{id}/archive/{entry}", "editor", func(c *ctx) error {
		n, err := db.Changed("DELETE FROM archive WHERE id=? AND agent_id=? AND workspace_id=?", c.ID("entry"), c.ID("id"), c.WSID())
		if err != nil {
			return err
		}
		if n == 0 {
			return platform.ErrNotFound
		}
		c.W.WriteHeader(204)
		return nil
	})
	a.API("GET /api/v1/agents/{id}/export", "viewer", func(c *ctx) error {
		r, err := s.agent(c)
		if err != nil {
			return err
		}
		f, err := s.export(r, c.F("archive") != "", c.F("messages") != "")
		if err != nil {
			return err
		}
		c.W.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, err = io.WriteString(c.W, f.json())
		return err
	})
	a.API("POST /api/v1/agents/import", "editor", func(c *ctx) error {
		raw, err := io.ReadAll(c.R.Body)
		if err != nil {
			return platform.UserError("The file is too large. Agent files may have up to 5 MB.")
		}
		f, err := parseFile(raw)
		if err != nil {
			return err
		}
		id, err := s.create(c.WS, c.UID(), key(c).name, f)
		if err != nil {
			return err
		}
		c.Audit("agents.import", f.Name)
		return c.JSON(201, Row{"id": id, "tools_not_connected": len(f.Tools)})
	})
}

func public(b Row) Row {
	return Row{"id": b["id"], "label": b["label"], "description": b["description"], "text": b["text"], "size": b["size"], "used": b["used"], "access": b["access"], "version": b["version"], "updated_at": b["updated_at"]}
}
