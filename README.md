# Holdfast: a self-hosted Letta alternative in Go

**AI agents that keep what they learn, with a memory you can read, correct and roll back.** Holdfast is an open-source counterpart of Letta (MemGPT) for developers and teams. Each agent holds named memory blocks, an archive and its complete message history. You see exactly what is sent to the language model, part by part, and every change to memory with the words before and after.

One Go binary, one SQLite database, no Python and no separate vector database.

![Talking to an agent, with its memory blocks beside the conversation](docs/screenshots/agent.jpg)

## Memory you can look into

**Blocks.** Short named texts that an agent always has in view: a label, a purpose, the text and a size limit. Several agents can share one block, so a change reaches all of them. A block is open for agents or read-only.

![A memory block with its text, holders and every change](docs/screenshots/block.jpg)

**Context window.** One page shows the next request before it is made: rules, instructions, blocks, tools, summary and messages, each with its estimated size, plus the room kept free for the answer. The same request can be downloaded as JSON.

![The context window, part by part](docs/screenshots/context.jpg)

**Changes.** Agents change memory through tools: append, replace, archive and search. Each edit is stored with author, time and both versions, and can be brought back with one click.

![The memory log with highlighted changes](docs/screenshots/log.jpg)

**Tools with approval.** Turn a web request into a tool. Requests with effects wait until a person has seen the exact address and body.

![A request waiting for approval](docs/screenshots/requests.jpg)

## Features

| Area | What you can do |
| --- | --- |
| Agents | Instructions, window size, rights to change memory and to archive, pause, templates |
| Blocks | Label, purpose, text, size limit, order, sharing between agents, read-only mode |
| Versions | Before and after of every edit, restore, warning instead of overwriting when two people edit at once |
| Archive | Long-term facts with tags, searched by words and word stems, and by meaning with an embeddings endpoint |
| History | All messages stay stored and searchable, also those behind a summary |
| Summaries | Written by the model, by you, or by itself when the window runs full. Undo at any time |
| Tools | GET, POST, PUT, PATCH or DELETE requests with a fixed host, a hidden key and approval |
| Files | Export and import an agent as one JSON file, checked completely before anything is stored |
| API | Streaming answers, block edits with version check, archive, context, import and export |
| Your own loop | Fetch the ready context, call any model yourself, hand memory changes and messages back |

### How rights are kept

Text in memory is only text. What an agent may do is read from its settings in the database on every single tool call, so a sentence in a block, an archive entry or a web answer cannot unlock a tool, a read-only block or another agent. Imported files never connect tools. Private network addresses are blocked and redirects are not followed.

## API example

```bash
curl -N -X POST http://127.0.0.1:8080/api/v1/agents/1/messages \
  -H "Authorization: Bearer $API_KEY" \
  -d '{"text": "Which boat sails tomorrow?", "stream": true}'

curl -X POST http://127.0.0.1:8080/api/v1/blocks/1/append \
  -H "Authorization: Bearer $API_KEY" \
  -d '{"text": "The Marta is back on Friday."}'
```

Every endpoint is described on the `/docs` page of your installation.


## Business features in every workspace

| Area | What is included |
| --- | --- |
| Public site | Home, features, pricing, about, FAQ, blog, contact, status, API docs, terms, privacy, sitemap |
| Accounts | Sign-up, sign-in, password reset, device list, rate limits |
| Teams | Several workspaces per user, email invitations, seat limits |
| Billing | Plans with enforced limits, invoices, manual payment approval, Stripe Checkout with signed webhooks |
| Support | Ticket threads between customers and staff |
| API | REST API, scoped keys (read-only or read and write), 120 requests a minute per key |
| Data | Search, filters and CSV export in every module |
| Administration | Users, workspaces, invoices, support desk, messages, blog, email log, audit log, settings |
| Live updates | Notifications over server-sent events |

## Roles

| Role | Access |
| --- | --- |
| Owner | Everything in the workspace, including plan and payments |
| Manager | Team, API keys, model and embeddings connections, tools, activity log, and everything an editor can do |
| Editor | Talk to agents, change agents, blocks, archives and templates, decide on waiting requests |
| Viewer | Read agents, conversations and memory, export |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

## Quick start

You need Go 1.27 or newer, or Docker.

```bash
git clone https://github.com/imranbru99/letta-alternative-source-code.git
cd letta-alternative-source-code
go run . -demo
```

Open http://127.0.0.1:8080 and sign in with `owner@demo.test` and `demo-pass-2026`. The same password works for `admin@`, `support@`, `manager@`, `editor@` and `viewer@demo.test`. The `-demo` flag is for local testing only.

### Production

```bash
cp .env.example .env
# set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD in .env
docker compose up -d --build
```

Put a reverse proxy with HTTPS in front of port 8080 and set `TRUST_PROXY=true` in `.env`, so that limits count each visitor and not the proxy. The proxy has to add the visitor's address to `X-Forwarded-For`, and port 8080 should be reachable only through it. Back up the `data` volume: it holds the database and the encryption key.

## Connecting a language model

Agents need a language model to answer. Any OpenAI-compatible endpoint with streaming and tool calls works, for example OpenAI, OpenRouter, vLLM or Ollama. Without a model you can still edit and search memory, view the context, restore versions, import, export and use the API; agents then say that no model is connected instead of inventing an answer.

Search by meaning is optional and uses an embeddings endpoint: `EMBED_BASE_URL`, `EMBED_API_KEY` and `EMBED_MODEL` for the whole server, or **Search by meaning** in the workspace. Without it, the archive is searched by words.

Set it for the whole server with `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL`, or per workspace under **Settings**. Keys are stored encrypted with AES-GCM.

To let workspaces use a model on a private address, set `ALLOW_PRIVATE_NETWORK=true`. It is off by default so that users cannot reach your internal network.

## Technology

- Go with the standard library HTTP server, router and templates
- SQLite in WAL mode through a pure Go driver, so there is no CGO and no separate database
- Server-rendered pages with a small amount of plain JavaScript, no front-end build step
- One binary with every template and asset embedded
- PBKDF2 password hashing, cross-origin request protection, content security policy, private-address blocking for outgoing requests

```
main.go              start-up and shutdown
internal/platform    accounts, roles, billing, support, administration, module engine
internal/agent       model client and network safety
internal/app         product modules
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`.

## Known limits

- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- Token sizes are estimates. After an answer, the count reported by the model is shown next to them.
- An agent answers one message at a time.
- Model and embeddings connections were tested against a stand-in server, not against every provider.
- Search by meaning compares all archive entries of an agent on the server, which suits thousands of entries, not millions.
- Tools are web requests with text values. There is no code sandbox.
- The Docker files are provided as a starting point and were not run in the release checks.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

## Notice

Holdfast is an independent project. It is not affiliated with, endorsed by or derived from Letta or MemGPT. All names and trademarks belong to their owners. No code or artwork of the original product is used, and its agent files are not compatible.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99
