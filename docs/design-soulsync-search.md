# Design: search through SoulSync instead of MusicBrainz

Status: **decided, to build** (2026-12-18). soulseerr is a front end for SoulSync,
so it searches exactly as SoulSync does (D1 = B). Unparked after a real miss: an
artist SoulSync found (typo forgiven, and not in MusicBrainz at all) that
soulseerr could not.

## Why

soulseerr finds albums in MusicBrainz (search), `api.lidarr.audio` (track lists,
editions, ratings) and the Cover Art Archive (covers). SoulSync tags, files and
deduplicates with its own metadata sources (Spotify, iTunes, Deezer). The two
catalogues disagree often enough to hurt:

- **Names differ.** MusicBrainz says *Ternet Ninja Soundtrack* by *Anders "Anden"
  Matthesen*; SoulSync's sources say *Ternet Ninja (Soundtrack)* by *Anders
  Matthesen*. The library check misses (hence the quoted-nickname retry), SoulSync's
  enrichment does not link the album, and its cover picker finds nothing.
- **Covers go missing.** When the Cover Art Archive has no cover, the request
  carries a dead image link and the album ends up with no artwork at all.
- **Albums MusicBrainz lacks cannot be requested.**
- **MusicBrainz outages** ("server busy") take search down.
- **Search is stricter and smaller than SoulSync's.** "Magnus Milang Freitag"
  finds Magnus Millang in SoulSync (Spotify forgives the typo); MusicBrainz has no
  such artist at all, under either spelling.

Asking SoulSync's own search means a request names an album exactly as SoulSync
will tag it.

## What SoulSync offers (measured against 3.7.2)

All routes below answer to an admin-scope API key. They are SoulSync's **web**
routes, not the documented `/api/v1`, so a SoulSync release can change them.

| Route | What it gives | Speed |
|---|---|---|
| `POST /api/enhanced-search` `{query}` | Primary source's albums, artists, tracks (plus a list of alternate sources) | 4–12 s |
| `POST /api/enhanced-search/source/<src>` `{query}` | NDJSON, one line per kind (artists, albums, tracks), then `done` | Deezer ~1 s, "spotify" 2–5 s, iTunes 9–12 s |
| `GET /api/album/<id>/tracks?source=<src>` | The album (name, artist, type, release date, label, cover in several sizes) and every track (id, name, track and disc number, duration, artists, ISRC when known) | ~0.5 s |
| `GET /api/artist/<id>/discography?source=<src>&artist_name=` | The artist's albums, EPs and singles with covers, years and track counts | ~0.7 s |
| `POST /api/enhanced-search/library-check` | What is in the library / on a profile's wishlist (already used) | fast |

Findings that shape the design:

1. **"spotify" album search returns iTunes albums.** Spotify-free mode answers
   album searches with iTunes IDs (numeric, `1615058967`), labelled
   `source: spotify`. Its artists and tracks are real Spotify IDs, and the artist
   discography returns real Spotify album IDs. Album IDs are therefore not tied to
   one catalogue unless we choose the source explicitly.
2. **Deezer is fast and consistent:** about 1 s, its own IDs for albums, artists
   and tracks, covers included. Its metadata search needs no Deezer account.
3. **Covers come with every result** (`image_url`), from the same catalogue
   SoulSync uses. No Cover Art Archive.
4. **No ratings, genres are often empty, no overview.** The album page gets
   thinner than today's `api.lidarr.audio` data.
5. **No editions.** A source returns one track list per album ID. The "most
   common of N editions" logic goes away; different editions show as different
   search results, as they do in SoulSync itself.

## Decisions to make

### D1. Which source names an album

A request has to name an album by an ID that SoulSync's album route and wishlist
understand, and that stays stable.

| Option | For | Against |
|---|---|---|
| **A. Deezer only** | Fastest search (~1 s); one ID space for search, album and artist pages; covers | Not the source SoulSync tags with first (Spotify free); its names can differ from Spotify's |
| **B. SoulSync's primary ("spotify")** | Whatever SoulSync prefers, tracks real Spotify | Albums are really iTunes IDs; 2–5 s; ID space depends on SoulSync's internal fallback |
| **C. Fan out, show the first that answers** | Most coverage | Same album appears several times under different IDs; harder dedupe and ownership |

**Decision: B, SoulSync's own search.** soulseerr shows what SoulSync shows, in
SoulSync's source, and follows it if its primary source ever changes. The source
travels with every ID (`spotify:7lfNtC2f8xbSmyDT5WAOFH`, `itunes:1615058967`),
because SoulSync's results mix them (iTunes albums, Spotify artists and tracks)
and its album and artist routes need to be asked with the right one. Deezer stays
a possible speed fallback only. The cost is speed (4-12 s per search), so the
search page needs a clear searching state, and results should show per kind as
they arrive (`source/<src>` streams them) rather than all at once.

### D2. What happens to MusicBrainz

**Proposal: remove it** (search, `api.lidarr.audio` metadata, Cover Art Archive),
keeping one thing: old request records keep their MusicBrainz album IDs and stay
readable as history (title, artist and tracks are stored in the record). Their
album links open nothing new; the request list shows them as before.

### D3. Album page without editions and ratings

**Proposal:** show what the source gives: cover, title, artist, type (album, EP,
single, compilation), release date, label, track list with per-track library and
wishlist marks. Drop rating, genres and overview rather than leave them empty.

## How it fits together

### IDs

`<source>:<id>` everywhere an album or artist is named: URLs (`#album=deezer:304074527`),
API paths, request records. The source is one of SoulSync's (`deezer`, `itunes`,
`spotify`); the ID is the source's own.

### Pages

| Page | Today | After |
|---|---|---|
| Search | MusicBrainz release groups + artists | `enhanced-search/source/deezer`: albums, artists (tracks could come later) |
| Artist | `api.lidarr.audio` discography | `/api/artist/<id>/discography` |
| Album | `api.lidarr.audio` editions + CAA cover | `/api/album/<id>/tracks` |
| Covers | `/api/cover/<mbid>` proxy to CAA | the result's own `image_url` (proxied, so the page never talks to a third party) |
| Ownership chips | names from MusicBrainz → library check | names from SoulSync's source → library check (same call, better names) |

### Requests

The wish sent to SoulSync is built from the album route's own answer: track IDs,
album ID, names and cover all from the same source, and `source` set to it. The
wishlist key becomes `<track id>::<album id>` in that source's ID space, which is
what SoulSync itself files. Approval and starting the download stay as they are.

Track picking, "Requested" and "On your wishlist" pills, approvals, playlists and
notifications are unchanged.

### Library check

Unchanged call. The names now come from the catalogue the library was tagged
from, so the quoted-nickname retry can probably go; keep it until real use shows
it never fires.

## Risks

- **Web routes can change in a SoulSync release.** Mitigation: the image stays
  pinned; add an Issues check that calls each route once and reports a changed
  shape; tests run against recorded answers.
- **A slow or failing source** takes search down. Mitigation: per-source timeout,
  the calm error card, and the source being one setting (Deezer today, another
  tomorrow).
- **SoulSync's free Spotify and Deezer access is unofficial** and can break. That
  is SoulSync's to fix; soulseerr follows whatever SoulSync can still search.
- **Losing data on the album page** (ratings, editions). Accepted in D3.

## Plan

1. **Spike (half a day):** request one album by hand from SoulSync's own search
   result (an iTunes album ID, Spotify track IDs) and check what SoulSync makes of
   it: tags, cover, folder, library check afterwards. Also measure search time
   from soulseerr's side, and whether streaming per kind makes it feel fast
   enough.
2. **Catalogue client:** a `soulsync` client for the four routes, with recorded
   answers as test fixtures (Ternet Ninja, OK Computer, a multi-disc album, a
   compilation).
3. **Pages:** search, artist, album and covers on the new client behind
   `<source>:<id>` IDs. Old MusicBrainz request records stay readable.
4. **Requests:** build wishes from the album route's answer.
5. **Remove** MusicBrainz, `api.lidarr.audio` and the Cover Art Archive code and
   settings; update the README.
6. **Demo on the Mac** against a fake SoulSync replaying the recorded answers,
   screenshots, then a release (0.3.0) and deploy.
