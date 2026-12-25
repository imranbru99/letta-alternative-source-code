package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/letta-alternative-source-code/internal/agent"
	"github.com/imranbru99/letta-alternative-source-code/internal/platform"
)

var (
	methods  = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}
	toolForm = regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)
	blank    = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)
	own      = []string{"memory_append", "memory_replace", "archive_add", "archive_search", "history_search"}
)

// values reads the “name: description” lines of a tool.
func values(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		n, d, _ := strings.Cut(l, ":")
		if n = strings.TrimSpace(n); !toolForm.MatchString(n) && !(len(n) == 1 && n >= "a" && n <= "z") {
			return nil, platform.UserError("The value “" + platform.Trunc(40, n) + "” needs small letters, digits and underscores only.")
		}
		if out[n] != "" {
			return nil, platform.UserError("The value " + n + " is listed twice.")
		}
		if out[n] = strings.TrimSpace(d); out[n] == "" {
			out[n] = strings.ReplaceAll(n, "_", " ")
		}
	}
	if len(out) > 20 {
		return nil, platform.UserError("A tool can have up to 20 values.")
	}
	return out, nil
}

func (s *service) checkTool(c *ctx, r Row) error {
	if !toolForm.MatchString(r.S("name")) || slices.Contains(own, r.S("name")) {
		return platform.UserError("The name needs 2 to 40 small letters, digits or underscores, and must not be the name of a memory tool.")
	}
	if s.a.DB.Int("SELECT COUNT(*) FROM tools WHERE workspace_id=? AND name=? AND id<>?", c.WSID(), r.S("name"), r.I("id")) > 0 {
		return platform.UserError("Another tool has this name.")
	}
	vs, err := values(r.S("params"))
	if err != nil {
		return err
	}
	for _, m := range blank.FindAllStringSubmatch(r.S("address"), -1) {
		if vs[m[1]] == "" {
			return platform.UserError("The address uses {" + m[1] + "}, but this value is not listed.")
		}
	}
	u, err := url.Parse(blank.ReplaceAllString(r.S("address"), "x"))
	if err != nil || u.Host == "" || u.User != nil {
		return platform.UserError("This address cannot be read.")
	}
	return fixedHost(r.S("address"))
}

func fixedHost(address string) error {
	_, rest, _ := strings.Cut(address, "://")
	if host := rest[:len(rest)-len(strings.TrimLeft(rest, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-:[]"))]; host == "" || (len(rest) > len(host) && rest[len(host)] != '/' && rest[len(host)] != '?') {
		return platform.UserError("The server name in the address must be fixed. Use values only after it.")
	}
	return nil
}

// request fills in the values. Values are escaped, so they cannot change the server or the path structure.
func request(t Row, args map[string]string) (method, address, body string, err error) {
	vs, err := values(t.S("params"))
	if err != nil {
		return "", "", "", err
	}
	rest, method := map[string]string{}, t.S("method")
	for k := range vs {
		if strings.TrimSpace(args[k]) == "" {
			return "", "", "", platform.UserError("The value " + k + " is missing.")
		}
		rest[k] = args[k]
	}
	base, query, hasQuery := strings.Cut(t.S("address"), "?")
	put := func(in string, esc func(string) string) string {
		return blank.ReplaceAllStringFunc(in, func(m string) string {
			k := m[1 : len(m)-1]
			delete(rest, k)
			v := args[k]
			if v == "." || v == ".." { // these would move to another path
				v = "_"
			}
			return esc(v)
		})
	}
	address = put(base, url.PathEscape)
	if hasQuery {
		address += "?" + put(query, url.QueryEscape)
	}
	if method == "GET" || method == "DELETE" {
		q := url.Values{}
		for k, v := range rest {
			q.Set(k, v)
		}
		if len(q) > 0 {
			sep := "?"
			if hasQuery {
				sep = "&"
			}
			address += sep + q.Encode()
		}
		return method, address, "", nil
	}
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	err = e.Encode(rest)
	return method, address, strings.TrimSpace(b.String()), err
}

// send performs a request of a tool and returns status and text for the agent.
func (s *service) send(x context.Context, t Row, method, address, body string) (string, error) {
	x, cancel := context.WithTimeout(x, 25*time.Second)
	defer cancel()
	rq, err := http.NewRequestWithContext(x, method, address, strings.NewReader(body))
	if err != nil {
		return "", platform.UserError("The address could not be used.")
	}
	if body != "" {
		rq.Header.Set("Content-Type", "application/json")
	}
	if k := s.a.Open(t.S("secret")); k != "" {
		rq.Header.Set("Authorization", k)
	}
	cl := agent.Client(s.a.Cfg.AllowPrivateNet, 25*time.Second)
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	rs, err := cl.Do(rq)
	if err != nil {
		slog.Warn("tool request failed", "tool", t.S("name"), "err", err)
		return "", platform.UserError("The request failed: " + reason(err))
	}
	defer rs.Body.Close()
	b, err := io.ReadAll(io.LimitReader(rs.Body, 1<<20))
	if err != nil {
		return "", platform.UserError("The answer broke off.")
	}
	text := string(b)
	if strings.Contains(rs.Header.Get("Content-Type"), "html") {
		text = agent.Text(text)
	}
	text = strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", ""), "")
	if k := s.a.Open(t.S("secret")); len(k) > 7 {
		text = strings.ReplaceAll(text, k, "[hidden]") // some services echo headers
	}
	out := fmt.Sprintf("Status %d\n%s", rs.StatusCode, platform.Trunc(8000, text))
	if rs.StatusCode >= 300 {
		return "", platform.UserError(out)
	}
	return out, nil
}

// tools lists what the settings of an agent allow right now.
func (s *service) tools(ws, a Row) []agent.Tool {
	out := []agent.Tool{}
	if a.B("may_edit") {
		out = append(out,
			agent.Tool{Name: "memory_append", Desc: "Add a line to one of your memory blocks.", Params: map[string]string{"label": "Label of the block", "text": "The line to add"}},
			agent.Tool{Name: "memory_replace", Desc: "Replace a text in one of your memory blocks, or delete it with an empty new text.", Params: map[string]string{"label": "Label of the block", "old": "The exact text to replace. It must occur once.", "new": "The new text"}})
	}
	if a.B("may_archive") {
		out = append(out, agent.Tool{Name: "archive_add", Desc: "Store a fact that is not needed all the time.", Params: map[string]string{"text": "The fact as a full sentence", "tags": "A few words that help to find it"}})
	}
	out = append(out,
		agent.Tool{Name: "archive_search", Desc: "Search your archive.", Params: map[string]string{"query": "Words to look for"}},
		agent.Tool{Name: "history_search", Desc: "Search all earlier messages, also those you no longer see.", Params: map[string]string{"query": "Words to look for"}})
	ts, err := s.a.DB.All("SELECT t.* FROM grants g JOIN tools t ON t.id=g.tool_id WHERE g.agent_id=? AND t.workspace_id=? AND t.status='active' ORDER BY t.name", a.I("id"), ws.I("id"))
	if err != nil {
		slog.Error("tools", "err", err)
	}
	for _, t := range ts {
		vs, err := values(t.S("params"))
		if err != nil {
			continue
		}
		d := t.S("about")
		if t.S("approval") != "run_alone" {
			d += " A person has to approve each request."
		}
		out = append(out, agent.Tool{Name: t.S("name"), Desc: d, Params: vs})
	}
	return out
}

// use runs one call of an agent. Rights are read from the database for every call,
// so nothing that is written in a memory, a message or a tool answer can widen them.
func (s *service) use(x context.Context, ws, id int64, name string, args map[string]string) (string, int64, error) {
	db := s.a.DB
	a, err := db.One("SELECT * FROM agents WHERE id=? AND workspace_id=?", id, ws)
	if err != nil {
		return "", 0, err
	}
	if a == nil {
		return "", 0, platform.ErrNotFound
	}
	by := actor{a.S("name"), id}
	switch name {
	case "memory_append", "memory_replace":
		if !a.B("may_edit") {
			return "", 0, platform.UserError("This agent may not change its memory.")
		}
		b, err := db.One("SELECT b.* FROM holds h JOIN blocks b ON b.id=h.block_id WHERE h.agent_id=? AND b.label=?", id, strings.TrimSpace(args["label"]))
		if err != nil {
			return "", 0, err
		}
		if b == nil {
			return "", 0, platform.UserError("You have no block with this label.")
		}
		change, kind := appendText(args["text"]), "append"
		if name == "memory_replace" {
			change, kind = replaceText(args["old"], args["new"]), "replace"
		}
		e, err := s.edit(ws, b.I("id"), by, kind, change)
		if err != nil {
			return "", 0, err
		}
		return "Saved in " + b.S("label") + ".", e, nil
	case "archive_add":
		if !a.B("may_archive") {
			return "", 0, platform.UserError("This agent may not add to its archive.")
		}
		if _, err := s.archive(ws, id, args["text"], args["tags"], by.name); err != nil {
			return "", 0, err
		}
		return "Stored in the archive.", 0, nil
	case "archive_search":
		hs, note, err := s.find(x, ws, id, args["query"], 6)
		if err != nil {
			return "", 0, err
		}
		if len(hs) == 0 {
			return strings.TrimSpace("Nothing found. " + note), 0, nil
		}
		var b strings.Builder
		for _, h := range hs {
			fmt.Fprintf(&b, "- %s: %s\n", time.Unix(h.CreatedAt, 0).UTC().Format("2006-01-02"), h.Text)
		}
		return strings.TrimSpace(b.String() + note), 0, nil
	case "history_search":
		rs, err := s.recall(id, args["query"], 6)
		if err != nil {
			return "", 0, err
		}
		if len(rs) == 0 {
			return "Nothing found.", 0, nil
		}
		var b strings.Builder
		for _, r := range rs {
			fmt.Fprintf(&b, "- %s, %s: %s\n", time.Unix(r.I("created_at"), 0).UTC().Format("2006-01-02"), r.S("author"), platform.Trunc(600, r.S("text")))
		}
		return strings.TrimSpace(b.String()), 0, nil
	}
	t, err := db.One("SELECT t.* FROM grants g JOIN tools t ON t.id=g.tool_id WHERE g.agent_id=? AND t.workspace_id=? AND t.name=? AND t.status='active'", id, ws, name)
	if err != nil {
		return "", 0, err
	}
	if t == nil {
		return "", 0, platform.UserError("There is no tool with this name.")
	}
	method, address, body, err := request(t, args)
	if err != nil {
		return "", 0, err
	}
	if t.S("approval") == "run_alone" {
		out, err := s.send(x, t, method, address, body)
		return out, 0, err
	}
	if db.Int("SELECT COUNT(*) FROM asks WHERE agent_id=? AND status='waiting'", id) >= 20 {
		return "", 0, platform.UserError("Twenty requests already wait for approval.")
	}
	raw, _ := json.Marshal(args)
	if _, err := db.Insert("asks", Row{"workspace_id": ws, "agent_id": id, "tool_id": t.I("id"), "args": string(raw), "method": method, "address": address, "body": body, "created_at": platform.Now()}); err != nil {
		return "", 0, err
	}
	s.a.NotifyWorkspace(ws, "editor", a.S("name")+" asks to use "+name, "/app/requests")
	return "The request waits for a person's approval. It has not been sent.", 0, nil
}

// decide sends or declines a waiting request. Only the first decision counts.
func (s *service) decide(x context.Context, ws, id int64, by string, yes bool) (string, error) {
	db := s.a.DB
	r, err := db.One("SELECT * FROM asks WHERE id=? AND workspace_id=?", id, ws)
	if err != nil {
		return "", err
	}
	if r == nil {
		return "", platform.ErrNotFound
	}
	t, err := db.One("SELECT t.* FROM grants g JOIN tools t ON t.id=g.tool_id WHERE g.agent_id=? AND t.id=? AND t.status='active'", r.I("agent_id"), r.I("tool_id"))
	if err != nil {
		return "", err
	}
	if yes {
		args := map[string]string{}
		_ = json.Unmarshal([]byte(r.S("args")), &args)
		if t == nil {
			return "", platform.UserError("The agent no longer has this tool. Decline the request.")
		}
		if m, a, b, err := request(t, args); err != nil || m != r.S("method") || a != r.S("address") || b != r.S("body") {
			return "", platform.UserError("The tool was changed after this request. Decline it and let the agent ask again.")
		}
	}
	to := "declined"
	if yes {
		to = "sending"
	}
	n, err := db.Changed("UPDATE asks SET status=?,decided_by=?,done_at=? WHERE id=? AND status='waiting'", to, by, platform.Now(), id)
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", platform.UserError("Somebody already decided this request.")
	}
	name, _ := db.One("SELECT name FROM tools WHERE id=?", r.I("tool_id"))
	note, result := by+" declined your request "+name.S("name")+". It was not sent.", ""
	if yes {
		out, err := s.send(context.WithoutCancel(x), t, r.S("method"), r.S("address"), r.S("body"))
		to, result = "done", out
		if err != nil {
			to, result = "failed", err.Error()
		}
		if _, err := db.Run("UPDATE asks SET status=?,result=? WHERE id=?", to, result, id); err != nil {
			return "", err
		}
		note = by + " approved your request " + name.S("name") + ". Result:\n" + result
	}
	_, err = db.Insert("turns", Row{"agent_id": r.I("agent_id"), "role": "notice", "text": note, "created_at": platform.Now()})
	return to, err
}
