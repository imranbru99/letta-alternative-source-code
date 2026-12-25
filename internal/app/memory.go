package app

import (
	"database/sql"
	"errors"
	"fmt"
	"html"
	"html/template"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/imranbru99/letta-alternative-source-code/internal/platform"
)

const (
	minSize, maxSize = 100, 20000
	perAgent         = 40 // blocks in one agent
)

var labelForm = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// errStale reports that somebody else changed a block first.
var errStale = platform.UserError("Somebody changed this block while you were writing.")

// actor is who changes a memory.
type actor struct {
	name  string
	agent int64
}

func tidyText(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }

func checkBlock(label, about, text, access string, size int64) error {
	switch {
	case !labelForm.MatchString(label):
		return platform.UserError("A label starts with a small letter and has up to 40 small letters, digits, dashes or underscores.")
	case utf8.RuneCountInString(about) > 500:
		return platform.UserError("The purpose may have up to 500 characters.")
	case size < minSize || size > maxSize:
		return platform.UserError("The size limit must be between 100 and 20,000 characters.")
	case access != "open" && access != "locked":
		return platform.UserError("Access must be open or locked.")
	}
	return fits(text, size)
}

func fits(text string, size int64) error {
	if !utf8.ValidString(text) {
		return platform.UserError("The text is not valid UTF-8.")
	}
	if n := int64(utf8.RuneCountInString(text)); n > size {
		return platform.UserError(fmt.Sprintf("This text has %d characters. The limit of the block is %d.", n, size))
	}
	return nil
}

// addBlock stores a new block with its first version.
func addBlock(t tx, ws, user int64, by, label, about, text, access string, size int64) (int64, error) {
	text = tidyText(text)
	if err := checkBlock(label, about, text, access, size); err != nil {
		return 0, err
	}
	now := platform.Now()
	id, err := t.insert("blocks", Row{"workspace_id": ws, "label": label, "description": about, "text": text, "size": size, "access": access, "created_by": user, "created_at": now, "updated_at": now})
	if err != nil {
		return 0, err
	}
	_, err = t.insert("edits", Row{"workspace_id": ws, "block_id": id, "author": by, "kind": "create", "before": "", "after": text, "version": 1, "created_at": now})
	return id, err
}

// hold attaches a block to an agent.
func hold(t tx, agent, block int64) error {
	n, err := t.int("SELECT COUNT(*) FROM holds h JOIN blocks b ON b.id=h.block_id WHERE h.agent_id=? AND b.id<>? AND b.label=(SELECT label FROM blocks WHERE id=?)", agent, block, block)
	if err != nil {
		return err
	}
	if n > 0 {
		return platform.UserError("This agent already has a block with the same label.")
	}
	if n, err = t.int("SELECT COUNT(*) FROM holds WHERE agent_id=?", agent); err != nil {
		return err
	}
	if n >= perAgent {
		return platform.UserError("An agent can hold up to 40 blocks.")
	}
	_, err = t.Exec("INSERT OR IGNORE INTO holds(agent_id,block_id,pos) VALUES(?,?,(SELECT COALESCE(MAX(pos),0)+1 FROM holds WHERE agent_id=?))", agent, block, agent)
	return err
}

// edit changes the text of a block. change receives the current text and version inside
// the transaction, so two simultaneous edits are applied one after the other.
func (s *service) edit(ws, block int64, by actor, kind string, change func(text string, version int64) (string, error)) (int64, error) {
	var id int64
	err := s.tx(func(t tx) error {
		var old, access string
		var version, size int64
		err := t.QueryRow("SELECT text,version,size,access FROM blocks WHERE id=? AND workspace_id=?", block, ws).Scan(&old, &version, &size, &access)
		if errors.Is(err, sql.ErrNoRows) {
			return platform.ErrNotFound
		}
		if err != nil {
			return err
		}
		if by.agent > 0 && access != "open" {
			return platform.UserError("This block is read-only for agents.")
		}
		text, err := change(old, version)
		if err != nil {
			return err
		}
		if text = tidyText(text); text == old {
			return platform.UserError("Nothing changed: the text is the same.")
		}
		if err := fits(text, size); err != nil {
			return err
		}
		now := platform.Now()
		if _, err := t.Exec("UPDATE blocks SET text=?,version=version+1,updated_at=? WHERE id=?", text, now, block); err != nil {
			return err
		}
		id, err = t.insert("edits", Row{"workspace_id": ws, "block_id": block, "agent_id": by.agent, "author": by.name, "kind": kind, "before": old, "after": text, "version": version + 1, "created_at": now})
		return err
	})
	if err == nil {
		s.a.Hub.Publish(fmt.Sprintf("ws:%d", ws), "memory", Row{"block": block})
	}
	return id, err
}

func appendText(add string) func(string, int64) (string, error) {
	return func(old string, _ int64) (string, error) {
		if add = tidyText(add); add == "" {
			return "", platform.UserError("There is no text to add.")
		}
		return strings.TrimSpace(old + "\n" + add), nil
	}
}

func replaceText(from, to string) func(string, int64) (string, error) {
	return func(old string, _ int64) (string, error) {
		from = strings.ReplaceAll(from, "\r\n", "\n")
		if strings.TrimSpace(from) == "" {
			return "", platform.UserError("Name the text that should be replaced.")
		}
		switch strings.Count(old, from) {
		case 0:
			return "", platform.UserError("The text to replace is not in this block.")
		case 1:
			return strings.Replace(old, from, to, 1), nil
		}
		return "", platform.UserError("The text to replace occurs more than once. Quote a longer part.")
	}
}

func setText(text string, seen int64) func(string, int64) (string, error) {
	return func(_ string, v int64) (string, error) {
		if v != seen {
			return "", errStale
		}
		return text, nil
	}
}

func (s *service) restore(ws, block, edit int64, by actor) (int64, error) {
	e, err := s.a.DB.One("SELECT after FROM edits WHERE id=? AND block_id=? AND workspace_id=?", edit, block, ws)
	if err != nil {
		return 0, err
	}
	if e == nil {
		return 0, platform.ErrNotFound
	}
	return s.edit(ws, block, by, "restore", func(string, int64) (string, error) { return e.S("after"), nil })
}

// setBlock changes everything but the text of a block.
func (s *service) setBlock(ws, id int64, label, about, access string, size int64) error {
	return s.tx(func(t tx) error {
		var text string
		err := t.QueryRow("SELECT text FROM blocks WHERE id=? AND workspace_id=?", id, ws).Scan(&text)
		if errors.Is(err, sql.ErrNoRows) {
			return platform.ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := checkBlock(label, about, text, access, size); err != nil {
			return err
		}
		n, err := t.int("SELECT COUNT(*) FROM holds a JOIN holds b ON b.agent_id=a.agent_id AND b.block_id<>a.block_id JOIN blocks x ON x.id=b.block_id WHERE a.block_id=? AND x.label=?", id, label)
		if err != nil {
			return err
		}
		if n > 0 {
			return platform.UserError("An agent that holds this block already has another one with this label.")
		}
		_, err = t.Exec("UPDATE blocks SET label=?,description=?,size=?,access=?,updated_at=? WHERE id=?", label, about, size, access, platform.Now(), id)
		return err
	})
}

func (s *service) held(agent int64) ([]Row, error) {
	return s.a.DB.All("SELECT b.*,(SELECT COUNT(*) FROM holds x WHERE x.block_id=b.id) AS shared FROM holds h JOIN blocks b ON b.id=h.block_id WHERE h.agent_id=? ORDER BY h.pos,b.id", agent)
}

// fill adds the used share of a block for display.
func fill(bs []Row) []Row {
	for _, b := range bs {
		n := int64(utf8.RuneCountInString(b.S("text")))
		b["used"], b["share"] = n, min(100, n*100/max(1, b.I("size")))
	}
	return bs
}

var token = regexp.MustCompile(`\s+|[\p{L}\p{N}]+|[^\s\p{L}\p{N}]`)

// Diff marks the words that were removed and added between two texts.
func Diff(a, b string) template.HTML {
	x, y := token.FindAllString(a, -1), token.FindAllString(b, -1)
	p := 0
	for p < len(x) && p < len(y) && x[p] == y[p] {
		p++
	}
	q := 0
	for q < len(x)-p && q < len(y)-p && x[len(x)-1-q] == y[len(y)-1-q] {
		q++
	}
	var out strings.Builder
	put := func(tag string, ts []string) {
		if t := html.EscapeString(strings.Join(ts, "")); t == "" {
			return
		} else if tag == "" {
			out.WriteString(t)
		} else {
			out.WriteString("<" + tag + ">" + t + "</" + tag + ">")
		}
	}
	same := func(ts []string, first, last bool) { // long unchanged parts are shortened
		const keep = 24
		if len(ts) <= keep*2+4 {
			put("", ts)
			return
		}
		if !first {
			put("", ts[:keep])
		}
		out.WriteString("<i> … </i>")
		if !last {
			put("", ts[len(ts)-keep:])
		}
	}
	same(x[:p], true, false)
	mx, my := x[p:len(x)-q], y[p:len(y)-q]
	if len(mx)*len(my) > 1000000 || len(mx) == 0 || len(my) == 0 {
		put("del", mx)
		put("ins", my)
	} else {
		w := len(my) + 1
		l := make([]int32, (len(mx)+1)*w)
		for i := len(mx) - 1; i >= 0; i-- {
			for j := len(my) - 1; j >= 0; j-- {
				if mx[i] == my[j] {
					l[i*w+j] = l[(i+1)*w+j+1] + 1
				} else {
					l[i*w+j] = max(l[(i+1)*w+j], l[i*w+j+1])
				}
			}
		}
		var cut, add, eq []string
		flush := func() { put("del", cut); put("ins", add); cut, add = nil, nil }
		i, j := 0, 0
		for i < len(mx) || j < len(my) {
			switch {
			case i < len(mx) && j < len(my) && mx[i] == my[j]:
				if len(cut)+len(add) > 0 {
					flush()
				}
				eq = append(eq, mx[i])
				i, j = i+1, j+1
				continue
			case j >= len(my) || (i < len(mx) && l[(i+1)*w+j] >= l[i*w+j+1]):
				put("", eq)
				eq, cut = nil, append(cut, mx[i])
				i++
			default:
				put("", eq)
				eq, add = nil, append(add, my[j])
				j++
			}
		}
		put("", eq)
		flush()
	}
	same(x[len(x)-q:], false, true)
	return template.HTML(out.String())
}

func (s *service) changes(ws int64, where string, arg any, n int64) ([]Row, error) {
	rs, err := s.a.DB.All("SELECT e.*,b.label,b.version AS latest,g.name AS agent FROM edits e JOIN blocks b ON b.id=e.block_id LEFT JOIN agents g ON g.id=e.agent_id WHERE e.workspace_id=? AND "+where+" ORDER BY e.id DESC LIMIT ?", ws, arg, n)
	for _, r := range rs {
		r["diff"] = Diff(r.S("before"), r.S("after"))
	}
	return rs, err
}
