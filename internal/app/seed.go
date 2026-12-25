package app

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/imranbru99/letta-alternative-source-code/internal/agent"
	"github.com/imranbru99/letta-alternative-source-code/internal/platform"
)

func (s *service) starter(ws, owner int64) error {
	w, err := s.a.DB.One("SELECT * FROM workspaces WHERE id=?", ws)
	if err != nil {
		return err
	}
	_, err = s.create(w, owner, "Holdfast", File{Name: "First agent", About: "Remembers what you tell it", Instructions: "You help the people in this workspace. Answer briefly. Keep what matters for later in your memory.", Window: 16000, MayEdit: true, MayArchive: true, AutoTidy: true, Blocks: []Held{
		{"people", "Who you work with, and how they like to work", "", 2000, "open"},
		{"goals", "What the people want to reach at the moment", "", 1500, "open"},
	}})
	return err
}

// Seed adds sample records for the demo.
func Seed(a *platform.App, ws, owner int64) error {
	s, db := &service{a: a}, a.DB
	w, err := db.One("SELECT * FROM workspaces WHERE id=?", ws)
	if err != nil {
		return err
	}
	const by = "Olivia Owner"
	desk, err := s.create(w, owner, by, File{Name: "Ferry desk", About: "Answers passengers of the Skerry Line", Window: 8000, MayEdit: true, MayArchive: true, AutoTidy: true,
		Instructions: "You work at the desk of the Skerry Line, a small ferry company with two boats. Answer passengers in a friendly and brief way. Use the house rules. When a regular passenger tells you something that will matter again, note it.",
		Blocks: []Held{
			{"house_rules", "Rules of the company. Only people change them.", "Boats leave on time. The gate closes 10 minutes before departure.\nDogs travel free on a lead. Bicycles cost 4 euros.\nGroups of 10 or more need a booking.\nRefunds only when we cancel a trip.", 1200, "locked"},
			{"regulars", "Regular passengers and what they need", "Ines Moreau, island school: brings 24 pupils on the first Monday of each month.\nMr Halvorsen: uses a wheelchair, needs the ramp on the port side.", 1500, "open"},
			{"this_week", "What is different this week", "The Marta is in the yard until Friday. All trips run with the Petrel, 40 seats.", 800, "open"},
		},
		Archive: []Fact{
			{"The pier at North Skerry was rebuilt in 2024. The new ramp carries wheelchairs and cargo bikes.", "pier ramp access"},
			{"In a south-westerly wind above 7 the evening trip is cancelled first. The skipper decides by 15:00.", "weather wind cancel"},
			{"The café on the island opens only from May to September.", "island food"},
			{"Lost property is kept in the harbour office for three months.", "lost found"},
			{"The island school pays by invoice at the end of the month, address: school office, North Skerry.", "school invoice"},
			{"The last bus from the harbour to the town leaves at 21:40, on Sundays at 20:10.", "bus town evening"},
			{"Seal trips are offered in June and July. Children under six travel free.", "seals summer children"},
		}})
	if err != nil {
		return err
	}
	rota, err := s.create(w, owner, by, File{Name: "Rota planner", About: "Plans crews and boats", Window: 8000, MayEdit: true, MayArchive: true, AutoTidy: true,
		Instructions: "You plan the crew for the Skerry Line. Every trip needs a skipper and a deckhand. Nobody works more than ten hours a day.",
		Blocks:       []Held{{"crew", "Skippers and deckhands with their limits", "Skippers: Aud, Tomas. Tomas does not work on Wednesdays.\nDeckhands: Kim, Bo, Sanna. Sanna is in training until March.", 1200, "open"}}})
	if err != nil {
		return err
	}
	if _, err := s.create(w, owner, by, File{Name: "Newsletter helper", About: "Drafts the monthly letter to islanders", Window: 4000, MayEdit: false, MayArchive: false, Instructions: "Write short letters in plain language. No exclamation marks.", Blocks: []Held{{"tone", "How the letter should sound", "Like a neighbour at the pier. Weather first, then dates.", 600, "open"}}}); err != nil {
		return err
	}
	ids := map[string]int64{}
	bs, err := s.held(desk)
	if err != nil {
		return err
	}
	for _, b := range bs {
		ids[b.S("label")] = b.I("id")
	}
	for _, l := range []string{"house_rules", "this_week"} {
		if err := s.attach(ws, rota, ids[l]); err != nil {
			return err
		}
	}
	tool := func(r Row) (int64, error) {
		r["workspace_id"], r["created_by"], r["created_at"], r["status"] = ws, owner, platform.Now(), "active"
		return db.Insert("tools", r)
	}
	free, err := tool(Row{"name": "free_seats", "about": "Shows the free seats of all trips on one day.", "method": "GET", "address": "https://boats.example.com/api/seats", "params": "day: Date as YYYY-MM-DD", "approval": "run_alone"})
	if err != nil {
		return err
	}
	book, err := tool(Row{"name": "book_group", "about": "Books seats for a group of 10 or more.", "method": "POST", "address": "https://boats.example.com/api/trips/{trip}/groups", "params": "trip: Number of the trip\nname: Name of the group\nseats: Number of seats", "approval": "ask_first"})
	if err != nil {
		return err
	}
	for _, t := range []int64{free, book} {
		if _, err := db.Run("INSERT INTO grants(agent_id,tool_id) VALUES(?,?)", desk, t); err != nil {
			return err
		}
	}
	// a sample conversation: the texts are written by hand, the changes to the memory are real
	at := platform.Now() - 5*3600
	say := func(role, who, text string, cs []agent.ToolCall, call string, edit int64) error {
		at += 40
		b := ""
		if len(cs) > 0 {
			j, _ := json.Marshal(cs)
			b = string(j)
		}
		_, err := db.Insert("turns", Row{"agent_id": desk, "role": role, "author": who, "text": text, "calls": b, "call_id": call, "edit_id": edit, "created_at": at})
		return err
	}
	n := 0
	ask := func(q, before string, uses [][2]string, answer string) error {
		if err := say("person", "Elena Editor", q, nil, "", 0); err != nil {
			return err
		}
		cs := []agent.ToolCall{}
		for _, u := range uses {
			n++
			c := agent.ToolCall{ID: fmt.Sprintf("sample_%d", n), Type: "function"}
			c.Function.Name, c.Function.Arguments = u[0], u[1]
			cs = append(cs, c)
		}
		if len(cs) > 0 {
			if err := say("agent", "Ferry desk", before, cs, "", 0); err != nil {
				return err
			}
			for _, c := range cs {
				args := map[string]string{}
				if err := json.Unmarshal([]byte(c.Function.Arguments), &args); err != nil {
					return err
				}
				out, edit, err := s.use(context.Background(), ws, desk, c.Function.Name, args)
				if err != nil {
					return err
				}
				if err := say("tool", c.Function.Name, out, nil, c.ID, edit); err != nil {
					return err
				}
			}
		}
		return say("agent", "Ferry desk", answer, nil, "", 0)
	}
	for _, t := range []struct {
		q, before string
		uses      [][2]string
		answer    string
	}{
		{"A passenger asks if she can take her cargo bike to North Skerry.", "", [][2]string{{"archive_search", `{"query":"cargo bike ramp"}`}}, "Yes. The new ramp at North Skerry carries cargo bikes. The bike costs 6 euros. She should be at the gate at least 10 minutes before departure."},
		{"Mr Halvorsen called. He now has an electric wheelchair and asks if that is a problem.", "", [][2]string{{"memory_replace", `{"label":"regulars","old":"uses a wheelchair, needs the ramp on the port side.","new":"uses an electric wheelchair (since December), needs the ramp on the port side and a charging point on day trips."}`}}, "No problem: the ramp carries electric wheelchairs. I noted it, so the crew prepares the ramp and a charging point for him."},
		{"Ines Moreau from the school wants to come with 24 pupils on the first Monday of January, trip 118. Can you book that?", "I note the date and ask for the booking.", [][2]string{{"book_group", `{"trip":"118","name":"Island school","seats":"26"}`}, {"memory_append", `{"label":"regulars","text":"Island school, January: 24 pupils and 2 teachers on trip 118."}`}}, "I prepared a booking for 26 seats: 24 pupils and 2 teachers. **It is not sent yet.** Please approve it under Requests. With 40 seats on the Petrel, 14 seats stay free for other passengers."},
	} {
		if err := ask(t.q, t.before, t.uses, t.answer); err != nil {
			return err
		}
	}
	if _, _, err := s.use(context.Background(), ws, rota, "memory_append", map[string]string{"label": "this_week", "text": "Tomas is ill until Thursday. Aud takes the evening trips."}); err != nil {
		return err
	}
	if _, err := s.edit(ws, ids["house_rules"], actor{name: "Mahin Manager"}, "set", replaceText("Bicycles cost 4 euros.", "Bicycles cost 4 euros, cargo bikes 6 euros.")); err != nil {
		return err
	}
	f, err := s.agentFile(ws, desk)
	if err != nil {
		return err
	}
	f.Name, f.About = "Front desk", "Answers customers with house rules and notes about regulars"
	f.Blocks = []Held{{"house_rules", "Rules of the company. Only people change them.", "", 1200, "locked"}, {"regulars", "Regular customers and what they need", "", 1500, "open"}}
	f.Instructions = "You work at the front desk. Answer in a friendly and brief way. Use the house rules. When a regular customer tells you something that will matter again, note it."
	_, err = db.Insert("templates", Row{"workspace_id": ws, "created_by": owner, "created_at": platform.Now(), "name": f.Name, "about": f.About, "file": f.json()})
	return err
}

func (s *service) agentFile(ws, id int64) (File, error) {
	r, err := s.a.Record("agents", ws, id)
	if err != nil {
		return File{}, err
	}
	return s.export(r, false, false)
}
