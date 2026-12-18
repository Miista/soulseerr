package soulsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// SoulSync's own catalogue: what its search page, album dialog and artist page
// show. soulseerr is a front end for SoulSync, so it finds music exactly as
// SoulSync does, in the source SoulSync uses (Spotify, iTunes, Deezer), and a
// request names albums and tracks in SoulSync's own IDs.
//
// These are SoulSync's web routes (/api/enhanced-search, /api/album/<id>/tracks,
// /api/artist/<id>/discography), not its documented /api/v1. They answer to an
// API key, but a SoulSync release can change them: pin SoulSync's image.

const (
	searchTimeout  = 30 * time.Second // SoulSync's search fans out to its sources: 4-12 s is normal
	catalogTimeout = 20 * time.Second
)

// Sources SoulSync can name an album or artist in.
var knownSources = map[string]bool{"spotify": true, "itunes": true, "deezer": true}

// KnownSource reports whether s is a source soulseerr can name things in.
func KnownSource(s string) bool { return knownSources[s] }

var rawID = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)

// ValidRawID reports whether id is a source's own ID as soulseerr accepts one:
// letters and digits only, so it can go into a path unescaped.
func ValidRawID(id string) bool { return rawID.MatchString(id) }

// flexString decodes a JSON string or number as a string: SoulSync answers IDs
// both ways depending on the source.
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*f = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	*f = flexString(string(b))
	return nil
}

// flexInt decodes a JSON number or a numeric string as an int; anything else is 0.
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	b = bytes.Trim(bytes.TrimSpace(b), `"`)
	n := 0
	for _, r := range string(b) {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	*f = flexInt(n)
	return nil
}

// nameList decodes artists given as names or as {id, name} objects.
type nameList []CatalogArtistRef

// CatalogArtistRef is an artist named by an album or track.
type CatalogArtistRef struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

func (n *nameList) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil // not a list: no artists
	}
	out := nameList{}
	for _, r := range raw {
		var s string
		if json.Unmarshal(r, &s) == nil {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, CatalogArtistRef{Name: s})
			}
			continue
		}
		var o struct {
			ID   flexString `json:"id"`
			Name string     `json:"name"`
		}
		if json.Unmarshal(r, &o) == nil && strings.TrimSpace(o.Name) != "" {
			out = append(out, CatalogArtistRef{ID: string(o.ID), Name: strings.TrimSpace(o.Name)})
		}
	}
	*n = out
	return nil
}

type imageRef struct {
	URL    string  `json:"url"`
	Width  flexInt `json:"width"`
	Height flexInt `json:"height"`
}

// CatalogAlbum is one album (or EP, single, compilation) as SoulSync's catalogue
// gives it. Source is the source its ID belongs to.
type CatalogAlbum struct {
	Source      string
	ID          string
	Name        string
	Artist      string
	ArtistID    string // in Source; empty when the source did not say
	Type        string // album, single, ep or compilation, as SoulSync says
	ReleaseDate string
	TotalTracks int
	Image       string // the largest cover SoulSync named
	Label       string
	URL         string // the album on its source's website, if SoulSync gave one
	Artists     []CatalogArtistRef
}

// CatalogArtist is one artist as SoulSync's catalogue gives it.
type CatalogArtist struct {
	Source string
	ID     string
	Name   string
	Image  string
}

// CatalogTrack is one track of an album.
type CatalogTrack struct {
	ID         string
	Name       string
	Number     int
	Disc       int
	DurationMs int
	Artists    []CatalogArtistRef
}

// SearchResult is what SoulSync's search found for a query, in its primary source.
type SearchResult struct {
	Source  string
	Albums  []CatalogAlbum
	Artists []CatalogArtist
}

type albumJSON struct {
	ID           flexString        `json:"id"`
	Name         string            `json:"name"`
	Title        string            `json:"title"`
	Artist       string            `json:"artist"`
	ArtistName   string            `json:"artist_name"`
	ArtistID     flexString        `json:"artist_id"`
	Artists      nameList          `json:"artists"`
	AlbumType    string            `json:"album_type"`
	ReleaseDate  string            `json:"release_date"`
	Year         flexString        `json:"year"`
	TotalTracks  flexInt           `json:"total_tracks"`
	TrackCount   flexInt           `json:"track_count"`
	ImageURL     string            `json:"image_url"`
	Images       []imageRef        `json:"images"`
	Label        string            `json:"label"`
	Source       string            `json:"source"`
	ExternalURLs map[string]string `json:"external_urls"`
	// Where SoulSync says the album came from. An unknown iTunes or Deezer ID is
	// answered with some other source's guess (Discogs' "Unknown Artist"), which
	// is not the album that was asked for.
	SourceTag string `json:"_source"`
	Provider  string `json:"provider"`
}

// answeredFrom is the source SoulSync says an album answer came from, if it says.
func (a albumJSON) answeredFrom() string {
	for _, s := range []string{a.SourceTag, a.Source, a.Provider} {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
			return s
		}
	}
	return ""
}

// sourceOf is the source an album's ID really belongs to. SoulSync's free Spotify
// mode answers album searches with iTunes albums labelled "spotify": numeric IDs,
// iTunes links. Those are asked for again as iTunes, or SoulSync looks the ID up
// on Spotify and finds nothing.
func (a albumJSON) sourceOf(fallback string) string {
	src := strings.ToLower(strings.TrimSpace(a.Source))
	if src == "" {
		src = fallback
	}
	id := string(a.ID)
	if _, itunes := a.ExternalURLs["itunes"]; itunes && src != "deezer" {
		return "itunes"
	}
	if src == "spotify" && id != "" && strings.Trim(id, "0123456789") == "" {
		return "itunes"
	}
	return src
}

func (a albumJSON) toCatalog(fallbackSource string) CatalogAlbum {
	src := a.sourceOf(fallbackSource)
	name := firstOf(strings.TrimSpace(a.Name), strings.TrimSpace(a.Title))
	artist := firstOf(strings.TrimSpace(a.Artist), strings.TrimSpace(a.ArtistName))
	if artist == "" && len(a.Artists) > 0 {
		artist = a.Artists[0].Name
	}
	date := strings.TrimSpace(a.ReleaseDate)
	if date == "" || strings.HasPrefix(date, "0000") {
		date = strings.TrimSpace(string(a.Year))
	}
	if strings.HasPrefix(date, "0000") {
		date = ""
	}
	total := int(a.TotalTracks)
	if total == 0 {
		total = int(a.TrackCount)
	}
	artistID := string(a.ArtistID)
	if artistID == "" && len(a.Artists) > 0 {
		artistID = a.Artists[0].ID
	}
	return CatalogAlbum{
		Source: src, ID: string(a.ID), Name: name, Artist: artist, ArtistID: artistID,
		Type: strings.ToLower(strings.TrimSpace(a.AlbumType)), ReleaseDate: date, TotalTracks: total,
		Image: biggestImage(a.ImageURL, a.Images), Label: strings.TrimSpace(a.Label),
		URL: a.ExternalURLs[src], Artists: a.Artists,
	}
}

// biggestImage prefers the largest of the listed images, else the single URL.
func biggestImage(single string, images []imageRef) string {
	best, size := "", -1
	for _, im := range images {
		if im.URL == "" {
			continue
		}
		if s := int(im.Width) * int(im.Height); s > size {
			best, size = im.URL, s
		}
	}
	if best != "" {
		return best
	}
	return single
}

type artistJSON struct {
	ID       flexString `json:"id"`
	Name     string     `json:"name"`
	ImageURL string     `json:"image_url"`
	Source   string     `json:"source"`
}

// Search asks SoulSync's own search, as its search page does: its primary source
// answers albums, artists and tracks (only albums and artists are kept). Results
// without an ID or name are dropped; so are IDs soulseerr would not accept.
func (c *Client) Search(ctx context.Context, query string) (SearchResult, error) {
	if !c.configured() {
		return SearchResult{}, ErrNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	var raw map[string]json.RawMessage
	if err := c.call(ctx, "POST", "/api/enhanced-search", map[string]any{"query": query}, &raw); err != nil {
		return SearchResult{}, err
	}
	var primary string
	_ = json.Unmarshal(raw["primary_source"], &primary)
	primary = strings.ToLower(strings.TrimSpace(primary))
	if primary == "" {
		primary = "spotify"
	}
	// The lists are named after SoulSync's primary source ("spotify_albums" while
	// it searches Spotify); another primary has its own names.
	var out struct {
		Albums  []albumJSON
		Artists []artistJSON
	}
	_ = json.Unmarshal(pickList(raw, primary, "_albums"), &out.Albums)
	_ = json.Unmarshal(pickList(raw, primary, "_artists"), &out.Artists)
	res := SearchResult{Source: primary, Albums: []CatalogAlbum{}, Artists: []CatalogArtist{}}
	for _, a := range out.Albums {
		al := a.toCatalog(primary)
		if al.Name == "" || !KnownSource(al.Source) || !ValidRawID(al.ID) {
			continue
		}
		res.Albums = append(res.Albums, al)
	}
	for _, a := range out.Artists {
		src := strings.ToLower(firstOf(strings.TrimSpace(a.Source), primary))
		id := string(a.ID)
		if strings.TrimSpace(a.Name) == "" || !KnownSource(src) || !ValidRawID(id) {
			continue
		}
		res.Artists = append(res.Artists, CatalogArtist{Source: src, ID: id, Name: strings.TrimSpace(a.Name), Image: a.ImageURL})
	}
	return res, nil
}

// pickList is "<primary><suffix>" from a search answer, else the first key with
// that suffix that holds a list (in key order, so the choice is stable).
func pickList(raw map[string]json.RawMessage, primary, suffix string) json.RawMessage {
	if v, ok := raw[primary+suffix]; ok {
		return v
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		if strings.HasSuffix(k, suffix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := bytes.TrimSpace(raw[k]); len(v) > 0 && v[0] == '[' {
			return v
		}
	}
	return nil
}

// AlbumWithTracks is an album and its track list, as SoulSync's album dialog shows it.
type AlbumWithTracks struct {
	Album  CatalogAlbum
	Tracks []CatalogTrack
}

// ErrNotFound means SoulSync's source does not know the album or artist.
var ErrNotFound = &RejectedError{Message: "SoulSync's source does not know it"}

// AlbumTracks asks SoulSync for an album and its tracks in a source.
func (c *Client) AlbumTracks(ctx context.Context, source, id string) (AlbumWithTracks, error) {
	if !c.configured() {
		return AlbumWithTracks{}, ErrNotConfigured
	}
	if !KnownSource(source) || !ValidRawID(id) {
		return AlbumWithTracks{}, ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()
	var out struct {
		Success *bool     `json:"success"`
		Album   albumJSON `json:"album"`
		Tracks  []struct {
			ID         flexString `json:"id"`
			Name       string     `json:"name"`
			Number     flexInt    `json:"track_number"`
			Disc       flexInt    `json:"disc_number"`
			DurationMs flexInt    `json:"duration_ms"`
			Artists    nameList   `json:"artists"`
		} `json:"tracks"`
	}
	q := url.Values{"source": {source}}
	if err := c.call(ctx, "GET", "/api/album/"+id+"/tracks?"+q.Encode(), nil, &out); err != nil {
		var rej *RejectedError
		if asRejected(err, &rej) {
			return AlbumWithTracks{}, ErrNotFound
		}
		return AlbumWithTracks{}, err
	}
	// Not the album asked for: SoulSync said so, it has no tracks, or the answer
	// came from another source than the one asked (its fallback guess for an
	// unknown iTunes or Deezer ID).
	if (out.Success != nil && !*out.Success) || len(out.Tracks) == 0 {
		return AlbumWithTracks{}, ErrNotFound
	}
	if from := out.Album.answeredFrom(); from != "" && from != source {
		return AlbumWithTracks{}, ErrNotFound
	}
	al := out.Album.toCatalog(source)
	al.Source = source // asked for in this source; its answer is in it
	if al.ID == "" {
		al.ID = id
	}
	res := AlbumWithTracks{Album: al, Tracks: make([]CatalogTrack, 0, len(out.Tracks))}
	for i, t := range out.Tracks {
		n := int(t.Number)
		if n == 0 {
			n = i + 1
		}
		d := int(t.Disc)
		if d == 0 {
			d = 1
		}
		res.Tracks = append(res.Tracks, CatalogTrack{
			ID: string(t.ID), Name: strings.TrimSpace(t.Name), Number: n, Disc: d,
			DurationMs: int(t.DurationMs), Artists: t.Artists,
		})
	}
	return res, nil
}

// Discography is an artist's albums, EPs and singles in a source.
type Discography struct {
	Source  string
	Image   string
	Albums  []CatalogAlbum
	EPs     []CatalogAlbum
	Singles []CatalogAlbum
}

// Discography asks SoulSync for an artist's releases in a source. name helps
// SoulSync when the ID alone is not enough; it may be empty.
func (c *Client) Discography(ctx context.Context, source, id, name string) (Discography, error) {
	if !c.configured() {
		return Discography{}, ErrNotConfigured
	}
	if !KnownSource(source) || !ValidRawID(id) {
		return Discography{}, ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()
	var out struct {
		Success    *bool       `json:"success"`
		Source     string      `json:"source"`
		Albums     []albumJSON `json:"albums"`
		EPs        []albumJSON `json:"eps"`
		Singles    []albumJSON `json:"singles"`
		ArtistInfo struct {
			ImageURL string `json:"image_url"`
		} `json:"artist_info"`
	}
	q := url.Values{"source": {source}}
	if name != "" {
		q.Set("artist_name", name)
	}
	if err := c.call(ctx, "GET", "/api/artist/"+id+"/discography?"+q.Encode(), nil, &out); err != nil {
		var rej *RejectedError
		if asRejected(err, &rej) {
			return Discography{}, ErrNotFound
		}
		return Discography{}, err
	}
	if out.Success != nil && !*out.Success {
		return Discography{}, ErrNotFound
	}
	src := strings.ToLower(firstOf(strings.TrimSpace(out.Source), source))
	conv := func(in []albumJSON) []CatalogAlbum {
		res := make([]CatalogAlbum, 0, len(in))
		for _, a := range in {
			al := a.toCatalog(src)
			if al.Name == "" || !KnownSource(al.Source) || !ValidRawID(al.ID) {
				continue
			}
			res = append(res, al)
		}
		return res
	}
	return Discography{Source: src, Image: out.ArtistInfo.ImageURL, Albums: conv(out.Albums), EPs: conv(out.EPs), Singles: conv(out.Singles)}, nil
}

func asRejected(err error, target **RejectedError) bool { return errors.As(err, target) }
