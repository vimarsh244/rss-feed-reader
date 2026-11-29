# Original request (transcribed as-is)

> So transcribe this as is. I want you to make an RSS feed reader with an option to send that RSS thing, daily updates or weekly updates via email to my own email ID. This is mostly for me self-hosting but you know I can like other people can sign up. But have an environment variable and admin panel to do those things. But simple thing where you can simply add RSS feeds and it fetches it and creates it and the thing is I would prefer if it doesn't redirect. Like it downloads the content from that page instead of redirecting to the website. What if it's something like that? Then you archive dot ph if I can't directly access it. Like the server can't directly access it. If it can access it, then really good just, you know, fetch it and then have a very nice interface, you know, something like Inoreader or Feedbin does it. Also like basically miniflux kind of thing. I don't like. There are many other RSS readers. Take things from that and make a very good interface and also a good customized UI for when the email is sent or something. The, yeah, and the login can be username password. The interesting thing which I wanted here was if there is some way to link GitHub repositories and then I can look at PRs which are merged in that GitHub repository or things like that. The reason is, you know, I want to keep catch up with what projects are doing. So if possible linking with Apache forums or things of those kinds so I can, you know, look at that integration with news.py combinator, YC news. All of those things combined in an RSS feed is something like that I want but with a very good UI easy to use. Substack also if we can get it like any RSS feed obviously. But also this GitHub things. Yeah, and what else? Yeah, sign in, good UI, mobile and desktop. Hopefully everything is in one place. Yeah, some kind of Google feed if we can link. No, actually let that keep us later. But everything apart from that, I want you to build. Self-hostable, like I can host it on Coolify with a Dockerfile or something. So have a Dockerfile in the repository. This can be a Go application or Next.js. I would prefer if not Next.js, Go or some TypeScript thing. I don't know. Whatever makes more sense. Like in Next, I don't think if we host on Vercel, we can do cron jobs and stuff. So that's why I was like Coolify and Docker image or something would make more sense. But yeah, that's the idea
>
> do incremental commits and such and yea u can push to origin
> have screenshots or something

## Interpreted requirements

- Self-hosted RSS reader (Go, single binary, SQLite, Dockerfile for Coolify).
- Username/password login; open sign-up controlled by an env var **and** an admin panel toggle.
- Add any RSS/Atom feed (with auto-discovery), including Substack.
- In-app reading: fetch full article content instead of redirecting; fall back to archive.ph (and the Wayback Machine) when the server can't reach the page.
- Special sources: GitHub repositories (merged PRs, releases), Apache mailing lists (lists.apache.org), Hacker News.
- Polished UI inspired by Inoreader / Feedbin / Miniflux; works on mobile and desktop.
- Daily or weekly email digests to the user's own address, with a custom-designed email template.
- Out of scope for now: Google feed integration.
