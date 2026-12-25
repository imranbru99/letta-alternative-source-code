package app

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/letta-alternative-source-code/internal/platform"
)

type (
	// Row is a database record.
	Row = platform.Row
	ctx = platform.Ctx
)

const schema = `
CREATE TABLE IF NOT EXISTS blocks(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, label TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', text TEXT NOT NULL DEFAULT '', size INTEGER NOT NULL, access TEXT NOT NULL DEFAULT 'open', version INTEGER NOT NULL DEFAULT 1, created_by INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_blocks ON blocks(workspace_id,label);
CREATE TABLE IF NOT EXISTS holds(agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, block_id INTEGER NOT NULL REFERENCES blocks(id) ON DELETE CASCADE, pos INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(agent_id,block_id));
CREATE INDEX IF NOT EXISTS ix_holds_block ON holds(block_id);
CREATE TABLE IF NOT EXISTS edits(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, block_id INTEGER NOT NULL REFERENCES blocks(id) ON DELETE CASCADE, agent_id INTEGER NOT NULL DEFAULT 0, author TEXT NOT NULL, kind TEXT NOT NULL, before TEXT NOT NULL, after TEXT NOT NULL, version INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_edits_block ON edits(block_id,id);
CREATE INDEX IF NOT EXISTS ix_edits_ws ON edits(workspace_id,id);
CREATE TABLE IF NOT EXISTS turns(id INTEGER PRIMARY KEY AUTOINCREMENT, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, role TEXT NOT NULL, author TEXT NOT NULL DEFAULT '', text TEXT NOT NULL, calls TEXT NOT NULL DEFAULT '', call_id TEXT NOT NULL DEFAULT '', edit_id INTEGER NOT NULL DEFAULT 0, engine TEXT NOT NULL DEFAULT '', counted INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_turns ON turns(agent_id,id);
CREATE TABLE IF NOT EXISTS digests(id INTEGER PRIMARY KEY AUTOINCREMENT, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, text TEXT NOT NULL, upto INTEGER NOT NULL, folded INTEGER NOT NULL, author TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_digests ON digests(agent_id,id);
CREATE TABLE IF NOT EXISTS archive(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, text TEXT NOT NULL, tags TEXT NOT NULL DEFAULT '', author TEXT NOT NULL, vector BLOB, vector_by TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_archive ON archive(agent_id,id);
CREATE INDEX IF NOT EXISTS ix_archive_ws ON archive(workspace_id,vector_by);
CREATE VIRTUAL TABLE IF NOT EXISTS archive_words USING fts5(text, tags, tokenize='porter unicode61');
INSERT INTO archive_words(archive_words,rank) VALUES('secure-delete',1);
CREATE TRIGGER IF NOT EXISTS archive_in AFTER INSERT ON archive BEGIN INSERT INTO archive_words(rowid,text,tags) VALUES(new.id,new.text,new.tags); END;
CREATE TRIGGER IF NOT EXISTS archive_out AFTER DELETE ON archive BEGIN DELETE FROM archive_words WHERE rowid=old.id; END;
CREATE VIRTUAL TABLE IF NOT EXISTS turn_words USING fts5(text, tokenize='porter unicode61');
INSERT INTO turn_words(turn_words,rank) VALUES('secure-delete',1);
CREATE TRIGGER IF NOT EXISTS turns_in AFTER INSERT ON turns WHEN new.role IN('person','agent') AND new.text<>'' BEGIN INSERT INTO turn_words(rowid,text) VALUES(new.id,new.text); END;
CREATE TRIGGER IF NOT EXISTS turns_out AFTER DELETE ON turns BEGIN DELETE FROM turn_words WHERE rowid=old.id; END;
CREATE TABLE IF NOT EXISTS grants(agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, tool_id INTEGER NOT NULL REFERENCES tools(id) ON DELETE CASCADE, PRIMARY KEY(agent_id,tool_id));
CREATE TABLE IF NOT EXISTS asks(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, tool_id INTEGER NOT NULL REFERENCES tools(id) ON DELETE CASCADE, args TEXT NOT NULL, method TEXT NOT NULL, address TEXT NOT NULL, body TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'waiting', result TEXT NOT NULL DEFAULT '', decided_by TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, done_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_asks ON asks(workspace_id,status,id);
CREATE TABLE IF NOT EXISTS meaning(workspace_id INTEGER PRIMARY KEY, base TEXT NOT NULL, model TEXT NOT NULL, key TEXT NOT NULL DEFAULT '');
`

type service struct {
	a    *platform.App
	busy sync.Map // agents that are answering
	rest sync.Map // workspaces whose embeddings endpoint failed, with the time to try again
}

// Setup registers modules, pages and the background worker.
func Setup(bg context.Context, a *platform.App) error {
	s := &service{a: a}
	for _, m := range s.modules() {
		if err := a.AddResource(m); err != nil {
			return err
		}
	}
	if _, err := a.DB.Exec(schema); err != nil {
		return err
	}
	s.routes()
	s.api()
	a.Dashboard = s.home
	a.Starter = s.starter
	for range 2 {
		a.Every(bg, 2*time.Second, s.index)
	}
	return nil
}

func (s *service) modules() []*platform.Resource {
	return []*platform.Resource{
		{Key: "agents", Title: "Agents", Singular: "agent", Limit: "agents", Order: "name", Desc: "Each agent has its own instructions, memory blocks, archive and one continuing conversation.", Show: s.talk, Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "about", Label: "What it is for", Type: "text", List: true},
			{Name: "instructions", Label: "Instructions", Type: "textarea", Help: "Always at the top of the context. The agent cannot change them."},
			{Name: "window", Label: "Context window in tokens", Type: "number", Default: "16000", Help: "From 2,000 to 200,000. Not more than your model accepts."},
			{Name: "may_edit", Label: "May change its open memory blocks", Type: "bool", Default: "1"},
			{Name: "may_archive", Label: "May store facts in its archive", Type: "bool", Default: "1"},
			{Name: "auto_tidy", Label: "Summarise old messages when the window is full", Type: "bool", Default: "1"},
			{Name: "status", Label: "Status", Type: "select", Options: []string{"active", "paused"}, Default: "active", List: true},
		}, Check: func(_ *ctx, r Row) error {
			if n := r.I("window"); n < 2000 || n > 200000 {
				return platform.UserError("The context window must be between 2,000 and 200,000 tokens.")
			}
			if len([]rune(r.S("instructions"))) > 20000 {
				return platform.UserError("Instructions may have up to 20,000 characters.")
			}
			return nil
		}},
		{Key: "tools", Title: "Tools", Singular: "tool", Order: "name", Write: "manager", Desc: "Web requests that agents may call. Add a tool to an agent on its Parts page.", Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true, Help: "Small letters, digits and underscores, for example find_booking."},
			{Name: "about", Label: "What it does and when to use it", Type: "text", Required: true, List: true, Help: "The model reads this."},
			{Name: "method", Label: "Method", Type: "select", Options: methods, Default: "GET", List: true},
			{Name: "address", Label: "Address", Type: "url", Required: true, Help: "Use {name} for a value the agent fills in. The part before the first single slash must be fixed."},
			{Name: "params", Label: "Values", Type: "textarea", Help: "One per line: name: description. Values that are not in the address are sent in the query for GET and as JSON otherwise."},
			{Name: "secret", Label: "Authorization header", Type: "secret", Help: "Optional, for example Bearer abc. Agents never see it."},
			{Name: "approval", Label: "Approval", Type: "select", Options: []string{"ask_first", "run_alone"}, Default: "ask_first", Help: "Ask first: each request waits for an editor. Choose run alone only for requests that change nothing."},
			{Name: "status", Label: "Status", Type: "select", Options: []string{"active", "paused"}, Default: "active"},
		}, Check: s.checkTool},
		{Key: "templates", Title: "Templates", Singular: "template", Order: "name", Desc: "Agent files to start new agents from.", Show: s.template, Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "about", Label: "Description", Type: "text", List: true},
			{Name: "file", Label: "Agent file", Type: "textarea", Required: true, Help: "The JSON of an exported agent."},
		}, Check: func(_ *ctx, r Row) error {
			_, err := parseFile([]byte(r.S("file")))
			return err
		}},
	}
}

// tx is one write transaction. It takes the write lock at the start, so reads inside it are never stale.
type tx struct{ *sql.Tx }

func (s *service) tx(fn func(tx) error) error {
	t, err := s.a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	if err := fn(tx{t}); err != nil {
		return err
	}
	return t.Commit()
}

func (t tx) insert(table string, r Row) (int64, error) {
	cols, marks, args := []string{}, []string{}, []any{}
	for k, v := range r {
		cols, marks, args = append(cols, k), append(marks, "?"), append(args, v)
	}
	res, err := t.Exec("INSERT INTO "+table+"("+strings.Join(cols, ",")+") VALUES("+strings.Join(marks, ",")+")", args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (t tx) int(q string, args ...any) (n int64, err error) {
	err = t.QueryRow(q, args...).Scan(&n)
	return n, err
}

var word = regexp.MustCompile(`[\p{L}\p{N}]+`)

// match turns free text into a full-text query. Words are quoted, so operators have no effect.
func match(q string) string {
	ws := word.FindAllString(strings.ToLower(q), 24)
	keep := []string{}
	for _, w := range ws {
		if len([]rune(w)) > 1 && !common[w] {
			keep = append(keep, `"`+w+`"`)
		}
	}
	if len(keep) == 0 {
		for _, w := range ws {
			keep = append(keep, `"`+w+`"`)
		}
	}
	return strings.Join(keep, " OR ")
}

var common = map[string]bool{}

func init() {
	for _, w := range strings.Fields("a about after all also am an and any are as at be been but by can did do does for from had has have he her his how i if in into is it its me my no not of on or our she so some than that the their them then there they this to us was we were what when where which who why will with would you your") {
		common[w] = true
	}
}

func num(v any) int64 { return Row{"n": v}.I("n") }
