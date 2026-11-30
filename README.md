# Feeds — a self-hosted reader for everything you follow

A fast, good-looking RSS reader you can self-host as a single Docker container. It pulls blogs, newsletters, **GitHub merged PRs and releases**, **Hacker News**, **Apache mailing lists** and **arXiv papers** into one calm, keyboard-friendly reader. It downloads full articles so you read them **in the app instead of being redirected**. If the server can't reach a page, it falls back to archive.ph and then the Wayback Machine. You can **highlight and comment on anything you read**, Google Docs style, and **share an article with your notes** through a private link that others can comment on too. It can also email you a daily or weekly digest.

Written in Go with SQLite and a no-build vanilla JS front end, so the image is a ~26 MB, single-binary container that runs its own scheduler (no external cron).

![Reader, light theme: an Ars Technica article with the sidebar's nested folders](docs/screenshots/reader-light.png)

<table>
<tr>
<td><img src="docs/screenshots/hn-dark.png" alt="Hacker News with inline comments, dark theme"><br><sub>Hacker News: linked article and comments, inline (dark)</sub></td>
<td><img src="docs/screenshots/github-oled.png" alt="apache/iceberg merged PRs, OLED theme"><br><sub>GitHub: apache/iceberg merged PRs with labels and branch (OLED black)</sub></td>
</tr>
<tr>
<td><img src="docs/screenshots/arxiv-paper.png" alt="Full arXiv paper with typeset formulas"><br><sub>Full arXiv papers in the app: formulas typeset with KaTeX, numbered equations, clickable citations</sub></td>
<td><img src="docs/screenshots/arxiv-cards.png" alt="arXiv card feed"><br><sub>arXiv in an alphaXiv-style card feed (PDF / alphaXiv / full paper)</sub></td>
</tr>
<tr>
<td><img src="docs/screenshots/apache-light.png" alt="Apache Iceberg mailing list thread"><br><sub>Apache mailing lists (dev@iceberg): one entry per thread, replies inline</sub></td>
<td><img src="docs/screenshots/magazine-dark.png" alt="Magazine layout"><br><sub>Magazine layout</sub></td>
</tr>
<tr>
<td><img src="docs/screenshots/notes.png" alt="Highlights with comments beside the article"><br><sub>Highlights and comments beside the text (wide reading mode)</sub></td>
<td><img src="docs/screenshots/share-dark.png" alt="A shared article as someone with the link sees it"><br><sub>Shared by link: anyone with it reads the article with your notes and can reply</sub></td>
</tr>
<tr>
<td><img src="docs/screenshots/add-modal.png" alt="Add subscription dialog"><br><sub>Add a website, GitHub repo, HN list, mailing list, arXiv or OPML</sub></td>
<td><img src="docs/screenshots/settings.png" alt="Settings"><br><sub>Settings: email digest, reading &amp; appearance, import/export</sub></td>
</tr>
</table>

<p align="center">
<img src="docs/screenshots/mobile-list.png" width="24%" alt="Mobile list">
<img src="docs/screenshots/mobile-reader.png" width="24%" alt="Mobile reader">
<img src="docs/screenshots/mobile-sidebar.png" width="24%" alt="Mobile sidebar">
<img src="docs/screenshots/email-digest.png" width="24%" alt="Email digest">
</p>

<details>
<summary>More screenshots: shared article on a phone, sign-in, admin, dark-mode email</summary>

<img src="docs/screenshots/share-mobile.png" width="300" alt="Shared article on a phone, comments in a bottom sheet">

![Sign in](docs/screenshots/login.png)
![Admin panel](docs/screenshots/admin.png)
<img src="docs/screenshots/email-digest-dark.png" width="420" alt="Email digest in dark mode">
</details>

## Features

**Sources**
- **Any RSS / Atom / JSON Feed**, with auto-discovery from a website URL. Substack, Medium, Reddit, YouTube channels, Mastodon and podcasts all work.
- **GitHub repositories**: merged pull requests (with description, labels and target branch), releases, new issues and commits. You can limit PRs to one base branch.
- **Hacker News**: front page, best, Show HN, Ask HN, newest, or a keyword search, each with an optional minimum points threshold. Linked articles are downloaded and **comments are readable inline**.
- **Apache mailing lists** (`dev@kafka.apache.org`, `dev@spark.apache.org`, …) via lists.apache.org. Each discussion thread becomes one entry with its replies inline, and Jira/GitHub bot mail is filtered out by default.
- **arXiv**: categories and/or keywords. Entries show authors, abstract and categories, with one-click **Read full paper here** (the arXiv HTML version), PDF, and the **alphaXiv** discussion. Formulas are typeset with a bundled KaTeX (also in titles and abstracts, and offline), with numbered equations, sub-figures, footnotes and clickable citations.

**Reading without redirects**
- Full-article extraction (Readability) for feeds that only include summaries, either automatic per feed or on demand.
- Fallback chain when the server can't fetch a page: **direct → archive.ph → Wayback Machine**, plus an *Open on archive.ph* link. archive.ph often shows datacenter IPs a CAPTCHA, which the app reports instead of failing silently.
- A switcher between the *Feed* and *Full article* content, with a note on where the content came from.

**Highlights, comments and sharing**
- **Select any passage** to highlight it (five colours) or comment on it. Comments sit beside the text, lined up with their highlight like in Google Docs, or in a side panel / bottom sheet when the window is narrow (`z` toggles a wide reading mode that hides the sidebar and list). Threads have replies, edits and deletes. Comments support `**bold**`, `` `code` ``, links and `$math$`.
- **Notes on the whole article** sit at the end, and the **Notes** view lists every article you've highlighted, commented on or shared. Annotated articles are never removed by retention.
- Highlights are anchored to the quoted text plus its surrounding words, not page structure, so they **find their place again** after the article is re-fetched, switched between feed/full text, or slightly edited. Notes whose text is gone are kept and shown with their quote.
- **Share with your notes** (`Shift+S`): makes an unguessable private link (`/s/…`) to a clean page with the article, your highlights and notes. People with the link can **add their own comments and replies** under a name of their choosing, and edit or delete their own. No account needed. You can turn comments off, delete anyone's comment, replace the link (the old one stops working) or stop sharing at any time.
- The shared page is marked `noindex`, sends no referrer, and is rate limited for guest comments. Comment text is stored as plain text and formatted on display without ever being parsed as HTML.

**Organising**
- **Nested folders** (any depth), drag-and-drop for feeds and folders, and "Move to…" menus on mobile.
- Smart views: All, Today, Starred, **Read later**, **Notes** and **Archive**.
- **Swipe gestures** on phones: by default swipe left to save for later and swipe right to archive. Either direction can be set to Read later, Archive, Mark read/unread, Star or nothing.
- **Archive** clears an article out of your feeds but keeps it (it's marked read, still found by search, and never deleted by retention). Undo is available, and you can bulk-archive "articles I've read" in any feed or folder.
- **Offline reading**: the installed app (PWA) keeps articles on your phone, including everything in Read later, recent starred and the newest unread (50–500, set per device under *View options → Offline reading*), with the full text and pictures. With no connection the app still opens, and marking read, starring and archiving are queued and synced when you're back online. Signing out removes the saved copy.
- **Save any link to Read later** with the button, a bookmarklet, or the phone share sheet (the app installs as a PWA with a share target).
- Per-feed settings: rename, folder, full content, include in digest, pause, and an *exclude* regex filter.
- Full-text search (SQLite FTS5), OPML import/export (nested folders are kept, and GitHub/HN/Apache/arXiv subscriptions round-trip).
- Full account backups (Settings → Backup & restore): one `.json.gz` with your subscriptions, folders, every stored article and whether it's read, starred, in Read later or archived, highlights and comments, share links and settings. Restoring merges into any account on any server (restoring twice is harmless), and everything in the file is sanitized again on the way in.
- Rename your account in Settings → Account; the app icon, tab icon and installed-app colour follow your accent colour.

**Interface**
- Three-pane desktop layout (Inoreader/Feedbin style) that collapses to single panes with swipe-back on phones.
- **Light, dark and true-black OLED** themes, plus *system*, and 7 accent colours.
- List, cards and magazine layouts. Serif, sans or mono reading font, with adjustable size and line width.
- Mark read on open or on scroll, unread-only filter, oldest-first sorting, reading progress bar.
- Keyboard shortcuts: `j/k`, `s` star, `b` read later, `e` archive, `m` read/unread, `v` original, `f` full article, `c` comments, `z` wide reading, `Shift+S` share, `/` search, `g a/t/s/l/n/e` go to a view, `?` for the full list.

**Email digests**
- Daily or weekly, at a time of day and in a timezone you choose. Optionally unread items only, with a cap per feed.
- A custom responsive HTML email that supports dark mode in mail clients, plus a browser preview and a "send test now" button.

**Multi-user and admin**
- Username/password accounts with bcrypt, server-side sessions, CSRF protection and login rate limiting.
- The **first account becomes admin** (or set `ADMIN_USERNAME`/`ADMIN_PASSWORD`).
- **Admin panel**: toggle sign-ups, edit server settings (including SMTP and the GitHub token), send a test email, manage users (create, make admin, disable, reset password, delete), view failing feeds and the digest log, and refresh everything.
- Every admin setting has an environment variable. Values saved in the admin panel override the environment until you reset them.

## Quick start

```bash
git clone https://github.com/vimarsh244/rss-feed-reader && cd rss-feed-reader
docker build -t feeds .
docker run -d --name feeds -p 8080:8080 -v feeds-data:/data -e BASE_URL=http://localhost:8080 feeds
```

Open http://localhost:8080. The first account you create is the administrator.

Or with compose:

```bash
cp .env.example .env   # edit it
docker compose up -d --build   # http://localhost:8080 (HOST_PORT=9000 to change)
```

### Deploying on Coolify

1. **New resource → Public/Private repository** and point it at this repo. Either build pack works:
   - **Docker Compose** (uses `docker-compose.yml`, and the `/data` volume is already defined). Set your domain on the `feedreader` service, e.g. `https://feeds.example.com:8080`, which tells Coolify's proxy to forward to port 8080.
   - **Dockerfile**: set *Ports Exposes* to `8080` and add a persistent volume mounted at `/data` (this holds the SQLite database).
2. Leave *Ports Mappings* empty. Coolify's proxy routes the domain to the container, and publishing host port 8080 fails if something else on the server already uses it.
3. Set the environment variables below (at least `BASE_URL`, plus SMTP if you want digests).
4. Deploy. The container has a built-in `HEALTHCHECK`, and feed refresh and digests run inside the app, so no cron job is needed.

### Running from source

```bash
go run ./cmd/feedreader        # Go 1.26+, no CGO required
```

## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `BASE_URL` | `http://localhost:8080` | Public URL, used in email links and the bookmarklet |
| `DATA_DIR` | `./data` (`/data` in Docker) | Where the SQLite database lives |
| `LISTEN_ADDR` | `:8080` | HTTP listen address |
| `ALLOW_SIGNUPS` | `false` | Let anyone create an account (the first user can always sign up) |
| `ADMIN_USERNAME` / `ADMIN_PASSWORD` / `ADMIN_EMAIL` | – | Create or promote this admin on start-up |
| `SMTP_HOST`, `SMTP_PORT` (587), `SMTP_USERNAME`, `SMTP_PASSWORD` | – | SMTP server for digests |
| `SMTP_FROM` | – | e.g. `Feeds <feeds@example.com>` |
| `SMTP_TLS` | `starttls` | `starttls`, `tls` (implicit, port 465) or `none` |
| `GITHUB_TOKEN` | – | Optional; raises the GitHub API limit from 60 to 5000 requests/hour |
| `FETCH_INTERVAL` | `30m` | How often feeds are refreshed (GitHub without a token: at most hourly) |
| `FETCH_WORKERS` | `4` | Parallel feed fetches |
| `RETENTION_DAYS` | `90` | Old read articles are deleted; starred, read-later and archived items are kept forever |
| `ARCHIVE_FALLBACK` | `true` | Use archive.ph and the Wayback Machine when a page can't be fetched |
| `USER_AGENT` | Chrome-like | User agent used to fetch articles |
| `SECURE_COOKIES` | auto | Defaults to `true` when `BASE_URL` is https |
| `DEBUG` | – | Verbose request logging |

The admin panel can change sign-ups, site name, public URL, refresh interval, retention, the archive fallback, the GitHub token and all SMTP settings at runtime.

## Adding things

In **Add**, paste any of these:

| You type | You get |
| --- | --- |
| `simonwillison.net`, `someone.substack.com`, `reddit.com/r/golang` | Auto-discovered RSS/Atom feed |
| `github.com/duckdb/duckdb` or `duckdb/duckdb` | Merged PRs + releases (issues and commits optional) |
| `news.ycombinator.com`, `news.ycombinator.com/show` | Hacker News lists |
| `dev@kafka.apache.org` or a `lists.apache.org` URL | Apache mailing list threads |
| `arxiv:cs.LG`, `arxiv:cs.LG+cs.CL`, `arxiv.org/list/cs.AI` | New arXiv papers |

Each source also has its own tab with extra options (minimum HN points, keyword filters, the GitHub base branch, and so on).

## Development

```
cmd/feedreader       entry point (also `feedreader healthcheck`)
internal/store       SQLite schema, migrations and queries
internal/sources     RSS, GitHub, Hacker News, Apache (PonyMail), arXiv, discovery
internal/extract     readability extraction + archive.ph / Wayback fallback
internal/fetcher     scheduler, refresh worker pool, extraction queue, save-a-link
internal/digest      digest scheduling + HTML email template
internal/web         HTTP server, JSON API, templates and static assets
scripts/             screenshots.mjs: README screenshots via Chrome DevTools (Node 22, no deps)
```

Run the tests with `go test ./...`. Screenshots are regenerated against a running instance with `BASE=http://localhost:8080 USER_NAME=demo PASS=… node scripts/screenshots.mjs`.

The original feature request is kept verbatim in [`docs/REQUIREMENTS.md`](docs/REQUIREMENTS.md).

## Roadmap ideas

- Google (News / Discover) integration, which was deferred from the original request
- Image proxy for privacy, tags, saved searches, and a Fever/Google Reader API for mobile apps
