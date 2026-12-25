package app

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/imranbru99/letta-alternative-source-code/internal/agent"
	"github.com/imranbru99/letta-alternative-source-code/internal/platform"
)

const (
	maxEntry   = 4000  // characters in one archive entry
	maxArchive = 20000 // entries of one agent
)

func checkEntry(text, tags string) error {
	if n := utf8.RuneCountInString(text); n == 0 || n > maxEntry || !utf8.ValidString(text) {
		return platform.UserError("An archive entry needs between 1 and 4,000 characters.")
	}
	if len(tags) > 200 {
		return platform.UserError("Tags may have up to 200 characters.")
	}
	return nil
}

func (s *service) archive(ws, id int64, text, tags, by string) (int64, error) {
	text, tags = tidyText(text), strings.Join(strings.Fields(tags), " ")
	if err := checkEntry(text, tags); err != nil {
		return 0, err
	}
	if s.a.DB.Int("SELECT COUNT(*) FROM archive WHERE agent_id=?", id) >= maxArchive {
		return 0, platform.UserError("The archive of this agent is full. It can hold 20,000 entries.")
	}
	return s.a.DB.Insert("archive", Row{"workspace_id": ws, "agent_id": id, "text": text, "tags": tags, "author": by, "created_at": platform.Now()})
}

// embedder is the embeddings endpoint of a workspace, or the one of the server.
func (s *service) embedder(ws int64) agent.Model {
	r, _ := s.a.DB.One("SELECT * FROM meaning WHERE workspace_id=?", ws)
	if r != nil {
		return agent.Model{Base: r.S("base"), Name: r.S("model"), Key: s.a.Open(r.S("key")), AllowPrivate: s.a.Cfg.AllowPrivateNet}
	}
	return agent.Model{Base: os.Getenv("EMBED_BASE_URL"), Name: os.Getenv("EMBED_MODEL"), Key: os.Getenv("EMBED_API_KEY"), AllowPrivate: true}
}

// space names the vectors of one endpoint. Vectors of another model cannot be compared.
func space(m agent.Model) string { return m.Name + "@" + m.Base }

func pack(v []float32) []byte {
	b := make([]byte, 0, len(v)*4)
	for _, x := range v {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(x))
	}
	return b
}

// near is the cosine similarity of a vector and a stored one.
func near(v []float32, b string) float64 {
	if len(b) != len(v)*4 {
		return -1
	}
	var dot, x2, y2 float64
	for i, x := range v {
		y := float64(math.Float32frombits(uint32(b[i*4]) | uint32(b[i*4+1])<<8 | uint32(b[i*4+2])<<16 | uint32(b[i*4+3])<<24))
		dot, x2, y2 = dot+float64(x)*y, x2+float64(x)*float64(x), y2+y*y
	}
	if x2 == 0 || y2 == 0 {
		return -1
	}
	return dot / math.Sqrt(x2*y2)
}

// Hit is one search result.
type Hit struct {
	ID        int64  `json:"id"`
	Text      string `json:"text"`
	Tags      string `json:"tags,omitempty"`
	Author    string `json:"author,omitempty"`
	CreatedAt int64  `json:"created_at"`
	By        string `json:"found_by"`
	score     float64
}

// find searches an archive by words and, when an embeddings endpoint is connected, by meaning.
// The text explains why the search by meaning was left out, if it was.
func (s *service) find(x context.Context, ws, id int64, q string, limit int) ([]Hit, string, error) {
	hits := map[int64]*Hit{}
	add := func(r Row, by string, rank int) {
		h := hits[r.I("id")]
		if h == nil {
			h = &Hit{ID: r.I("id"), Text: r.S("text"), Tags: r.S("tags"), Author: r.S("author"), CreatedAt: r.I("created_at"), By: by}
			hits[h.ID] = h
		} else if h.By != by {
			h.By = "words and meaning"
		}
		h.score += 1 / float64(20+rank)
	}
	if m := match(q); m != "" {
		rs, err := s.a.DB.All("SELECT a.* FROM archive_words w JOIN archive a ON a.id=w.rowid WHERE archive_words MATCH ? AND a.agent_id=? ORDER BY bm25(archive_words,1.0,2.0) LIMIT 20", m, id)
		if err != nil {
			return nil, "", err
		}
		for i, r := range rs {
			add(r, "words", i)
		}
	}
	note := ""
	if e := s.embedder(ws); e.Ready() && strings.TrimSpace(q) != "" {
		qx, cancel := context.WithTimeout(x, 8*time.Second)
		vs, err := e.Embed(qx, []string{platform.Trunc(2000, q)})
		cancel()
		if err != nil {
			slog.Warn("embeddings failed", "err", err)
			note = "The embeddings endpoint did not answer, so this search used words only."
		} else {
			rs, err := s.a.DB.All("SELECT id,vector FROM archive WHERE agent_id=? AND vector_by=?", id, space(e))
			if err != nil {
				return nil, "", err
			}
			type pair struct {
				id int64
				n  float64
			}
			ps := []pair{}
			for _, r := range rs {
				if n := near(vs[0], r.S("vector")); n > .2 {
					ps = append(ps, pair{r.I("id"), n})
				}
			}
			slices.SortFunc(ps, func(a, b pair) int {
				if a.n > b.n {
					return -1
				} else if a.n < b.n {
					return 1
				}
				return int(a.id - b.id)
			})
			for i, p := range ps[:min(20, len(ps))] {
				r, err := s.a.DB.One("SELECT * FROM archive WHERE id=?", p.id)
				if err == nil && r != nil {
					add(r, "meaning", i)
				}
			}
		}
	}
	out := []Hit{}
	for _, h := range hits {
		out = append(out, *h)
	}
	slices.SortFunc(out, func(a, b Hit) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		return int(b.ID - a.ID)
	})
	return out[:min(limit, len(out))], note, nil
}

// index adds missing vectors in the background, one batch at a time.
func (s *service) index(x context.Context) {
	ws, err := s.a.DB.All("SELECT DISTINCT workspace_id FROM archive")
	if err != nil {
		slog.Error("index", "err", err)
		return
	}
	for _, r := range ws {
		id := r.I("workspace_id")
		if t, ok := s.rest.Load(id); ok && time.Now().Before(t.(time.Time)) {
			continue
		}
		e := s.embedder(id)
		if !e.Ready() {
			continue
		}
		if _, taken := s.busy.LoadOrStore(-id, true); taken { // the other loop works on it
			continue
		}
		if err := s.vectors(x, id, e); err != nil {
			slog.Warn("embeddings failed, trying again in a minute", "workspace", id, "err", err)
			s.rest.Store(id, time.Now().Add(time.Minute))
		}
		s.busy.Delete(-id)
	}
}

func (s *service) vectors(x context.Context, ws int64, e agent.Model) error {
	for range 20 {
		rs, err := s.a.DB.All("SELECT id,text,tags FROM archive WHERE workspace_id=? AND vector_by<>? LIMIT 32", ws, space(e))
		if err != nil || len(rs) == 0 {
			return err
		}
		texts := []string{}
		for _, r := range rs {
			texts = append(texts, strings.TrimSpace(r.S("tags")+"\n"+r.S("text")))
		}
		vs, err := e.Embed(x, texts)
		if err != nil {
			return err
		}
		for i, r := range rs {
			if _, err := s.a.DB.Run("UPDATE archive SET vector=?,vector_by=? WHERE id=?", pack(vs[i]), space(e), r.I("id")); err != nil {
				return err
			}
		}
	}
	return nil
}

// recall searches the messages of an agent, also those behind a summary.
func (s *service) recall(id int64, q string, limit int) ([]Row, error) {
	m := match(q)
	if m == "" {
		return nil, nil
	}
	return s.a.DB.All("SELECT t.id,t.role,t.author,t.text,t.created_at FROM turn_words w JOIN turns t ON t.id=w.rowid WHERE turn_words MATCH ? AND t.agent_id=? ORDER BY bm25(turn_words),t.id DESC LIMIT ?", m, id, limit)
}

func (s *service) setMeaning(x context.Context, ws int64, base, model, key string, keep bool) error {
	base, model = strings.TrimRight(strings.TrimSpace(base), "/"), strings.TrimSpace(model)
	s.rest.Delete(ws)
	if base == "" && model == "" {
		_, err := s.a.DB.Run("DELETE FROM meaning WHERE workspace_id=?", ws)
		return err
	}
	if (!strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://")) || model == "" {
		return platform.UserError("Enter an endpoint that starts with http:// or https:// and the name of a model.")
	}
	old, err := s.a.DB.One("SELECT * FROM meaning WHERE workspace_id=?", ws)
	if err != nil {
		return err
	}
	if key == "" && keep && old.S("base") == base { // a stored key is never sent to a new address
		key = s.a.Open(old.S("key"))
	}
	m := agent.Model{Base: base, Name: model, Key: key, AllowPrivate: s.a.Cfg.AllowPrivateNet}
	if _, err := m.Embed(x, []string{"test"}); err != nil {
		slog.Warn("embeddings test", "err", err)
		return platform.UserError("The endpoint did not return embeddings, so nothing was saved: " + reason(err))
	}
	sealed := ""
	if key != "" {
		sealed = s.a.Seal(key)
	}
	_, err = s.a.DB.Run("INSERT INTO meaning(workspace_id,base,model,key) VALUES(?,?,?,?) ON CONFLICT(workspace_id) DO UPDATE SET base=excluded.base,model=excluded.model,key=excluded.key", ws, base, model, sealed)
	return err
}

var answered = regexp.MustCompile(`returned \d+`)

// reason is a short cause that is safe to show.
func reason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(err.Error(), "Client.Timeout"):
		return "it took too long."
	case strings.Contains(err.Error(), "blocked"):
		return "private and local addresses are blocked."
	case answered.MatchString(err.Error()): // the text behind the status may be private, so it stays in the log
		return "it " + answered.FindString(err.Error()) + "."
	case strings.Contains(err.Error(), "empty"), strings.Contains(err.Error(), "unreadable"), strings.Contains(err.Error(), "incomplete"):
		return "its answer was empty or unreadable."
	}
	return "it could not be reached."
}
