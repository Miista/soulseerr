package catalog

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Miista/soulseerr/internal/soulsync"
)

// fakeSource is SoulSync's catalogue, answering from fixtures.
type fakeSource struct {
	search     soulsync.SearchResult
	searchErr  error
	searches   atomic.Int32
	albums     map[string]soulsync.AlbumWithTracks // "source:id"
	albumAsks  atomic.Int32
	disco      soulsync.Discography
	discoErr   error
	discoAsked [3]string
}

func (f *fakeSource) Search(_ context.Context, q string) (soulsync.SearchResult, error) {
	f.searches.Add(1)
	return f.search, f.searchErr
}

func (f *fakeSource) AlbumTracks(_ context.Context, source, id string) (soulsync.AlbumWithTracks, error) {
	f.albumAsks.Add(1)
	a, ok := f.albums[source+":"+id]
	if !ok {
		return soulsync.AlbumWithTracks{}, soulsync.ErrNotFound
	}
	return a, nil
}

func (f *fakeSource) Discography(_ context.Context, source, id, name string) (soulsync.Discography, error) {
	f.discoAsked = [3]string{source, id, name}
	return f.disco, f.discoErr
}

// fakeLib is SoulSync's library check: what is owned and wished, by "name|artist".
type fakeLib struct {
	owned       map[string]bool
	wished      map[string]bool
	err         error
	calls       int
	albumsAsked []soulsync.Named
	tracksAsked []soulsync.Named
}

func (f *fakeLib) LibraryCheck(_ context.Context, albums, tracks []soulsync.Named) ([]bool, []soulsync.Presence, error) {
	f.calls++
	f.albumsAsked, f.tracksAsked = albums, tracks
	if f.err != nil {
		return nil, nil, f.err
	}
	a := make([]bool, len(albums))
	for i, x := range albums {
		a[i] = f.owned[x.Name+"|"+x.Artist]
	}
	t := make([]soulsync.Presence, len(tracks))
	for i, x := range tracks {
		t[i] = soulsync.Presence{InLibrary: f.owned[x.Name+"|"+x.Artist], InWishlist: f.wished[x.Name+"|"+x.Artist]}
	}
	return a, t, nil
}

func tr(id, name string, disc, n int, artists ...string) soulsync.CatalogTrack {
	var as []soulsync.CatalogArtistRef
	for _, a := range artists {
		as = append(as, soulsync.CatalogArtistRef{Name: a})
	}
	return soulsync.CatalogTrack{ID: id, Name: name, Disc: disc, Number: n, DurationMs: 60000, Artists: as}
}

// ternetNinja is SoulSync's answer for the Ternet Ninja soundtrack on Spotify.
func ternetNinja() soulsync.AlbumWithTracks {
	return soulsync.AlbumWithTracks{
		Album: soulsync.CatalogAlbum{
			Source: "spotify", ID: "0BIqGyO8QPN16XKQ1e9eD2", Name: "Ternet Ninja (Soundtrack)", Artist: "Anders Matthesen",
			ArtistID: "7ywx4levGzk6v90WXQToXe", Type: "ep", ReleaseDate: "2018-12-25", TotalTracks: 2,
			Image: "https://i.scdn.co/image/ab67616d0000b2733d920db4270c928178553fb5", Label: "Kontra Agency",
			URL: "https://open.spotify.com/album/0BIqGyO8QPN16XKQ1e9eD2",
		},
		Tracks: []soulsync.CatalogTrack{
			tr("3mDgtSrLgSoBgn82UekNro", "Jessicas sang (Ternet Ninja)", 1, 1, "Anders Matthesen"),
			tr("6bFFeg23rxLfd5eQmR97hB", "Pesto (Ternet Ninja)", 1, 2, "Anders Matthesen", "Jack Oliver"),
		},
	}
}

// doubleDisc is a two-disc album whose tracks come out of order.
func doubleDisc() soulsync.AlbumWithTracks {
	return soulsync.AlbumWithTracks{
		Album: soulsync.CatalogAlbum{Source: "itunes", ID: "1097861387", Name: "Mellon Collie", Artist: "The Smashing Pumpkins", Type: "album", ReleaseDate: "1995-10-23"},
		Tracks: []soulsync.CatalogTrack{
			tr("2001", "Tonight, Tonight", 2, 1, "The Smashing Pumpkins"),
			tr("1002", "Tonight, Tonight", 1, 2, "The Smashing Pumpkins"),
			tr("1001", "Mellon Collie and the Infinite Sadness", 1, 1, "The Smashing Pumpkins"),
		},
	}
}

func rig() (*Catalog, *fakeSource, *fakeLib) {
	src := &fakeSource{albums: map[string]soulsync.AlbumWithTracks{
		"spotify:0BIqGyO8QPN16XKQ1e9eD2": ternetNinja(),
		"itunes:1097861387":              doubleDisc(),
	}}
	lib := &fakeLib{owned: map[string]bool{}, wished: map[string]bool{}}
	return New(src, lib), src, lib
}

func TestIDs(t *testing.T) {
	for id, want := range map[string]bool{
		"spotify:0BIqGyO8QPN16XKQ1e9eD2":       true,
		"itunes:1615058967":                    true,
		"deezer:304074527":                     true,
		"musicbrainz:abc":                      false,
		"spotify:":                             false,
		"spotify:abc/../x":                     false,
		"spotify:abc:def":                      false,
		"b1392450-e666-3926-a536-22c65f834433": false, // a MusicBrainz release group: not openable any more
		"":                                     false,
	} {
		if ValidID(id) != want {
			t.Errorf("ValidID(%q) != %v", id, want)
		}
	}
	if s, raw, ok := SplitID("itunes:123"); !ok || s != "itunes" || raw != "123" {
		t.Errorf("SplitID: %q %q %v", s, raw, ok)
	}
}

func TestSearchShowsSoulSyncsAlbumsAndSharesOneSearchWithTheArtists(t *testing.T) {
	c, src, _ := rig()
	src.search = soulsync.SearchResult{
		Source: "spotify",
		Albums: []soulsync.CatalogAlbum{
			{Source: "itunes", ID: "1615058967", Name: "Ternet Ninja (Soundtrack)", Artist: "Anders Matthesen", Type: "album", ReleaseDate: "2018-12-25", Image: "https://is1-ssl.mzstatic.com/image/thumb/x/600x600bb.jpg"},
			{Source: "spotify", ID: "0XMKs0tlroeioNAR4l0g1a", Name: "Ternet Tema", Artist: "Anders Matthesen", ArtistID: "7ywx4levGzk6v90WXQToXe", Type: "single", Image: "https://evil.example/x.jpg"},
			{Source: "deezer", ID: "1", Name: "Julemusik 2021", Artist: "Various Artists", Type: "compilation"},
		},
		Artists: []soulsync.CatalogArtist{{Source: "spotify", ID: "7lfNtC2f8xbSmyDT5WAOFH", Name: "Magnus Millang", Image: "https://i.scdn.co/image/a"}},
	}
	res, err := c.Search(context.Background(), "ternet ninja", 0)
	if err != nil {
		t.Fatal(err)
	}
	a := res.Albums
	if len(a) != 3 || a[0].ID != "itunes:1615058967" || a[0].Year != 2018 || a[0].Type != "Album" || !strings.HasPrefix(a[0].Cover, "/api/image?u=") {
		t.Fatalf("albums %+v", a)
	}
	if a[1].Type != "Single" || a[1].ArtistID != "spotify:7ywx4levGzk6v90WXQToXe" || a[1].Cover != "" {
		t.Errorf("a single, with its artist, and no cover from a host soulseerr does not fetch: %+v", a[1])
	}
	if a[2].Type != "Album" || len(a[2].SecondaryTypes) != 1 || a[2].SecondaryTypes[0] != "Compilation" {
		t.Errorf("a compilation: %+v", a[2])
	}
	if !res.LibraryOK || res.HasMore {
		t.Errorf("library ok, one page: %+v", res)
	}
	hits, err := c.SearchArtists(context.Background(), "Ternet Ninja ")
	if err != nil || len(hits) != 1 || hits[0].ID != "spotify:7lfNtC2f8xbSmyDT5WAOFH" || hits[0].Photo == "" {
		t.Errorf("artists %+v, %v", hits, err)
	}
	if n := src.searches.Load(); n != 1 {
		t.Errorf("albums and artists of one query should share one search: %d", n)
	}
	if _, err := c.Search(context.Background(), "x", 24); !errors.Is(err, ErrInvalidOffset) {
		t.Errorf("one page only: %v", err)
	}
}

func TestAFailedSearchIsNotRemembered(t *testing.T) {
	c, src, _ := rig()
	src.searchErr = soulsync.ErrUnavailable
	if _, err := c.Search(context.Background(), "x", 0); err == nil {
		t.Fatal("want an error")
	}
	src.searchErr = nil
	if _, err := c.Search(context.Background(), "x", 0); err != nil {
		t.Errorf("asked again: %v", err)
	}
	if src.searches.Load() != 2 {
		t.Errorf("searches %d", src.searches.Load())
	}
}

func TestDetailIsTheAlbumAsSoulSyncHasItWithEveryTrackMarked(t *testing.T) {
	c, _, lib := rig()
	lib.owned["Jessicas sang (Ternet Ninja)|Anders Matthesen"] = true
	lib.wished["Pesto (Ternet Ninja)|Anders Matthesen"] = true
	d, err := c.Detail(context.Background(), "spotify:0BIqGyO8QPN16XKQ1e9eD2")
	if err != nil {
		t.Fatal(err)
	}
	if !d.MetadataOK || d.Title != "Ternet Ninja (Soundtrack)" || d.Type != "EP" || d.Released != "2018-12-25" || d.Label != "Kontra Agency" ||
		d.SourceName != "Spotify" || d.SourceURL == "" || d.ArtistID != "spotify:7ywx4levGzk6v90WXQToXe" || d.Cover == "" {
		t.Errorf("detail %+v", d)
	}
	if d.Source != "spotify" || d.SourceID != "0BIqGyO8QPN16XKQ1e9eD2" || !strings.HasPrefix(d.CoverURL, "https://i.scdn.co/") {
		t.Errorf("what a request names: %q %q %q", d.Source, d.SourceID, d.CoverURL)
	}
	h := d.Tracks.Tracks
	if len(h) != 2 || h[0].Recording != "3mDgtSrLgSoBgn82UekNro" || h[0].Artist != "" || h[1].Artist != "Anders Matthesen, Jack Oliver" {
		t.Fatalf("tracks %+v", h)
	}
	if !*h[0].HasFile || *h[1].HasFile || !h[1].Wished || h[0].Wished {
		t.Errorf("marks %+v", h)
	}
	// A guest's track is asked about under its main artist.
	if lib.tracksAsked[1] != (soulsync.Named{Name: "Pesto (Ternet Ninja)", Artist: "Anders Matthesen"}) {
		t.Errorf("asked %+v", lib.tracksAsked)
	}
	if d.Status != StatusNone || d.Library.TracksHave != 1 || d.Library.TracksTotal != 2 {
		t.Errorf("status %q library %+v", d.Status, d.Library)
	}
	lib.owned["Pesto (Ternet Ninja)|Anders Matthesen"] = true
	if d, _ := c.Detail(context.Background(), "spotify:0BIqGyO8QPN16XKQ1e9eD2"); d.Status != StatusAvailable {
		t.Errorf("every track owned: %q", d.Status)
	}
}

func TestDetailLinksOnlyToAnHTTPSPage(t *testing.T) {
	c, src, _ := rig()
	a := ternetNinja()
	a.Album.URL = "javascript:alert(1)"
	src.albums["spotify:0BIqGyO8QPN16XKQ1e9eD2"] = a
	if d, _ := c.Detail(context.Background(), "spotify:0BIqGyO8QPN16XKQ1e9eD2"); d.SourceURL != "" {
		t.Errorf("link %q", d.SourceURL)
	}
}

func TestDetailOrdersDiscsAndTracks(t *testing.T) {
	c, _, _ := rig()
	d, _ := c.Detail(context.Background(), "itunes:1097861387")
	var got []string
	for _, t := range d.Tracks.Tracks {
		got = append(got, t.Recording)
	}
	if strings.Join(got, ",") != "1001,1002,2001" || d.SourceName != "Apple Music" {
		t.Errorf("order %v, source %q", got, d.SourceName)
	}
}

func TestDetailOfAnUnknownOrInvalidAlbum(t *testing.T) {
	c, _, _ := rig()
	if _, err := c.Detail(context.Background(), "b1392450-e666-3926-a536-22c65f834433"); !errors.Is(err, ErrInvalidID) {
		t.Errorf("a MusicBrainz ID: %v", err)
	}
	d, err := c.Detail(context.Background(), "deezer:999")
	if err != nil || d.MetadataOK || len(d.Tracks.Tracks) != 0 || d.Genres == nil {
		t.Errorf("unknown: %+v, %v", d, err)
	}
}

func TestOwnedCountsTracksAndCachesTrackLists(t *testing.T) {
	c, src, lib := rig()
	lib.owned["Jessicas sang (Ternet Ninja)|Anders Matthesen"] = true
	lib.owned["Pesto (Ternet Ninja)|Anders Matthesen"] = true
	ids := []string{"spotify:0BIqGyO8QPN16XKQ1e9eD2", "itunes:1097861387", "deezer:404", "not-an-id"}
	got, ok := c.Owned(context.Background(), ids)
	if !ok || got["spotify:0BIqGyO8QPN16XKQ1e9eD2"] != (Ownership{Have: 2, Total: 2, Complete: true}) ||
		got["itunes:1097861387"] != (Ownership{Have: 0, Total: 3}) || len(got) != 2 {
		t.Errorf("owned %+v", got)
	}
	before := src.albumAsks.Load()
	c.Owned(context.Background(), ids[:2])
	if src.albumAsks.Load() != before {
		t.Error("track lists should come from the cache the second time")
	}
	lib.err = errors.New("down")
	if got, ok := c.Owned(context.Background(), ids[:1]); ok || len(got) != 0 {
		t.Errorf("library down: %v %v", got, ok)
	}
}

func TestArtistPageGroupsReleasesNewestFirst(t *testing.T) {
	c, src, _ := rig()
	src.disco = soulsync.Discography{
		Source: "spotify", Image: "https://i.scdn.co/image/artist",
		Albums: []soulsync.CatalogAlbum{
			{Source: "spotify", ID: "a1", Name: "Old", Type: "album", ReleaseDate: "2010"},
			{Source: "spotify", ID: "a2", Name: "Best Of", Type: "compilation", ReleaseDate: "2020"},
		},
		Singles: []soulsync.CatalogAlbum{{Source: "spotify", ID: "s1", Name: "Julesne", Type: "single", ReleaseDate: "2018-11-30"}},
	}
	page, err := c.Artist(context.Background(), "spotify:7lfNtC2f8xbSmyDT5WAOFH", "Magnus Millang")
	if err != nil {
		t.Fatal(err)
	}
	if src.discoAsked != [3]string{"spotify", "7lfNtC2f8xbSmyDT5WAOFH", "Magnus Millang"} {
		t.Errorf("asked %v", src.discoAsked)
	}
	var got []string
	for _, a := range page.Albums {
		got = append(got, a.ID+"/"+a.Group)
	}
	if strings.Join(got, " ") != "spotify:a2/more spotify:s1/singles spotify:a1/albums" || page.Photo == "" || page.Name != "Magnus Millang" {
		t.Errorf("page %v %+v", got, page)
	}
	if page.Albums[0].Artist != "Magnus Millang" || page.Albums[0].ArtistID != "spotify:7lfNtC2f8xbSmyDT5WAOFH" {
		t.Errorf("albums carry the artist: %+v", page.Albums[0])
	}
	src.discoErr = soulsync.ErrNotFound
	if _, err := c.Artist(context.Background(), "spotify:x", ""); !errors.Is(err, ErrNotInMetadata) {
		t.Errorf("unknown artist: %v", err)
	}
	if _, err := c.Artist(context.Background(), "x", ""); !errors.Is(err, ErrInvalidID) {
		t.Errorf("invalid: %v", err)
	}
}
