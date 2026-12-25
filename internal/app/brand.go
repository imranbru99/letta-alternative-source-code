// Package app contains the product modules.
package app

import "github.com/imranbru99/letta-alternative-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Holdfast", Tagline: "Agents that keep what they learn",
	Description: "Holdfast is a self-hosted server for AI agents with a lasting memory. See every block they remember, every change they make to it and exactly what is sent to the language model.",
	Repo:        "https://github.com/imranbru99/letta-alternative-source-code",
	Features: []platform.Feature{
		{Icon: "layers", Title: "Memory in named blocks", Text: "An agent carries short texts such as “customer” or “house rules” in every request. Each block has a purpose and a size limit."},
		{Icon: "users", Title: "One block, many agents", Text: "Attach the same block to several agents. A change by one is known to all, and changes made at the same moment are both kept."},
		{Icon: "list", Title: "A record of every change", Text: "See what an agent wrote into its memory, before and after, and bring back any earlier text."},
		{Icon: "chart", Title: "The context window, laid open", Text: "Instructions, blocks, tools, summary and messages: read each part as the model gets it, with its size."},
		{Icon: "folder", Title: "An archive without a size limit in the prompt", Text: "Agents store facts outside the prompt and look them up by words, or by meaning when you connect an embeddings endpoint."},
		{Icon: "plug", Title: "Tools with a gate", Text: "Turn web requests into tools. Requests that change something wait for a person unless a manager decides otherwise."},
	},
	FAQ: []platform.QA{
		{Q: "Do I need a language model?", A: "For answers, yes. Connect any endpoint that follows the OpenAI format. Without one, Holdfast still stores and edits memory, shows the context, keeps versions, imports and exports agents and serves all of this through the API. It never makes up an answer."},
		{Q: "Can I use my own program to call the model?", A: "Yes. Your program can read the finished context through the API, send it to any model, pass memory changes back and record the messages."},
		{Q: "How exact are the sizes?", A: "They are estimates: one token for four plain letters and one for every other character. When the model reports its own count, it is shown next to the estimate."},
		{Q: "Can a text in memory give an agent more rights?", A: "No. What an agent may change and which tools it may call is checked by the server for each call. Text can still influence what a model says, so read-only blocks and approvals exist."},
		{Q: "What happens to old messages?", A: "Nothing is deleted. A summary takes their place in the context, the originals stay searchable, and you can undo the summary."},
		{Q: "Is Holdfast the same as Letta?", A: "No. It is an independent project with its own code and has no connection to Letta or MemGPT."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Sprout", Blurb: "To build a first agent.", Limits: map[string]int64{"messages": 200, "seats": 2, "agents": 3}, Perks: []string{"200 messages a month", "3 agents", "2 seats"}},
		{Key: "team", Name: "Kelp", Blurb: "For a team with agents in daily use.", Price: 4900, Limits: map[string]int64{"messages": 5000, "seats": 15, "agents": 50}, Perks: []string{"5,000 messages a month", "50 agents", "15 seats"}},
		{Key: "scale", Name: "Forest", Blurb: "For products built on agents.", Price: 19900, Limits: map[string]int64{"messages": -1, "seats": -1, "agents": -1}, Perks: []string{"Unlimited messages", "Unlimited agents", "Unlimited seats"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/agents", Label: "Agents", Icon: "brain", Min: "viewer"}, {Href: "/app/blocks", Label: "Blocks", Icon: "layers", Min: "viewer"}, {Href: "/app/changes", Label: "Memory log", Icon: "list", Min: "viewer"}, {Href: "/app/tools", Label: "Tools", Icon: "plug", Min: "viewer"}, {Href: "/app/requests", Label: "Requests", Icon: "check", Min: "viewer"}, {Href: "/app/templates", Label: "Templates", Icon: "file", Min: "viewer"},
	},
	Metrics: map[string]string{"messages": "messages"},
	Post: platform.Post{Title: "Give each memory one owner", Summary: "Agents forget less when somebody feels responsible.",
		Body: "A shared memory has the same trouble as a shared kitchen. Everybody uses it and nobody cleans it.\n\nSplit it into small blocks with a clear purpose, for example one about the customer, one about house rules and one about the open case. Write down who may change each of them. A block that anybody may change should be short enough to read in one breath.\n\nHoldfast shows who changed what and can bring back any earlier text. That makes it easy to be generous with reading and careful with writing."},
	About:     []string{"A holdfast is the part of a kelp plant that grips the rock while everything else moves with the sea. We think an agent needs the same: a small, firm place for what must not get lost.", "Most agents hide their memory. We wanted to open it, read it, correct it and see who changed what."},
	DocsIntro: "Create agents, read and change their memory, talk to them, or fetch the finished context for your own program.",
}
