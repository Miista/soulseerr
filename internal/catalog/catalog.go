// Package catalog is soulseerr's model of an album. soulseerr is a front end for
// SoulSync, so everything comes from SoulSync: its own search (in whatever
// source SoulSync searches, Spotify, iTunes or Deezer), its album and artist
// pages, and its library check, which says which albums and tracks are already
// in the library. A failing library check degrades the answer (no chip) instead
// of failing it.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Miista/soulseerr/internal/imageproxy"
	"github.com/Miista/soulseerr/internal/soulsync"
)

// ErrInvalidID is returned for an ID that is not "<source>:<id>".
var ErrInvalidID = errors.New("catalog: invalid id")

// ErrInvalidOffset is returned for a search offset other than 0: SoulSync's
// search answers one page.
var ErrInvalidOffset = errors.New("catalog: invalid search offset")

// ErrRequestsDisabled is returned when requesting is off: there is no SoulSync
// to send requests to.
var ErrRequestsDisabled = errors.New("catalog: requests are not enabled")

// ErrNotInMetadata means SoulSync's source does not know the album or artist,
// so there is no track list to request from.
var ErrNotInMetadata = errors.New("catalog: SoulSync's source does not know it")

// ErrUnavailable means SoulSync could not be reached.
var ErrUnavailable = errors.New("catalog: SoulSync is unavailable")

const (
	// PageSize is the most results one search shows.
	PageSize = 24
	// MaxOffset is the furthest a search can be paged: SoulSync's search answers
	// one page, so not at all.
	MaxOffset = 0
)

var idPattern = regexp.MustCompile(`^(spotify|itunes|deezer):([A-Za-z0-9]{1,64})$`)

// ValidID reports whether id names an album or artist: "<source>:<id>", the
// source one SoulSync searches in.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// SplitID is the source and the source's own ID of a valid ID.
func SplitID(id string) (source, raw string, ok bool) {
	m := idPattern.FindStringSubmatch(id)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// ID is soulseerr's ID for something in a source.
func ID(source, raw string) string { return source + ":" + raw }

// ValidTrackID reports whether id is a track's own ID in a source.
func ValidTrackID(id string) bool { return soulsync.ValidRawID(id) }

// Status is the chip shown on an album card. The empty value means nothing is
// known about it, which shows no chip.
type Status string

const (
	StatusNone      Status = ""
	StatusAvailable Status = "available" // SoulSync says it is in the library
	StatusPending   Status = "pending"   // asked for, waiting for an approver; set by the requests flow
)

// Album is one search result as the frontend renders it.
type Album struct {
	ID             string   `json:"id"` // "<source>:<id>"
	Title          string   `json:"title"`
	Artist         string   `json:"artist"`
	ArtistID       string   `json:"artistId"` // "<source>:<id>", or empty when the source did not say
	Type           string   `json:"type"`     // Album, EP, Single
	SecondaryTypes []string `json:"secondaryTypes"`
	Year           int      `json:"year,omitempty"`
	Cover          string   `json:"cover"` // soulseerr's address for the cover, empty when there is none
	Status         Status   `json:"status"`
	Group          string   `json:"group,omitempty"` // on an artist's page: albums, eps, singles or more

	releaseDate string // for ordering an artist's page; not sent
}

// Source is SoulSync's catalogue.
type Source interface {
	Search(ctx context.Context, query string) (soulsync.SearchResult, error)
	AlbumTracks(ctx context.Context, source, id string) (soulsync.AlbumWithTracks, error)
	Discography(ctx context.Context, source, id, name string) (soulsync.Discography, error)
}

// Library says what is already in the library, by name and artist (SoulSync's
// library check). The answers are in the order asked.
type Library interface {
	LibraryCheck(ctx context.Context, albums, tracks []soulsync.Named) (albumsIn []bool, tracksIn []soulsync.Presence, err error)
}

// Catalog combines SoulSync's catalogue with its library check.
type Catalog struct {
	src Source
	lib Library // nil: nothing is known about the library

	mu       sync.Mutex
	searches map[string]*searchCall
	albums   map[string]albumEntry
}

// New returns a Catalog. lib may be nil.
func New(src Source, lib Library) *Catalog {
	return &Catalog{src: src, lib: lib, searches: map[string]*searchCall{}, albums: map[string]albumEntry{}}
}

const (
	searchTTL  = 2 * time.Minute  // a search page asks for albums and artists separately; one call answers both
	albumTTL   = 10 * time.Minute // track lists are asked for again by the chips and the album page
	maxEntries = 500
)

type searchCall struct {
	done chan struct{}
	res  soulsync.SearchResult
	err  error
	exp  time.Time
}

type albumEntry struct {
	a   soulsync.AlbumWithTracks
	exp time.Time
}

// search asks SoulSync's search once per query for a short while: the page asks
// for albums and artists separately, and the same query twice in a row (a
// reload, the back button) should not wait for SoulSync's search again.
func (c *Catalog) search(ctx context.Context, query string) (soulsync.SearchResult, error) {
	key := strings.ToLower(strings.TrimSpace(query))
	c.mu.Lock()
	if call, ok := c.searches[key]; ok && (call.exp.IsZero() || time.Now().Before(call.exp)) {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.res, call.err
		case <-ctx.Done():
			return soulsync.SearchResult{}, ctx.Err()
		}
	}
	call := &searchCall{done: make(chan struct{})}
	if len(c.searches) >= maxEntries {
		c.searches = map[string]*searchCall{}
	}
	c.searches[key] = call
	c.mu.Unlock()

	// Not tied to the asking request: the other half of the page waits for it too.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	call.res, call.err = c.src.Search(sctx, query)
	c.mu.Lock()
	if call.err != nil {
		delete(c.searches, key) // a failure is not remembered
	} else {
		call.exp = time.Now().Add(searchTTL)
	}
	c.mu.Unlock()
	close(call.done)
	return call.res, call.err
}

func (c *Catalog) album(ctx context.Context, source, raw string) (soulsync.AlbumWithTracks, error) {
	key := source + ":" + raw
	c.mu.Lock()
	if e, ok := c.albums[key]; ok && time.Now().Before(e.exp) {
		c.mu.Unlock()
		return e.a, nil
	}
	c.mu.Unlock()
	a, err := c.src.AlbumTracks(ctx, source, raw)
	if err != nil {
		return a, err
	}
	c.mu.Lock()
	if len(c.albums) >= maxEntries {
		c.albums = map[string]albumEntry{}
	}
	c.albums[key] = albumEntry{a: a, exp: time.Now().Add(albumTTL)}
	c.mu.Unlock()
	return a, nil
}

func wrapUnavailable(err error) error {
	switch {
	case errors.Is(err, soulsync.ErrNotFound):
		return ErrNotInMetadata
	case errors.Is(err, soulsync.ErrNotConfigured):
		return ErrRequestsDisabled
	case err != nil:
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return nil
}

// SearchResult is what a search returns. LibraryOK is false when the library
// could not be asked, in which case no album carries a status. HasMore is always
// false: SoulSync's search answers one page.
type SearchResult struct {
	Albums    []Album
	LibraryOK bool
	HasMore   bool
}

// typeOf turns SoulSync's album_type into the page's primary and secondary types.
func typeOf(t string) (string, []string) {
	switch strings.ToLower(t) {
	case "single":
		return "Single", []string{}
	case "ep":
		return "EP", []string{}
	case "compilation":
		return "Album", []string{"Compilation"}
	}
	return "Album", []string{}
}

func albumOf(a soulsync.CatalogAlbum) Album {
	typ, sec := typeOf(a.Type)
	al := Album{
		ID: ID(a.Source, a.ID), Title: a.Name, Artist: a.Artist, Type: typ, SecondaryTypes: sec,
		Year: year(a.ReleaseDate), Cover: imageproxy.Path(a.Image), releaseDate: a.ReleaseDate,
	}
	if a.ArtistID != "" && soulsync.ValidRawID(a.ArtistID) {
		al.ArtistID = ID(a.Source, a.ArtistID)
	}
	return al
}

// Search finds albums as SoulSync's own search does. What is in the library is
// asked by the page afterwards (Owned), album by album.
func (c *Catalog) Search(ctx context.Context, term string, offset int) (SearchResult, error) {
	if offset != 0 {
		return SearchResult{}, ErrInvalidOffset
	}
	res, err := c.search(ctx, term)
	if err != nil {
		return SearchResult{}, err
	}
	albums := make([]Album, 0, len(res.Albums))
	for _, a := range res.Albums {
		if len(albums) == PageSize {
			break
		}
		albums = append(albums, albumOf(a))
	}
	return SearchResult{Albums: albums, LibraryOK: c.lib != nil}, nil
}

// Detail is the album detail view. Title, Artist and the other descriptive
// fields are only set when MetadataOK; otherwise the frontend keeps what it
// already has from the search result. Status, Library and the tracks' HasFile
// need LibraryOK.
type Detail struct {
	Album
	Released   string       `json:"released,omitempty"`
	Label      string       `json:"label,omitempty"`
	Genres     []string     `json:"genres"`
	SourceName string       `json:"sourceName"`          // the catalogue the album is from, for "View on …"
	SourceURL  string       `json:"sourceUrl,omitempty"` // the album on that catalogue's website
	Library    *LibraryInfo `json:"library,omitempty"`
	LibraryOK  bool         `json:"libraryOk"`
	MetadataOK bool         `json:"metadataOk"`
	CanRequest bool         `json:"canRequest"` // set by whoever knows whether requesting is on
	Tracks     TrackList    `json:"trackList"`

	// SourceID is the album's own ID in its source, and CoverURL its cover there:
	// what a request names. Not sent to the page.
	SourceID string `json:"-"`
	Source   string `json:"-"`
	CoverURL string `json:"-"`
}

// LibraryInfo is how much of the album's track list is in the library.
type LibraryInfo struct {
	TracksHave  int `json:"tracksHave"`
	TracksTotal int `json:"tracksTotal"`
}

// Track is one track in an album's track list. HasFile is only set when the
// library could be asked.
type Track struct {
	Disc       int    `json:"disc"`
	Number     string `json:"number"`
	Title      string `json:"title"`
	DurationMs int    `json:"durationMs,omitempty"`
	HasFile    *bool  `json:"hasFile,omitempty"`
	// Wished: on the viewer's own SoulSync wishlist already (not in the library
	// yet), so asking again would change nothing.
	Wished bool `json:"wished,omitempty"`
	// Requested: in one of the viewer's own requests that waits for an approver,
	// so nothing has reached SoulSync yet.
	Requested bool `json:"requested,omitempty"`
	// Recording is the track's own ID in the album's source: what a track request
	// names. Empty when the source did not say, and then the track cannot be picked.
	Recording string `json:"recording,omitempty"`
	// Artist is the track's own artist when it is not the album's (a guest, or
	// anyone on a compilation). Empty means the album's.
	Artist string `json:"artist,omitempty"`
	// Artists is everyone credited on the track, one by one, as a request sends
	// them to SoulSync. Not sent to the page.
	Artists []string `json:"-"`
}

// TrackSource says where a track list came from.
type TrackSource string

const (
	SourceNone  TrackSource = ""      // no track list could be found
	SourceAlbum TrackSource = "album" // the album's own track list in its source
)

// TrackList is an album's tracks.
type TrackList struct {
	Source TrackSource `json:"source"`
	Tracks []Track     `json:"tracks"`
}

var sourceNames = map[string]string{"spotify": "Spotify", "itunes": "Apple Music", "deezer": "Deezer"}

// Detail returns one album's details, track list and what of it is in the
// library. Failing sources are reported through MetadataOK and LibraryOK, not as
// an error; the only error is an invalid ID.
func (c *Catalog) Detail(ctx context.Context, id string) (Detail, error) {
	source, raw, ok := SplitID(id)
	if !ok {
		return Detail{}, ErrInvalidID
	}
	d := Detail{
		Album:      Album{ID: id, SecondaryTypes: []string{}},
		Genres:     []string{},
		SourceName: sourceNames[source],
		Source:     source,
		SourceID:   raw,
		Tracks:     TrackList{Tracks: []Track{}},
	}
	a, err := c.album(ctx, source, raw)
	if err != nil {
		return d, nil
	}
	d.MetadataOK = true
	al := albumOf(a.Album)
	al.ID = id
	d.Album = al
	d.Released, d.Label, d.CoverURL = a.Album.ReleaseDate, a.Album.Label, a.Album.Image
	if strings.HasPrefix(a.Album.URL, "https://") && len(a.Album.URL) < 500 {
		d.SourceURL = a.Album.URL // the page links to it: only an https address
	}
	d.Tracks = trackList(a)
	c.markOwned(ctx, &d)
	return d, nil
}

// trackList is the album's tracks in disc and track order; a track's artist is
// kept only when it is not the album's.
func trackList(a soulsync.AlbumWithTracks) TrackList {
	tracks := make([]Track, 0, len(a.Tracks))
	for _, t := range a.Tracks {
		tr := Track{Disc: t.Disc, Number: strconv.Itoa(t.Number), Title: t.Name, DurationMs: t.DurationMs}
		for _, a := range t.Artists {
			tr.Artists = append(tr.Artists, a.Name)
		}
		if soulsync.ValidRawID(t.ID) {
			tr.Recording = t.ID
		}
		if artist := joinArtists(t.Artists); artist != "" && !strings.EqualFold(artist, a.Album.Artist) {
			tr.Artist = artist
		}
		tracks = append(tracks, tr)
	}
	sort.SliceStable(tracks, func(i, j int) bool {
		if tracks[i].Disc != tracks[j].Disc {
			return tracks[i].Disc < tracks[j].Disc
		}
		ni, _ := strconv.Atoi(tracks[i].Number)
		nj, _ := strconv.Atoi(tracks[j].Number)
		return ni < nj
	})
	src := SourceAlbum
	if len(tracks) == 0 {
		src = SourceNone
	}
	return TrackList{Source: src, Tracks: tracks}
}

func joinArtists(as []soulsync.CatalogArtistRef) string {
	names := make([]string, 0, len(as))
	for _, a := range as {
		names = append(names, a.Name)
	}
	return strings.Join(names, ", ")
}

// markOwned asks the library about the album and each of its tracks at once. A
// track is asked about under its own artist, which on a compilation is not the
// album's.
func (c *Catalog) markOwned(ctx context.Context, d *Detail) {
	if c.lib == nil {
		return
	}
	tracks := make([]soulsync.Named, len(d.Tracks.Tracks))
	for i, t := range d.Tracks.Tracks {
		tracks[i] = soulsync.Named{Name: t.Title, Artist: mainArtist(t, d.Artist)}
	}
	albumIn, tracksIn, err := c.lib.LibraryCheck(ctx, []soulsync.Named{{Name: d.Title, Artist: d.Artist}}, tracks)
	if err != nil {
		return
	}
	d.LibraryOK = true
	have := 0
	for i := range d.Tracks.Tracks {
		has := tracksIn[i].InLibrary
		d.Tracks.Tracks[i].HasFile = &has
		d.Tracks.Tracks[i].Wished = !has && tracksIn[i].InWishlist
		if has {
			have++
		}
	}
	if len(tracks) > 0 {
		d.Library = &LibraryInfo{TracksHave: have, TracksTotal: len(tracks)}
	}
	// Complete only when every track is in the library: a match on the album's
	// name alone can be a few of its tracks. Without a track list the album's own
	// answer is all there is.
	if (len(tracks) > 0 && have == len(tracks)) || (len(tracks) == 0 && albumIn[0]) {
		d.Status = StatusAvailable
	}
}

// mainArtist is the track's first credited artist (the library files a track
// under its main artist), else the album's.
func mainArtist(t Track, album string) string {
	if len(t.Artists) > 0 && t.Artists[0] != "" {
		return t.Artists[0]
	}
	if t.Artist != "" {
		return t.Artist
	}
	return album
}

// Ownership is how much of an album's track list is in the library. Total is 0
// when there is no track list; Complete then is the library's answer for the
// album as a whole.
type Ownership struct {
	Have     int  `json:"have"`
	Total    int  `json:"total"`
	Complete bool `json:"complete"`
}

const (
	// MaxOwned is the most albums one ownership question may name.
	MaxOwned   = 60
	ownedLooks = 8 // concurrent track-list lookups
)

// Owned says how much of each album is in the library, for the chips on search
// results and an artist's page: the albums' track lists from SoulSync (cached,
// in parallel), then every track of all of them in one question to the library.
// An album whose track list cannot be read is left out; a library that cannot be
// asked is an empty answer and false.
func (c *Catalog) Owned(ctx context.Context, ids []string) (map[string]Ownership, bool) {
	out := map[string]Ownership{}
	if c.lib == nil {
		return out, false
	}
	var valid []string
	seen := map[string]bool{}
	for _, id := range ids {
		if ValidID(id) && !seen[id] && len(valid) < MaxOwned {
			seen[id] = true
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return out, true
	}

	found := make([]*soulsync.AlbumWithTracks, len(valid))
	sem := make(chan struct{}, ownedLooks)
	var wg sync.WaitGroup
	for i, id := range valid {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			source, raw, _ := SplitID(id)
			if a, err := c.album(ctx, source, raw); err == nil {
				found[i] = &a
			}
		}()
	}
	wg.Wait()

	// One question for everything: each album by name, and every track of it.
	var albums, tracks []soulsync.Named
	type span struct{ album, from, to int }
	spans := make([]span, len(valid))
	for i, a := range found {
		if a == nil {
			spans[i] = span{album: -1}
			continue
		}
		albums = append(albums, soulsync.Named{Name: a.Album.Name, Artist: a.Album.Artist})
		from := len(tracks)
		for _, t := range trackList(*a).Tracks {
			tracks = append(tracks, soulsync.Named{Name: t.Title, Artist: mainArtist(t, a.Album.Artist)})
		}
		spans[i] = span{album: len(albums) - 1, from: from, to: len(tracks)}
	}
	if len(albums) == 0 {
		return out, true
	}
	albumIn, tracksIn, err := c.lib.LibraryCheck(ctx, albums, tracks)
	if err != nil {
		return map[string]Ownership{}, false
	}
	for i, s := range spans {
		if s.album < 0 {
			continue
		}
		o := Ownership{Total: s.to - s.from}
		for _, in := range tracksIn[s.from:s.to] {
			if in.InLibrary {
				o.Have++
			}
		}
		o.Complete = (o.Total > 0 && o.Have == o.Total) || (o.Total == 0 && albumIn[s.album])
		out[valid[i]] = o
	}
	return out, true
}

// RequestResult says what approving a request did.
type RequestResult string

const (
	// RequestAdded: it is in SoulSync and SoulSync was told to start on it.
	RequestAdded RequestResult = "added"
	// RequestAddedUnsearched: it is in SoulSync, but SoulSync was busy, so it
	// starts with SoulSync's next run.
	RequestAddedUnsearched RequestResult = "added_unsearched"
)

// year pulls the year out of an ISO date ("1997", "1997-05-21").
func year(date string) int {
	if len(date) < 4 {
		return 0
	}
	n := 0
	for _, r := range date[:4] {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// ArtistHit is one artist in the results of a search.
type ArtistHit struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Photo string `json:"photo,omitempty"` // soulseerr's address for the artist's picture
}

const maxArtistHits = 6

// SearchArtists finds the artists SoulSync's search found for term, best first.
func (c *Catalog) SearchArtists(ctx context.Context, term string) ([]ArtistHit, error) {
	res, err := c.search(ctx, term)
	if err != nil {
		return nil, err
	}
	out := make([]ArtistHit, 0, maxArtistHits)
	for _, a := range res.Artists {
		if len(out) == maxArtistHits {
			break
		}
		out = append(out, ArtistHit{ID: ID(a.Source, a.ID), Name: a.Name, Photo: imageproxy.Path(a.Image)})
	}
	return out, nil
}

// ArtistPage is an artist and their releases, the ones in the library marked by
// the page afterwards (Owned).
type ArtistPage struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Albums    []Album `json:"albums"`
	LibraryOK bool    `json:"libraryOk"`
	Photo     string  `json:"photo,omitempty"` // soulseerr's address for the artist's picture
}

// Artist returns an artist's releases, newest first. name helps SoulSync find
// the artist when the ID alone is not enough; it may be empty.
func (c *Catalog) Artist(ctx context.Context, id, name string) (ArtistPage, error) {
	source, raw, ok := SplitID(id)
	if !ok {
		return ArtistPage{}, ErrInvalidID
	}
	d, err := c.src.Discography(ctx, source, raw, name)
	if err != nil {
		return ArtistPage{}, wrapUnavailable(err)
	}
	page := ArtistPage{ID: id, Name: name, Photo: imageproxy.Path(d.Image), Albums: []Album{}}
	add := func(list []soulsync.CatalogAlbum, group string) {
		for _, a := range list {
			al := albumOf(a)
			al.Group = group
			if al.Type == "Album" && len(al.SecondaryTypes) > 0 {
				al.Group = "more"
			}
			if al.Artist == "" {
				al.Artist = name
			}
			if al.ArtistID == "" {
				al.ArtistID = id
			}
			page.Albums = append(page.Albums, al)
		}
	}
	add(d.Albums, "albums")
	add(d.EPs, "eps")
	add(d.Singles, "singles")
	sort.SliceStable(page.Albums, func(i, j int) bool {
		di, dj := page.Albums[i].releaseDate, page.Albums[j].releaseDate
		if (di == "") != (dj == "") {
			return di != ""
		}
		if di != dj {
			return di > dj
		}
		return page.Albums[i].Title < page.Albums[j].Title
	})
	page.LibraryOK = c.lib != nil
	return page, nil
}
